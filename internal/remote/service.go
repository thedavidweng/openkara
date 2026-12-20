package remote

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	librarypkg "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

const snapshotObject = "openkara.db"

type State string

const (
	StateUpToDate     State = "up_to_date"
	StatePublishing   State = "publishing"
	StateOffline      State = "offline"
	StateChoiceNeeded State = "choice_needed"
)

type ProviderFactoryFunc func(ctx context.Context, library model.RegisteredLibrary) (Store, error)

type Hooks struct {
	Status    func(libraryID string, state State, lastError string)
	Upload    func(snapshot model.UploadStatusSnapshot)
	Reconcile func(progress model.RemoteReconcileProgress)
	// Adopted reports that the active library now holds a downloaded snapshot.
	Adopted func(libraryID string)
}

type LibraryHooks struct {
	CloseActive   func()
	OpenActive    func() error
	SongMediaPath func(context.Context, string) (string, error)
}

type ServiceOption func(*Service)

func WithProviderFactory(factory ProviderFactoryFunc) ServiceOption {
	return func(s *Service) { s.factory = factory }
}

type libraryState struct {
	PublishedRev   string                                `json:"published_rev"`
	ObjectIDs      map[string]string                     `json:"object_ids,omitempty"`
	OwnedObjectIDs map[string]string                     `json:"owned_object_ids,omitempty"`
	Dirty          bool                                  `json:"dirty"`
	MutationSeq    uint64                                `json:"mutation_seq"`
	ChoiceNeeded   bool                                  `json:"choice_needed"`
	Status         State                                 `json:"status,omitempty"`
	LastError      string                                `json:"last_error,omitempty"`
	MediaUploaded  map[string]bool                       `json:"media_uploaded,omitempty"`
	PendingDeletes map[string]bool                       `json:"pending_deletes,omitempty"`
	UploadStatuses map[string]model.UploadStatusSnapshot `json:"upload_statuses,omitempty"`
}

func (s libraryState) effectiveStatus() State {
	switch s.Status {
	case StateUpToDate, StatePublishing, StateOffline, StateChoiceNeeded:
		return s.Status
	}
	if s.ChoiceNeeded {
		return StateChoiceNeeded
	}
	if s.Dirty {
		return StatePublishing
	}
	return StateUpToDate
}

type libraryRuntime struct {
	mu          sync.Mutex
	reconcileMu sync.Mutex
	// pendingMutationSignals is nonzero while a mutation notification is
	// entering markRuntimeDirty. Adoption checks it so a mutation that has been
	// announced but is still waiting on rt.mu cannot slip past the swap guard.
	pendingMutationSignals atomic.Int64
	retired                bool
	library                model.RegisteredLibrary
	store                  Store
	state                  libraryState

	reconcileProgress model.RemoteReconcileProgress
	reconcileReport   *model.IntegrityReport
}

type Service struct {
	appData string
	cfg     *config.Manager
	creds   credentials.Store
	client  *http.Client
	cache   *MediaCache
	factory ProviderFactoryFunc
	hooks   Hooks
	library LibraryHooks

	mu        sync.Mutex
	sessions  map[string]*authSession
	libs      map[string]*libraryRuntime
	dirtyCh   chan string
	checkCh   chan struct{}
	publishCh chan string
	cancel    context.CancelFunc
	loopCtx   context.Context
	loopDone  chan struct{}
	warmWG    sync.WaitGroup
	closed    bool
}

func NewService(appData string, cfg *config.Manager, creds credentials.Store, opts ...ServiceOption) (*Service, error) {
	cacheDir := filepath.Join(appData, config.RemoteCacheDirName)
	limit := uint64(config.DefaultRemoteCacheBytesLimit)
	if cfg != nil {
		cfgValue := cfg.Config()
		limit = cfgValue.EffectiveRemoteCacheBytesLimit()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		appData: appData, cfg: cfg, creds: creds, client: newRemoteHTTPClient(),
		cache: NewMediaCache(cacheDir, limit), sessions: map[string]*authSession{}, libs: map[string]*libraryRuntime{},
		dirtyCh: make(chan string, 32), checkCh: make(chan struct{}, 1), publishCh: make(chan string, 32), cancel: cancel,
		loopCtx: ctx, loopDone: make(chan struct{}),
	}
	for _, opt := range opts {
		opt(s)
	}
	go s.loop(ctx)
	return s, nil
}
func (s *Service) SetHooks(h Hooks)               { s.hooks = h }
func (s *Service) SetLibraryHooks(h LibraryHooks) { s.library = h }
func (s *Service) statePath(id string) string {
	return filepath.Join(s.appData, "libraries", id, "sync-state.json")
}
func (s *Service) driveIndexPath(id string) string {
	return filepath.Join(s.appData, "libraries", id, "drive-index.json")
}
func (s *Service) liveRoot(id string) string { return filepath.Join(s.appData, "libraries", id) }
func (s *Service) dbRootFor(lib model.RegisteredLibrary) string {
	if lib.CachedDBPath != nil && *lib.CachedDBPath != "" {
		return filepath.Dir(*lib.CachedDBPath)
	}
	return s.liveRoot(lib.ID)
}
func liveDBPath(root string) string { return filepath.Join(root, cache.LibraryDatabaseFilename) }

// Close stops background sync and waits for a running check or publish to
// return, so nothing writes to the library folders afterwards.
func (s *Service) Close() error {
	s.cancel()
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	<-s.loopDone
	s.warmWG.Wait()
	s.mu.Lock()
	runtimes := make([]*libraryRuntime, 0, len(s.libs))
	for _, rt := range s.libs {
		runtimes = append(runtimes, rt)
	}
	s.mu.Unlock()
	for _, rt := range runtimes {
		s.saveDriveIndexAtClose(rt)
	}
	_ = s.cache.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, session := range s.sessions {
		session.close()
	}
	return nil
}

func loadState(path string) libraryState {
	var state libraryState
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &state)
	}
	return state
}
func saveState(path string, state libraryState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o600)
}

func saveDriveIndex(path string, entries map[string]DriveIndexEntry) error {
	if len(entries) == 0 {
		return nil
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o600)
}

