package remote

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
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
	CloseActive        func()
	OpenActive         func() error
	SongMediaPath      func(context.Context, string) (string, error)
	ActiveSongsChanged func()
}

type ServiceOption func(*Service)

func WithProviderFactory(factory ProviderFactoryFunc) ServiceOption {
	return func(s *Service) { s.factory = factory }
}

type libraryState struct {
	SnapshotPin    *snapshotPin                          `json:"snapshot_pin,omitempty"`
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
	stateJournalDirty bool
	stateJournalTimer *time.Timer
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

func (s *Service) SetHooks(h Hooks) { s.hooks = h }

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
		s.flushStateJournal(rt)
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
	if p, ok := store.(*GoogleDriveProvider); ok {
		p.restoreSnapshotPin(lib, state.SnapshotPin)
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
			_ = s.writeStateJournalLocked(rt, critical)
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
	_ = s.writeStateJournalLocked(rt, critical)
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
	// An explicit snapshot pin can coexist with a separate local conflict.
	// Even matching revisions must not publish until the user resolves it.
	if rt.state.SnapshotPin != nil && rt.state.Dirty && rt.state.ChoiceNeeded {
		rt.mu.Unlock()
		s.markRuntimeChoiceNeeded(rt)
		return errReconcileDeferred
	}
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