func (s *Service) saveDriveIndexAtClose(rt *libraryRuntime) {
	exporter, ok := rt.store.(interface {
		ExportMediaIndex() map[string]DriveIndexEntry
	})
	if !ok {
		return
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.retired {
		return
	}
	libraryID := rt.library.ID
	_, liveErr := os.Stat(s.liveRoot(libraryID))
	_, stateErr := os.Stat(filepath.Dir(s.statePath(libraryID)))
	if liveErr != nil && stateErr != nil {
		return
	}
	_ = saveDriveIndex(s.driveIndexPath(libraryID), exporter.ExportMediaIndex())
}

func (s *Service) providerFor(ctx context.Context, lib model.RegisteredLibrary) (Store, error) {
	if s.factory != nil {
		return s.factory(ctx, lib)
	}
	if lib.Provider == nil || lib.ConnectionConfig == nil {
		return nil, errors.New("remote library connection is incomplete")
	}
	if spec, ok := oauthProviders[*lib.Provider]; ok {
		secret, err := loadOAuthSecret(s.creds, lib.ID)
		if err != nil {
			return nil, err
		}
		configuredID := lib.ConnectionConfig.OAuthClientID
		if *lib.Provider == model.RemoteProviderDropbox {
			configuredID = lib.ConnectionConfig.AppKey
		}
		clientID, bundledSecret, err := resolveOAuthCredentials(*lib.Provider, spec, configuredID)
		if err != nil {
			return nil, err
		}
		if *lib.Provider == model.RemoteProviderGoogleDrive && googleDriveSecretNeedsReauthorization(secret) {
			return nil, errors.New("google drive authorization needs access to all files in the library folder")
		}
		clientSecret := oauthClientSecret(*lib.Provider, secret)
		if clientSecret == nil {
			clientSecret = bundledSecret
		}
		manager := newOAuthTokenManager(s.creds, lib.ID, clientID, clientSecret, endpointEnv(spec.tokenEnv, spec.tokenURL), s.client, secret)
		return spec.newStore(lib.RemoteRootLocator, manager, s.client), nil
	}
	switch *lib.Provider {
	case model.RemoteProviderWebDAV:
		secret, err := loadWebDAVSecret(s.creds, lib.ID)
		if err != nil {
			return nil, err
		}
		root, err := JoinWebDAVRootURL(lib.ConnectionConfig.ServerURL, lib.RemoteRootLocator)
		if err != nil {
			return nil, err
		}
		return NewWebDAVProvider(root, secret.Username, secret.Password, s.client)
	default:
		return nil, fmt.Errorf("unsupported remote provider %q", *lib.Provider)
	}
}

func (s *Service) runtimeFor(ctx context.Context, lib model.RegisteredLibrary) (*libraryRuntime, error) {
	s.mu.Lock()
	if rt := s.libs[lib.ID]; rt != nil {
		s.mu.Unlock()
		return rt, nil
	}
	s.mu.Unlock()
	var store Store
	var err error
	if lib.Kind == model.LibraryKindSyncedFolder {
		store = NewFileStore(lib.RootPath)
	} else {
		store, err = s.providerFor(ctx, lib)
	}
	if err != nil {
		return nil, err
	}
	statePath := s.statePath(lib.ID)
	state := loadState(statePath)
	if remembered, ok := store.(rememberedObjectIDsStore); ok {
		remembered.SetRememberedObjectIDs(state.ObjectIDs)
	}
	if owned, ok := store.(ownedObjectIDsStore); ok {
		owned.SetOwnedObjectIDs(state.OwnedObjectIDs)
	}
	if importer, ok := store.(interface {
		ImportMediaIndex(map[string]DriveIndexEntry)
	}); ok {
		if data, err := os.ReadFile(s.driveIndexPath(lib.ID)); err == nil {
			entries := map[string]DriveIndexEntry{}
			if json.Unmarshal(data, &entries) == nil {
				importer.ImportMediaIndex(entries)
			}
		}
	}
	if err := MigrateLegacyManifest(ctx, store); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if rt := s.libs[lib.ID]; rt != nil {
		s.mu.Unlock()
		return rt, nil
	}
	latest := loadState(statePath)
	if latest.Dirty {
		state.Dirty = true
		state.Status = latest.Status
		state.LastError = latest.LastError
		if latest.MutationSeq > state.MutationSeq {
			state.MutationSeq = latest.MutationSeq
		}
	}
	if _, err := os.Stat(statePath); os.IsNotExist(err) && hasUnprojectedTauriOutbox(liveDBPath(s.dbRootFor(lib))) {
		markDirtyState(&state)
	}
	rt := &libraryRuntime{library: lib, store: store, state: state}
	s.libs[lib.ID] = rt
	warmer, warm := store.(interface{ WarmMediaIndex(context.Context) })
	warm = warm && !s.closed
	if warm {
		s.warmWG.Add(1)
	}
	warmCtx := s.loopCtx
	s.mu.Unlock()
	if warm {
		go func() {
			defer s.warmWG.Done()
			warmer.WarmMediaIndex(warmCtx)
			if warmCtx.Err() != nil {
				return
			}
			exporter, ok := store.(interface {
				ExportMediaIndex() map[string]DriveIndexEntry
			})
			if !ok {
				return
			}
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if !closed && !runtimeRetired(rt) {
				_ = saveDriveIndex(s.driveIndexPath(lib.ID), exporter.ExportMediaIndex())
			}
		}()
	}
	return rt, nil
}

func hasUnprojectedTauriOutbox(dbPath string) bool {
	if dbPath == "" {
		return false
	}
	db, err := sql.Open("sqlite", cache.SQLiteDSN(dbPath))
	if err != nil {
		return false
	}
	defer db.Close()
	var count int
	err = db.QueryRow(`SELECT COUNT(*) FROM remote_publish_outbox WHERE projected_at_ms IS NULL`).Scan(&count)
	return err == nil && count > 0
}

func syncedLibraryKind(kind model.LibraryKind) bool {
	return kind == model.LibraryKindRemote || kind == model.LibraryKindSyncedFolder
}
func (s *Service) remoteLibraries() []model.RegisteredLibrary {
	out := []model.RegisteredLibrary{}
	if s.cfg == nil {
		return out
	}
	for _, lib := range s.cfg.Config().Libraries {
		if syncedLibraryKind(lib.Kind) {
			out = append(out, lib)
		}
	}
	return out
}

func (s *Service) loop(ctx context.Context) {
	defer close(s.loopDone)
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	timers := map[string]*time.Timer{}
	for {
		select {
		case <-ctx.Done():
			for _, timer := range timers {
				timer.Stop()
			}
			return
		case <-ticker.C:
			s.checkAll(ctx)
		case <-s.checkCh:
			s.checkAll(ctx)
		case id := <-s.dirtyCh:
			if timer := timers[id]; timer != nil {
				timer.Reset(2 * time.Second)
			} else {
				timers[id] = time.AfterFunc(2*time.Second, func() {
					select {
					case s.publishCh <- id:
					default:
					}
				})
			}
		case id := <-s.publishCh:
			if timer := timers[id]; timer != nil {
				timer.Stop()
				delete(timers, id)
			}
			_ = s.publishLibrary(ctx, id, false)
		}
	}
}
func (s *Service) checkAll(ctx context.Context) {
	for _, lib := range s.remoteLibraries() {
		_ = s.CheckLibrary(ctx, lib.ID)
	}
}
func (s *Service) TriggerSync() {
	select {
	case s.checkCh <- struct{}{}:
	default:
	}
}

type rememberedObjectIDsStore interface {
	SetRememberedObjectIDs(map[string]string)
	RememberedObjectIDs() map[string]string
}

type ownedObjectIDsStore interface {
	SetOwnedObjectIDs(map[string]string)
	OwnedObjectIDs() map[string]string
}

func captureObjectIDs(store Store, state *libraryState) {
	if remembered, ok := store.(rememberedObjectIDsStore); ok {
		ids := remembered.RememberedObjectIDs()
		if len(ids) == 0 {
			state.ObjectIDs = nil
		} else {
			state.ObjectIDs = ids
		}
	}
	if owned, ok := store.(ownedObjectIDsStore); ok {
		ids := owned.OwnedObjectIDs()
		if len(ids) == 0 {
			state.OwnedObjectIDs = nil
		} else {
			state.OwnedObjectIDs = ids
		}
	}
}

func markDirtyState(state *libraryState) {
	state.Dirty = true
	state.MutationSeq++
	state.Status = StatePublishing
	state.LastError = ""
}
func (s *Service) markRuntimeDirty(rt *libraryRuntime) {
	rt.pendingMutationSignals.Add(1)
	defer rt.pendingMutationSignals.Add(-1)
	for {
		rt.mu.Lock()
		if !rt.retired {
			markDirtyState(&rt.state)
			_ = saveState(s.statePath(rt.library.ID), rt.state)
			hook := s.hooks.Status
			libraryID := rt.library.ID
			rt.mu.Unlock()
			invokeStatusHook(hook, libraryID, StatePublishing, "")
			return
		}
		libraryID := rt.library.ID
		rt.mu.Unlock()
		s.mu.Lock()
		state := loadState(s.statePath(libraryID))
		markDirtyState(&state)
		_ = saveState(s.statePath(libraryID), state)
		current := s.libs[libraryID]
		s.mu.Unlock()
		if current != nil && current != rt {
			rt = current
			continue
		}
		if hook := s.hooks.Status; hook != nil {
			hook(libraryID, StatePublishing, "")
		}
		return
	}
}
func (s *Service) enqueueDirty(libraryID string) {
	select {
	case s.dirtyCh <- libraryID:
	default:
	}
}
func (s *Service) MarkDirty(libraryID string) {
	lib := s.findLibrary(libraryID)
	if lib == nil || !syncedLibraryKind(lib.Kind) {
		return
	}
	s.mu.Lock()
	rt := s.libs[libraryID]
	if rt == nil {
		state := loadState(s.statePath(libraryID))
		markDirtyState(&state)
		_ = saveState(s.statePath(libraryID), state)
	}
	s.mu.Unlock()
	if rt != nil {
		s.markRuntimeDirty(rt)
	}
	s.enqueueDirty(libraryID)
}

func (s *Service) findLibrary(id string) *model.RegisteredLibrary {
	if s.cfg == nil {
		return nil
	}
	for _, lib := range s.cfg.Config().Libraries {
		if lib.ID == id {
			copy := lib
			return &copy
		}
	}
	return nil
}

func (s *Service) applyStatusLocked(rt *libraryRuntime, status State, cause error) (func(string, State, string), string, State, string) {
	captureObjectIDs(rt.store, &rt.state)
	rt.state.Status = status
	if cause != nil {
		rt.state.LastError = cause.Error()
	} else {
		rt.state.LastError = ""
	}
	_ = saveState(s.statePath(rt.library.ID), rt.state)
	return s.hooks.Status, rt.library.ID, status, rt.state.LastError
}

func invokeStatusHook(hook func(string, State, string), libraryID string, status State, lastError string) {
	if hook != nil {
		hook(libraryID, status, lastError)
	}
}

func (s *Service) setStatus(rt *libraryRuntime, status State, cause error) {
	rt.mu.Lock()
	hook, libraryID, st, lastError := s.applyStatusLocked(rt, status, cause)
	rt.mu.Unlock()
	invokeStatusHook(hook, libraryID, st, lastError)
}
func (s *Service) Status(libraryID string) (State, string) {
	s.mu.Lock()
	rt := s.libs[libraryID]
	s.mu.Unlock()
	if rt == nil {
		state := loadState(s.statePath(libraryID))
		return state.effectiveStatus(), state.LastError
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.state.effectiveStatus(), rt.state.LastError
}

func (s *Service) ManagedObjectExists(ctx context.Context, libraryID, objectPath string) (bool, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return false, err
	}
	lib := s.findLibrary(libraryID)
	if lib == nil || lib.Kind != model.LibraryKindRemote {
		return false, errors.New("cloud remote library not found")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return false, err
	}
	_, _, err = rt.store.Stat(ctx, objectPath)
	if err == ErrNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// OpenObject streams an artwork or stem object of the active remote library
// through the media cache.
func (s *Service) OpenObject(ctx context.Context, objectPath string) (*RangeReader, error) {
	if err := ValidateObjectPath(objectPath); err != nil || !(strings.HasPrefix(objectPath, "artwork/") || strings.HasPrefix(objectPath, "stems/") || strings.HasPrefix(objectPath, "media/") || strings.HasPrefix(objectPath, "media-g/")) {
		return nil, ErrIntegrity
	}
	lib := s.findLibrary(s.activeLibraryID())
	if lib == nil || lib.Kind != model.LibraryKindRemote {
		return nil, errors.New("no active cloud remote library")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return nil, err
	}
	return s.cache.OpenRangeReader(ctx, rt.store, lib.ID, objectPath, 0)
}

// ReadArtwork fetches a whole artwork object of the active remote library.
func (s *Service) ReadArtwork(ctx context.Context, objectPath string) ([]byte, error) {
	if !strings.HasPrefix(objectPath, "artwork/") {
		return nil, ErrIntegrity
	}
	reader, err := s.OpenObject(ctx, objectPath)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(reader)
}

var errRuntimeRetired = errors.New("remote library runtime was retired")

func runtimeRetired(rt *libraryRuntime) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.retired
}

func (s *Service) CheckLibrary(ctx context.Context, libraryID string) error {
	lib := s.findLibrary(libraryID)
	if lib == nil {
		return nil
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return err
	}
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return errRuntimeRetired
	}
	if err := s.prepareRuntimeForReconcile(ctx, rt); err != nil {
		if errors.Is(err, errReconcileDeferred) {
			return nil
		}
		return err
	}
	return s.reconcileRuntime(ctx, rt)
}

var errReconcileDeferred = errors.New("remote reconciliation deferred until the sync conflict is resolved")

func (s *Service) prepareRuntimeForReconcile(ctx context.Context, rt *libraryRuntime) error {
	rev, _, err := rt.store.Stat(ctx, snapshotObject)
	if err == ErrNotFound {
		rt.mu.Lock()
		if rt.state.Dirty {
			rt.mu.Unlock()
			return s.publishRuntimeSerialized(ctx, rt, false)
		}
		hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateUpToDate, nil)
		rt.mu.Unlock()
		invokeStatusHook(hook, libraryID, status, lastError)
		return nil
	}
	if err != nil {
		if errors.Is(err, ErrChoiceNeeded) {
			rt.mu.Lock()
			rt.state.ChoiceNeeded = true
			hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateChoiceNeeded, nil)
			rt.mu.Unlock()
			invokeStatusHook(hook, libraryID, status, lastError)
			return errReconcileDeferred
		}
		s.setStatus(rt, StateOffline, err)
		return err
	}
	rt.mu.Lock()
	if rev == rt.state.PublishedRev {
		if rt.state.Dirty {
			rt.mu.Unlock()
			return s.publishRuntimeSerialized(ctx, rt, false)
		}
		var (
			hook      func(string, State, string)
			libraryID string
			status    State
			lastError string
		)
		if rt.state.ChoiceNeeded {
			hook, libraryID, status, lastError = s.applyStatusLocked(rt, StateChoiceNeeded, nil)
		} else {
			hook, libraryID, status, lastError = s.applyStatusLocked(rt, StateUpToDate, nil)
		}
		rt.mu.Unlock()
		invokeStatusHook(hook, libraryID, status, lastError)
		return nil
	}
	if rt.state.Dirty || rt.state.ChoiceNeeded {
		rt.state.ChoiceNeeded = true
		hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateChoiceNeeded, nil)
		rt.mu.Unlock()
		invokeStatusHook(hook, libraryID, status, lastError)
		return errReconcileDeferred
	}
	expectedSeq := rt.state.MutationSeq
	rt.mu.Unlock()
	if err := s.adoptRemoteSerialized(ctx, rt, rev, &adoptLocalGuard{expectedSeq: expectedSeq}); errors.Is(err, ErrChoiceNeeded) {
		return errReconcileDeferred
	} else {
		return err
	}
}
func (s *Service) publishLibrary(ctx context.Context, id string, overwrite bool) error {
	lib := s.findLibrary(id)
	if lib == nil {
		return nil
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return err
	}
	return s.publishRuntime(ctx, rt, overwrite)
}
func (s *Service) publishRuntime(ctx context.Context, rt *libraryRuntime, overwrite bool) error {
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return errRuntimeRetired
	}
	return s.publishRuntimeSerialized(ctx, rt, overwrite)
}

type mediaReference struct {
	Path   string
	SongID string
}

func appendMediaReference(out []mediaReference, seen map[string]bool, songID string, value sql.NullString) []mediaReference {
	if !value.Valid {
		return out
	}
	p := strings.ReplaceAll(value.String, "\\", "/")
	for _, prefix := range []string{"media/", "media-g/", "stems/", "artwork/"} {
		if strings.HasPrefix(p, prefix) && !seen[p] {
			seen[p] = true
			return append(out, mediaReference{Path: p, SongID: songID})
		}
	}
	return out
}

func scanMediaReferences(rows *sql.Rows, out []mediaReference, seen map[string]bool, columns int) ([]mediaReference, error) {
	for rows.Next() {
		values := make([]sql.NullString, columns)
		dest := make([]any, columns)
		for i := range values {
			dest[i] = &values[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		songID := values[0].String
		for _, value := range values[1:] {
			out = appendMediaReference(out, seen, songID, value)
		}
	}
	return out, rows.Err()
}

func referencedMedia(dbPath string) ([]mediaReference, error) {
	db, err := sql.Open("sqlite", cache.SQLiteDSN(dbPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	seen := map[string]bool{}
	out := []mediaReference{}
	rows, err := db.Query(`SELECT hash,file_path,cdg_path,artwork_thumb_path,artwork_preview_path FROM songs`)
	if err != nil {
		return nil, err
	}
	out, err = scanMediaReferences(rows, out, seen, 5)
	closeErr := rows.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	rows, err = db.Query(`SELECT song_hash,vocals_path,accomp_path,drums_path,bass_path,other_path FROM stems`)
	if err != nil {
		return nil, err
	}
	out, err = scanMediaReferences(rows, out, seen, 6)
	closeErr = rows.Close()
	if err != nil {
		return nil, err
	}
	return out, closeErr
}
func vacuumSnapshot(liveDB string) (string, error) {
	tmp, err := os.CreateTemp("", "openkara-snapshot-*.db")
	if err != nil {
		return "", err
	}
	path := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(path)
	db, err := sql.Open("sqlite", cache.SQLiteDSN(liveDB))
	if err != nil {
		return "", err
	}
	escaped := strings.ReplaceAll(path, "'", "''")
	_, err = db.Exec(`VACUUM INTO '` + escaped + `'`)
	closeErr := db.Close()
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return "", closeErr
	}
	return path, nil
}

var errLocalMediaNotFound = errors.New("local media file not found")

func uploadFile(ctx context.Context, store Store, root, rel string) error {
	if _, _, err := store.Stat(ctx, rel); err == nil {
		return nil
	} else if err != ErrNotFound {
		return err
	}
	f, err := os.Open(filepath.Join(root, filepath.FromSlash(rel)))
	if os.IsNotExist(err) {
		return errLocalMediaNotFound
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	_, err = store.Put(ctx, rel, f, st.Size(), "")
	if err == ErrConflict {
		// Immutable media is content-addressed; an existing object is already the needed object.
		return nil
	}
	return err
}

func (s *Service) recordUpload(rt *libraryRuntime, snapshot model.UploadStatusSnapshot) {
	rt.mu.Lock()
	captureObjectIDs(rt.store, &rt.state)
	if rt.state.UploadStatuses == nil {
		rt.state.UploadStatuses = map[string]model.UploadStatusSnapshot{}
	}
	rt.state.UploadStatuses[snapshot.SongID] = snapshot
	_ = saveState(s.statePath(rt.library.ID), rt.state)
	hook := s.hooks.Upload
	rt.mu.Unlock()
	if hook != nil {
		hook(snapshot)
	}
}

func uploadFailure(err error) *model.CommandError {
	return &model.CommandError{Code: model.ErrRemoteRepositoryUnavailable, Message: err.Error(), Retryable: true, Fallback: model.FallbackRetry}
}

func (s *Service) UploadStatuses(ctx context.Context) ([]model.UploadStatusSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := []model.UploadStatusSnapshot{}
	for _, lib := range s.remoteLibraries() {
		s.mu.Lock()
		rt := s.libs[lib.ID]
		s.mu.Unlock()
		if rt != nil {
			rt.mu.Lock()
			for _, status := range rt.state.UploadStatuses {
				out = append(out, status)
			}
			rt.mu.Unlock()
			continue
		}
		for _, status := range loadState(s.statePath(lib.ID)).UploadStatuses {
			out = append(out, status)
		}
	}
	return out, nil
}

func deletableRemoteObjectPath(objectPath string) bool {
	if err := ValidateObjectPath(objectPath); err != nil {
		return false
	}
	for _, prefix := range []string{"media/", "media-g/", "stems/", "artwork/"} {
		if strings.HasPrefix(objectPath, prefix) {
			return true
		}
	}
	return false
}

func (s *Service) queueRemoteObjectDeletion(ctx context.Context, libraryID string, objectPaths []string, valid func(string) bool) error {
	lib := s.findLibrary(libraryID)
	if lib == nil || lib.Kind != model.LibraryKindRemote {
		return os.ErrNotExist
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return err
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.retired {
		return errRuntimeRetired
	}
	if rt.state.PendingDeletes == nil {
		rt.state.PendingDeletes = map[string]bool{}
	}
	for _, objectPath := range objectPaths {
		rel := strings.ReplaceAll(objectPath, "\\", "/")
		if !valid(rel) {
			return ErrIntegrity
		}
		rt.state.PendingDeletes[rel] = true
	}
	return saveState(s.statePath(rt.library.ID), rt.state)
}

// QueueStemObjectDeletion records remote stem objects made obsolete by a
// downgrade. They are deleted only after a published snapshot no longer
// references them, so a failed or interrupted downgrade cannot remove files
// still needed by the remote library.
func (s *Service) QueueStemObjectDeletion(ctx context.Context, songID string, objectPaths []string) error {
	libraryID := s.activeLibraryID()
	prefix := "stems/" + songID + "/"
	return s.queueRemoteObjectDeletion(ctx, libraryID, objectPaths, func(rel string) bool {
		return strings.HasPrefix(rel, prefix) && deletableRemoteObjectPath(rel)
	})
}

// QueueRemoteObjectDeletion records managed objects made obsolete by deleting
// a song. They are removed only after a published snapshot no longer references
// them, so other devices never lose media before they receive the deletion.
func (s *Service) QueueRemoteObjectDeletion(ctx context.Context, libraryID string, objectPaths []string) error {
	return s.queueRemoteObjectDeletion(ctx, libraryID, objectPaths, deletableRemoteObjectPath)
}

func (s *Service) processPendingDeletes(ctx context.Context, rt *libraryRuntime, referenced []mediaReference) error {
	rt.mu.Lock()
	if len(rt.state.PendingDeletes) == 0 {
		rt.mu.Unlock()
		return nil
	}
	paths := make([]string, 0, len(rt.state.PendingDeletes))
	for objectPath := range rt.state.PendingDeletes {
		paths = append(paths, objectPath)
	}
	rt.mu.Unlock()
	deleter, ok := rt.store.(objectDeleter)
	if !ok {
		return errors.New("remote provider does not support deletion")
	}
	referencedPaths := map[string]bool{}
	for _, ref := range referenced {
		referencedPaths[ref.Path] = true
	}
	sort.Strings(paths)
	var firstErr error
	deleted := make([]string, 0, len(paths))
	for _, objectPath := range paths {
		if referencedPaths[objectPath] {
			continue
		}
		if err := deleter.Delete(ctx, objectPath); err != nil && !errors.Is(err, ErrNotFound) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		deleted = append(deleted, objectPath)
	}
	rt.mu.Lock()
	for _, objectPath := range deleted {
		delete(rt.state.PendingDeletes, objectPath)
		if rt.state.MediaUploaded != nil {
			delete(rt.state.MediaUploaded, objectPath)
		}
	}
	if len(rt.state.PendingDeletes) == 0 {
		rt.state.PendingDeletes = nil
	}
	_ = saveState(s.statePath(rt.library.ID), rt.state)
	rt.mu.Unlock()
	return firstErr
}

func (s *Service) publishRuntimeSerialized(ctx context.Context, rt *libraryRuntime, overwrite bool) error {
	return s.publishRuntimeFromMediaRoot(ctx, rt, overwrite, "")
}

func (s *Service) publishRuntimeFromMediaRoot(ctx context.Context, rt *libraryRuntime, overwrite bool, mediaRootOverride string) error {
	id := rt.library.ID
	fail := func(err error) error {
		s.setStatus(rt, StateOffline, err)
		return err
	}
	s.setStatus(rt, StatePublishing, nil)
	dbRoot := s.dbRootFor(rt.library)
	mediaRoot := dbRoot
	if rt.library.Kind == model.LibraryKindSyncedFolder && rt.library.RootPath != "" {
		mediaRoot = rt.library.RootPath
	}
	if mediaRootOverride != "" {
		mediaRoot = mediaRootOverride
	}
	liveDB := liveDBPath(dbRoot)
	if _, err := os.Stat(liveDB); err != nil {
		return fail(err)
	}
	rt.mu.Lock()
	mutationSeq := rt.state.MutationSeq
	publishedRev := rt.state.PublishedRev
	mediaUploaded := make(map[string]bool, len(rt.state.MediaUploaded))
	for path, uploaded := range rt.state.MediaUploaded {
		mediaUploaded[path] = uploaded
	}
	rt.mu.Unlock()
	snapshot, err := vacuumSnapshot(liveDB)
	if err != nil {
		return fail(err)
	}
	defer os.Remove(snapshot)
	media, err := referencedMedia(snapshot)
	if err != nil {
		return fail(err)
	}
	groups := map[string][]string{}
	order := []string{}
	for _, ref := range media {
		if mediaUploaded[ref.Path] {
			continue
		}
		songID := ref.SongID
		if songID == "" {
			songID = ref.Path
		}
		if _, ok := groups[songID]; !ok {
			order = append(order, songID)
		}
		groups[songID] = append(groups[songID], ref.Path)
	}
	for _, songID := range order {
		remoteID := rt.library.ID
		s.recordUpload(rt, model.UploadStatusSnapshot{SongID: songID, State: model.UploadRunning, Percent: 0, RemoteLibraryID: &remoteID})
		var uploadErr error
		missing := 0
		for _, rel := range groups[songID] {
			if err := uploadFile(ctx, rt.store, mediaRoot, rel); err != nil {
				if errors.Is(err, errLocalMediaNotFound) {
					missing++
					continue
				}
				s.recordUpload(rt, model.UploadStatusSnapshot{SongID: songID, State: model.UploadFailed, Percent: 0, RemoteLibraryID: &remoteID, Error: uploadFailure(err)})
				uploadErr = err
				break
			}
			rt.mu.Lock()
			if rt.state.MediaUploaded == nil {
				rt.state.MediaUploaded = map[string]bool{}
			}
			rt.state.MediaUploaded[rel] = true
			rt.mu.Unlock()
		}
		if uploadErr != nil {
			return fail(uploadErr)
		}
		if missing != 0 {
			detail := fmt.Sprintf("%d referenced media file(s) are missing locally and remotely", missing)
			s.recordUpload(rt, model.UploadStatusSnapshot{SongID: songID, State: model.UploadSkipped, Percent: 0, RemoteLibraryID: &remoteID, Detail: &detail})
			continue
		}
		s.recordUpload(rt, model.UploadStatusSnapshot{SongID: songID, State: model.UploadCompleted, Percent: 100, RemoteLibraryID: &remoteID})
	}
	f, err := os.Open(snapshot)
	if err != nil {
		return fail(err)
	}
	st, _ := f.Stat()
	ifRev := publishedRev
	if overwrite {
		rev, _, statErr := rt.store.Stat(ctx, snapshotObject)
		if statErr != nil && statErr != ErrNotFound {
			_ = f.Close()
			return fail(statErr)
		}
		ifRev = rev
	}
	newRev, putErr := rt.store.Put(ctx, snapshotObject, f, st.Size(), ifRev)
	_ = f.Close()
	if putErr == ErrConflict {
		rt.mu.Lock()
		rt.state.ChoiceNeeded = true
		hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateChoiceNeeded, nil)
		rt.mu.Unlock()
		invokeStatusHook(hook, libraryID, status, lastError)
		return putErr
	}
	if putErr != nil {
		return fail(putErr)
	}
	rt.mu.Lock()
	rt.state.PublishedRev = newRev
	rt.state.ChoiceNeeded = false
	rt.mu.Unlock()
	if err := s.processPendingDeletes(ctx, rt, media); err != nil {
		return fail(err)
	}
	rt.mu.Lock()
	stillDirty := rt.state.MutationSeq != mutationSeq
	var (
		hook      func(string, State, string)
		libraryID string
		status    State
		lastError string
	)
	if !stillDirty {
		rt.state.Dirty = false
		hook, libraryID, status, lastError = s.applyStatusLocked(rt, StateUpToDate, nil)
	} else {
		rt.state.Dirty = true
		hook, libraryID, status, lastError = s.applyStatusLocked(rt, StatePublishing, nil)
	}
	rt.mu.Unlock()
	invokeStatusHook(hook, libraryID, status, lastError)
	if stillDirty {
		s.enqueueDirty(id)
	}
	return nil
}

func syncDir(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	return firstError(syncErr, closeErr)
}

func removeSQLiteSidecars(dbPath string) error {
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(dbPath + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func validateSnapshotDatabase(path string) error {
	db, err := sql.Open("sqlite", cache.SQLiteDSN(path))
	if err != nil {
		return fmt.Errorf("%w: invalid downloaded library snapshot: %v", ErrIntegrity, err)
	}
	var quickCheck string
	quickErr := db.QueryRow(`PRAGMA quick_check`).Scan(&quickCheck)
	closeErr := db.Close()
	if quickErr != nil {
		return fmt.Errorf("%w: invalid downloaded library snapshot: %v", ErrIntegrity, quickErr)
	}
	if closeErr != nil {
		return fmt.Errorf("%w: invalid downloaded library snapshot: %v", ErrIntegrity, closeErr)
	}
	if quickCheck != "ok" {
		return fmt.Errorf("%w: invalid downloaded library snapshot", ErrIntegrity)
	}
	return nil
}
func (s *Service) activeLibraryID() string {
	if s.cfg == nil {
		return ""
	}
	cfgValue := s.cfg.Config()
	if cfgValue.ActiveLibraryID == nil {
		return ""
	}
	return *cfgValue.ActiveLibraryID
}

type adoptLocalGuard struct {
	expectedSeq uint64
}

func (s *Service) adoptRemote(ctx context.Context, rt *libraryRuntime, expectedRev string) error {
	return s.adoptRemoteSnapshot(ctx, rt, expectedRev, "")
}

func (s *Service) adoptRemoteSnapshot(ctx context.Context, rt *libraryRuntime, expectedRev, snapshotPath string) error {
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return errRuntimeRetired
	}
	rt.mu.Lock()
	if rt.state.Dirty || rt.state.ChoiceNeeded {
		rt.state.ChoiceNeeded = true
		hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateChoiceNeeded, nil)
		rt.mu.Unlock()
		invokeStatusHook(hook, libraryID, status, lastError)
		return ErrChoiceNeeded
	}
	expectedSeq := rt.state.MutationSeq
	rt.mu.Unlock()
	return s.adoptRemoteSerializedSnapshot(ctx, rt, expectedRev, &adoptLocalGuard{expectedSeq: expectedSeq}, snapshotPath)
}
func (s *Service) adoptRemoteSerialized(ctx context.Context, rt *libraryRuntime, expectedRev string, guard *adoptLocalGuard) error {
	return s.adoptRemoteSerializedSnapshot(ctx, rt, expectedRev, guard, "")
}

func (s *Service) adoptRemoteSerializedSnapshot(ctx context.Context, rt *libraryRuntime, expectedRev string, guard *adoptLocalGuard, snapshotPath string) error {
	id := rt.library.ID
	fail := func(err error) error {
		s.setStatus(rt, StateOffline, err)
		return err
	}
	root := s.dbRootFor(rt.library)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fail(err)
	}
	dbPath := liveDBPath(root)
	tmp := snapshotPath
	if tmp == "" {
		tmp = dbPath + ".incoming"
		reader, err := rt.store.ReadRange(ctx, snapshotObject, 0, -1)
		if err != nil {
			return fail(err)
		}
		out, err := os.Create(tmp)
		if err != nil {
			_ = reader.Close()
			return fail(err)
		}
		_, copyErr := io.Copy(out, reader)
		readerCloseErr := reader.Close()
		syncErr := out.Sync()
		closeErr := out.Close()
		if err := firstError(copyErr, readerCloseErr, syncErr, closeErr); err != nil {
			_ = os.Remove(tmp)
			return fail(err)
		}
		if err := validateSnapshotDatabase(tmp); err != nil {
			_ = os.Remove(tmp)
			_ = removeSQLiteSidecars(tmp)
			return fail(err)
		}
	} else if _, err := os.Stat(tmp); err != nil {
		return fail(err)
	}
	rt.mu.Lock()
	if guard != nil && (rt.state.Dirty || rt.state.ChoiceNeeded || rt.state.MutationSeq != guard.expectedSeq || rt.pendingMutationSignals.Load() != 0) {
		rt.state.ChoiceNeeded = true
		hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateChoiceNeeded, nil)
		rt.mu.Unlock()
		_ = os.Remove(tmp)
		invokeStatusHook(hook, libraryID, status, lastError)
		return ErrChoiceNeeded
	}
	failSwapLocked := func(err error, removeTmp bool) error {
		hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateOffline, err)
		rt.mu.Unlock()
		if removeTmp {
			_ = os.Remove(tmp)
		}
		invokeStatusHook(hook, libraryID, status, lastError)
		return err
	}
	active := s.activeLibraryID() == id
	if active && s.library.CloseActive != nil {
		s.library.CloseActive()
	}
	if err := removeSQLiteSidecars(dbPath); err != nil {
		return failSwapLocked(err, true)
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		return failSwapLocked(err, true)
	}
	if err := syncDir(filepath.Dir(dbPath)); err != nil {
		return failSwapLocked(err, false)
	}
	mutationSeq := rt.state.MutationSeq
	rt.mu.Unlock()
	if active && s.library.OpenActive != nil {
		if openErr := s.library.OpenActive(); openErr != nil {
			return fail(openErr)
		}
	}
	rt.mu.Lock()
	rt.state.PublishedRev = expectedRev
	rt.state.ChoiceNeeded = false
	stillDirty := rt.state.MutationSeq != mutationSeq
	var (
		hook      func(string, State, string)
		libraryID string
		status    State
		lastError string
	)
	if !stillDirty {
		rt.state.Dirty = false
		hook, libraryID, status, lastError = s.applyStatusLocked(rt, StateUpToDate, nil)
	} else {
		rt.state.Dirty = true
		hook, libraryID, status, lastError = s.applyStatusLocked(rt, StatePublishing, nil)
	}
	adoptedHook := s.hooks.Adopted
	rt.mu.Unlock()
	if active && adoptedHook != nil {
		adoptedHook(id)
	}
	invokeStatusHook(hook, libraryID, status, lastError)
	if stillDirty {
		s.enqueueDirty(id)
	}
	return nil
}

type objectChoiceStore interface {
	ObjectChoices(context.Context, string) ([]ObjectChoice, error)
	ChooseObject(context.Context, string, string) error
}

// SnapshotChoices lists the duplicate snapshot objects that need a user choice.
func (s *Service) SnapshotChoices(ctx context.Context, libraryID string) ([]ObjectChoice, error) {
	lib := s.findLibrary(libraryID)
	if lib == nil {
		return nil, errors.New("synced library not found")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return nil, err
	}
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return nil, errRuntimeRetired
	}
	chooser, ok := rt.store.(objectChoiceStore)
	if !ok {
		return nil, nil
	}
	_, _, statErr := rt.store.Stat(ctx, snapshotObject)
	if statErr == nil || errors.Is(statErr, ErrNotFound) {
		return nil, nil
	}
	if !errors.Is(statErr, ErrChoiceNeeded) {
		return nil, statErr
	}
	return chooser.ObjectChoices(ctx, snapshotObject)
}

// ChooseSnapshot remembers one duplicate Drive snapshot and retries synchronization.
func (s *Service) ChooseSnapshot(ctx context.Context, libraryID, fileID string) error {
	lib := s.findLibrary(libraryID)
	if lib == nil {
		return errors.New("synced library not found")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return err
	}
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return errRuntimeRetired
	}
	chooser, ok := rt.store.(objectChoiceStore)
	if !ok {
		return errors.New("remote provider does not expose object choices")
	}
	var remembered rememberedObjectIDsStore
	beforeIDs := map[string]string(nil)
	if store, ok := rt.store.(rememberedObjectIDsStore); ok {
		remembered = store
		beforeIDs = store.RememberedObjectIDs()
	}
	if err := chooser.ChooseObject(ctx, snapshotObject, fileID); err != nil {
		return err
	}
	restoreChoice := func() {
		if remembered != nil {
			remembered.SetRememberedObjectIDs(beforeIDs)
		}
		rt.mu.Lock()
		rt.state.ObjectIDs = beforeIDs
		rt.state.ChoiceNeeded = true
		_ = saveState(s.statePath(rt.library.ID), rt.state)
		rt.mu.Unlock()
	}
	rt.mu.Lock()
	beforeRev := rt.state.PublishedRev
	rt.state.ChoiceNeeded = false
	saveErr := saveState(s.statePath(rt.library.ID), rt.state)
	rt.mu.Unlock()
	if saveErr != nil {
		restoreChoice()
		return saveErr
	}
	checkErr := s.prepareRuntimeForReconcile(ctx, rt)
	if errors.Is(checkErr, errReconcileDeferred) {
		checkErr = nil
	} else if checkErr == nil {
		checkErr = s.reconcileRuntime(ctx, rt)
	}
	if checkErr == nil {
		return nil
	}
	rt.mu.Lock()
	adopted := rt.state.PublishedRev != beforeRev
	rt.mu.Unlock()
	if !adopted {
		restoreChoice()
	}
	return checkErr
}

func (s *Service) Resolve(ctx context.Context, libraryID string, keepLocal bool) error {
	lib := s.findLibrary(libraryID)
	if lib == nil {
		return errors.New("synced library not found")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return err
	}
	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return errRuntimeRetired
	}
	if keepLocal {
		return s.publishRuntimeSerialized(ctx, rt, true)
	}
	rev, _, err := rt.store.Stat(ctx, snapshotObject)
	if err != nil {
		s.setStatus(rt, StateOffline, err)
		return err
	}
	return s.adoptRemoteSerialized(ctx, rt, rev, nil)
}

type objectDeleter interface {
	Delete(ctx context.Context, path string) error
}

type emptyFolderDeleter interface {
	DeleteFolderIfEmpty(ctx context.Context, path string) error
}

func remoteOwnedObjectPaths(dbPath string) []string {
	paths := []string{snapshotObject, ".openkara-library"}
	if media, err := referencedMedia(dbPath); err == nil {
		seen := map[string]bool{snapshotObject: true, ".openkara-library": true}
		for _, ref := range media {
			if !seen[ref.Path] {
				seen[ref.Path] = true
				paths = append(paths, ref.Path)
			}
		}
	}
	return paths
}

func remoteDeletionFolders(paths []string) []string {
	set := map[string]bool{"media": true, "media-g": true, "stems": true, "artwork": true}
	for _, objectPath := range paths {
		for _, dir := range directoryChain(pathDir(objectPath)) {
			set[dir] = true
		}
	}
	out := make([]string, 0, len(set))
	for dir := range set {
		out = append(out, dir)
	}
	sort.Slice(out, func(i, j int) bool {
		idepth, jdepth := strings.Count(out[i], "/"), strings.Count(out[j], "/")
		if idepth != jdepth {
			return idepth > jdepth
		}
		return out[i] < out[j]
	})
	return append(out, "")
}

func pathDir(objectPath string) string {
	dir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(objectPath)))
	if dir == "." {
		return ""
	}
	return dir
}

func deleteRemoteOwnedObjects(ctx context.Context, store Store, dbPath string) error {
	deleter, ok := store.(objectDeleter)
	if !ok {
		return errors.New("remote provider does not support deletion")
	}
	var firstErr error
	remember := func(err error) {
		if err != nil && !errors.Is(err, ErrNotFound) && firstErr == nil {
			firstErr = err
		}
	}
	paths := remoteOwnedObjectPaths(dbPath)
	for _, objectPath := range paths {
		remember(deleter.Delete(ctx, objectPath))
	}
	// Cloud folder deletes are unconditional recursive deletes after a separate
	// emptiness check, so a concurrent upload can be destroyed. Only the local
	// filesystem has an atomic empty-directory remove; leave empty cloud folders behind.
	if _, local := store.(*FileStore); local {
		if folders, ok := store.(emptyFolderDeleter); ok {
			for _, dir := range remoteDeletionFolders(paths) {
				remember(folders.DeleteFolderIfEmpty(ctx, dir))
			}
		}
	}
	return firstErr
}

// DeleteLibrary unregisters a synced repository. deleteRemote also asks the
// provider to delete the hosted repository contents; access failures do not
// block local cleanup and are reported through RemoteRepositoryDeleted=false.
func (s *Service) DeleteLibrary(ctx context.Context, libraryID string, deleteRemote bool) (model.DeleteLibraryResult, error) {
	var victim *model.RegisteredLibrary
	cfg := s.cfg.Config()
	for i := range cfg.Libraries {
		if cfg.Libraries[i].ID == libraryID {
			copy := cfg.Libraries[i]
			victim = &copy
		}
	}
	if victim == nil {
		return model.DeleteLibraryResult{}, fmt.Errorf("library %s not found", libraryID)
	}
	if !syncedLibraryKind(victim.Kind) {
		return model.DeleteLibraryResult{}, errors.New("local library deletion is handled by the library service")
	}

	var deleted *bool
	if deleteRemote {
		remoteDeleted := false
		var store Store
		var err error
		unsafeDriveRoot := victim.Provider != nil && *victim.Provider == model.RemoteProviderGoogleDrive && (victim.RemoteRootLocator == "" || victim.RemoteRootLocator == "root")
		if victim.Kind == model.LibraryKindSyncedFolder {
			store = NewFileStore(victim.RootPath)
		} else if !unsafeDriveRoot {
			var rt *libraryRuntime
			rt, err = s.runtimeFor(ctx, *victim)
			if rt != nil {
				store = rt.store
			}
		}
		if err == nil && store != nil {
			remoteDeleted = deleteRemoteOwnedObjects(ctx, store, liveDBPath(s.dbRootFor(*victim))) == nil
		}
		deleted = &remoteDeleted
	}

	wasActive := cfg.ActiveLibraryID != nil && *cfg.ActiveLibraryID == libraryID
	if wasActive && s.library.CloseActive != nil {
		s.library.CloseActive()
	}
	if err := s.cfg.Update(func(c *config.AppConfig) {
		out := c.Libraries[:0]
		for _, lib := range c.Libraries {
			if lib.ID != libraryID {
				out = append(out, lib)
			}
		}
		c.Libraries = out
		if c.ActiveLibraryID != nil && *c.ActiveLibraryID == libraryID {
			c.ActiveLibraryID = nil
			if len(out) > 0 {
				c.ActiveLibraryID = &out[0].ID
			}
		}
	}); err != nil {
		return model.DeleteLibraryResult{}, err
	}
	if s.creds != nil {
		_ = s.creds.Delete(credentialServiceName, libraryID)
	}
	s.retireRuntime(libraryID)
	_ = os.RemoveAll(s.liveRoot(libraryID))
	if wasActive && s.library.OpenActive != nil {
		_ = s.library.OpenActive()
	}
	snap := model.LibraryRegistrySnapshot{ActiveLibraryID: s.cfg.Config().ActiveLibraryID, Libraries: s.cfg.Config().Libraries}
	return model.DeleteLibraryResult{Registry: snap, RemoteRepositoryDeleted: deleted}, nil
}

func upsertActiveLibrary(cfg *config.Manager, lib model.RegisteredLibrary) error {
	return cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID == lib.ID {
				c.Libraries[i] = lib
				c.ActiveLibraryID = &c.Libraries[i].ID
				return
			}
		}
		c.Libraries = append(c.Libraries, lib)
		c.ActiveLibraryID = &c.Libraries[len(c.Libraries)-1].ID
	})
}
func (s *Service) MirrorLocalLibrary(ctx context.Context, localLibraryID, remoteLibraryID string) (err error) {
	local := s.findLibrary(localLibraryID)
	if local == nil || local.Kind != model.LibraryKindLocal || local.RootPath == "" {
		return errors.New("the source library must be a local library")
	}
	target := s.findLibrary(remoteLibraryID)
	if target == nil || !syncedLibraryKind(target.Kind) {
		return errors.New("the target library must be a synced library")
	}
	if target.Kind == model.LibraryKindSyncedFolder && target.RootPath == local.RootPath {
		return errors.New("the source and target libraries are the same folder")
	}
	if _, err := librarypkg.OpenRoot(local.RootPath); err != nil {
		return err
	}
	rt, err := s.runtimeFor(ctx, *target)
	if err != nil {
		return err
	}
	dbRoot := s.dbRootFor(*target)
	mediaRoot := dbRoot
	if target.Kind == model.LibraryKindSyncedFolder && target.RootPath != "" {
		mediaRoot = target.RootPath
	}
	if err := os.MkdirAll(dbRoot, 0o755); err != nil {
		return err
	}
	snapshot, err := vacuumSnapshot(filepath.Join(local.RootPath, cache.LibraryDatabaseFilename))
	if err != nil {
		return err
	}
	defer os.Remove(snapshot)

	rt.reconcileMu.Lock()
	defer rt.reconcileMu.Unlock()
	if runtimeRetired(rt) {
		return errRuntimeRetired
	}
	active := s.activeLibraryID() == target.ID
	closed := false
	if active && s.library.CloseActive != nil {
		s.library.CloseActive()
		closed = true
	}
	defer func() {
		if closed && s.library.OpenActive != nil {
			if openErr := s.library.OpenActive(); err == nil {
				err = openErr
			}
		}
	}()
	if target.Kind == model.LibraryKindSyncedFolder {
		for _, dir := range []string{"media", "media-g"} {
			if err := copyDirectoryTree(filepath.Join(local.RootPath, dir), filepath.Join(mediaRoot, dir)); err != nil {
				return err
			}
		}
	} else {
		mediaRoot = local.RootPath
	}
	dbPath := liveDBPath(dbRoot)
	tmp := dbPath + ".incoming"
	in, err := os.Open(snapshot)
	if err != nil {
		return err
	}
	out, err := os.Create(tmp)
	if err == nil {
		_, err = io.Copy(out, in)
	}
	closeErrs := []error{in.Close()}
	if out != nil {
		closeErrs = append(closeErrs, out.Sync(), out.Close())
	}
	if err := firstError(append([]error{err}, closeErrs...)...); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := removeSQLiteSidecars(dbPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := syncDir(filepath.Dir(dbPath)); err != nil {
		return err
	}
	rt.mu.Lock()
	rt.state.MediaUploaded = map[string]bool{}
	rt.state.MutationSeq++
	rt.mu.Unlock()
	return s.publishRuntimeFromMediaRoot(ctx, rt, true, mediaRoot)
}

func (s *Service) markRuntimeChoiceNeeded(rt *libraryRuntime) {
	rt.mu.Lock()
	rt.state.ChoiceNeeded = true
	hook, libraryID, status, lastError := s.applyStatusLocked(rt, StateChoiceNeeded, nil)
	rt.mu.Unlock()
	invokeStatusHook(hook, libraryID, status, lastError)
}

func (s *Service) publishInitializedLocal(ctx context.Context, rt *libraryRuntime, dbPath string) error {
	db, err := cache.Open(dbPath)
	if err != nil {
		return err
	}
	if err := db.Close(); err != nil {
		return err
	}
	s.markRuntimeDirty(rt)
	return s.publishRuntime(ctx, rt, false)
}

func (s *Service) initializeLibrary(ctx context.Context, lib model.RegisteredLibrary, dbPath string) error {
	rt, err := s.runtimeFor(ctx, lib)
	if err != nil {
		return err
	}
	if rev, _, err := rt.store.Stat(ctx, snapshotObject); err == nil {
		return s.adoptRemote(ctx, rt, rev)
	} else if errors.Is(err, ErrChoiceNeeded) {
		s.markRuntimeChoiceNeeded(rt)
		return nil
	} else if err != ErrNotFound {
		return err
	}
	return s.publishInitializedLocal(ctx, rt, dbPath)
}

func (s *Service) initializeLibraryWithRelocation(ctx context.Context, lib model.RegisteredLibrary, dbPath string, plan relocationSnapshotPlan) error {
	rt, err := s.runtimeFor(ctx, lib)
	if err != nil {
		return err
	}
	if plan.choiceNeeded {
		s.markRuntimeChoiceNeeded(rt)
		return nil
	}
	if plan.present {
		return s.adoptRemoteSnapshot(ctx, rt, plan.rev, plan.path)
	}
	return s.publishInitializedLocal(ctx, rt, dbPath)
}

func (s *Service) CacheStats(ctx context.Context) (model.RemoteCacheStats, error) {
	return s.cache.Stats(ctx)
}
func (s *Service) SetCacheLimit(ctx context.Context, bytes uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.cache.SetLimit(bytes)
	return nil
}
func (s *Service) ClearCache(ctx context.Context) error { return s.cache.Clear(ctx) }
func (s *Service) setSongPinned(ctx context.Context, songHash string, pinned bool) error {
	rel, err := s.portableMediaPath(ctx, songHash)
	if err != nil {
		return err
	}
	if pinned {
		return s.cache.Pin(ctx, s.activeLibraryID(), rel)
	}
	return s.cache.Unpin(ctx, s.activeLibraryID(), rel)
}
func (s *Service) PinSong(ctx context.Context, songHash string) error {
	return s.setSongPinned(ctx, songHash, true)
}
func (s *Service) UnpinSong(ctx context.Context, songHash string) error {
	return s.setSongPinned(ctx, songHash, false)
}
func (s *Service) portableMediaPath(ctx context.Context, songHash string) (string, error) {
	if s.library.SongMediaPath == nil {
		return "", errors.New("library service media lookup is unavailable")
	}
	rel, err := s.library.SongMediaPath(ctx, songHash)
	if err != nil {
		return "", err
	}
	rel = strings.ReplaceAll(rel, "\\", "/")
	if err := ValidateObjectPath(rel); err != nil || (!strings.HasPrefix(rel, "media/") && !strings.HasPrefix(rel, "media-g/")) {
		return "", ErrIntegrity
	}
	return rel, nil
}

func validRegularLocalFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// MaterializeStem downloads a portable cloud stem object into the library's
// local working copy and returns that local path. It is used by operations
// such as four-to-two-stem downgrading, which must decode bytes rather than
// stream playback.
func (s *Service) MaterializeStem(ctx context.Context, songID, objectPath string) (string, error) {
	cfgValue := s.cfg.Config()
	active := cfgValue.ActiveLibrary()
	if active == nil || active.Kind != model.LibraryKindRemote {
		return "", os.ErrNotExist
	}
	rel := strings.ReplaceAll(objectPath, "\\", "/")
	prefix := "stems/" + songID + "/"
	if err := ValidateObjectPath(rel); err != nil || !strings.HasPrefix(rel, prefix) {
		return "", ErrIntegrity
	}
	rt, err := s.runtimeFor(ctx, *active)
	if err != nil {
		return "", err
	}
	local := filepath.Join(s.dbRootFor(*active), filepath.FromSlash(rel))
	if validRegularLocalFile(local) {
		return local, nil
	}
	reader, err := s.cache.OpenRangeReader(ctx, rt.store, active.ID, rel, 0)
	if err != nil {
		return "", err
	}
	defer reader.Close()
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		return "", err
	}
	out, err := os.CreateTemp(filepath.Dir(local), ".stem-download-*")
	if err != nil {
		return "", err
	}
	tmp := out.Name()
	_, copyErr := io.Copy(out, reader)
	syncErr := out.Sync()
	closeErr := out.Close()
	if err := firstError(copyErr, syncErr, closeErr); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, local); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return local, nil
}

func (s *Service) openRangeReaderMode(ctx context.Context, songID string, background bool) (io.ReadSeekCloser, int64, error) {
	cfgValue := s.cfg.Config()
	active := cfgValue.ActiveLibrary()
	if active == nil || active.Kind != model.LibraryKindRemote {
		return nil, 0, os.ErrNotExist
	}
	rt, err := s.runtimeFor(ctx, *active)
	if err != nil {
		return nil, 0, err
	}
	rel, err := s.portableMediaPath(ctx, songID)
	if err != nil {
		return nil, 0, err
	}
	var reader *RangeReader
	if background {
		reader, err = s.cache.OpenBackgroundRangeReader(ctx, rt.store, active.ID, rel, 0)
	} else {
		reader, err = s.cache.OpenRangeReader(ctx, rt.store, active.ID, rel, 0)
	}
	if err != nil {
		return nil, 0, err
	}
	return reader, int64(reader.Size()), nil
}

func (s *Service) OpenRangeReader(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error) {
	return s.openRangeReaderMode(ctx, songID, false)
}

// OpenBackgroundRangeReader opens a low-priority media stream (for waveforms
// and background pre-warming) that yields to foreground playback demand.
func (s *Service) OpenBackgroundRangeReader(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error) {
	return s.openRangeReaderMode(ctx, songID, true)
}

// WarmMedia prefetches the leading bytes (and tail probe block for OGG/M4A) of
// a remote song's stems or original audio into MediaCache at low priority so
// clicking Play starts with zero network round trips.
func (s *Service) WarmMedia(ctx context.Context, songID string, stemPaths []string, bytes uint64) {
	if bytes == 0 {
		bytes = cacheBlock
	}
	cfgValue := s.cfg.Config()
	active := cfgValue.ActiveLibrary()
	if active == nil || active.Kind != model.LibraryKindRemote {
		return
	}
	rt, err := s.runtimeFor(ctx, *active)
	if err != nil {
		return
	}
	targets := make([]string, 0, max(1, len(stemPaths)))
	for _, p := range stemPaths {
		if p == "" || filepath.IsAbs(p) {
			continue
		}
		rel := strings.ReplaceAll(p, "\\", "/")
		if ValidateObjectPath(rel) == nil && isImmutableMediaPath(rel) {
			targets = append(targets, rel)
		}
	}
	if len(targets) == 0 {
		rel, err := s.portableMediaPath(ctx, songID)
		if err != nil {
			return
		}
		targets = append(targets, rel)
	}
	var wg sync.WaitGroup
	for _, rel := range targets {
		wg.Add(1)
		go func(objectPath string) {
			defer wg.Done()
			reader, err := s.cache.OpenBackgroundRangeReader(ctx, rt.store, active.ID, objectPath, 0)
			if err != nil {
				return
			}
			size, rev := reader.Size(), reader.Revision()
			_ = reader.Close()
			if size == 0 {
				return
			}
			headEnd := min(bytes, size)
			var objWG sync.WaitGroup
			objWG.Add(1)
			go func() {
				defer objWG.Done()
				_ = s.cache.prefetchRangeMode(ctx, rt.store, active.ID, objectPath, rev, size, 0, headEnd, true)
			}()
			if needsTailProbe(objectPath) && size > headEnd {
				tailStart := rangeStart(size - 1)
				if tailStart >= headEnd {
					objWG.Add(1)
					go func() {
						defer objWG.Done()
						_ = s.cache.prefetchRangeMode(ctx, rt.store, active.ID, objectPath, rev, size, tailStart, size, true)
					}()
				}
			}
			objWG.Wait()
		}(rel)
	}
	wg.Wait()
}
