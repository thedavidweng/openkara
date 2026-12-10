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
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	librarypkg "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

const snapshotObject = "openkara.db"

type ProviderFactoryFunc func(ctx context.Context, library model.RegisteredLibrary) (Store, error)

type Hooks struct {
	UploadProgress func(model.RemoteSyncStatus)
	UploadComplete func(model.RemoteSyncStatus)
	Diagnostics    func(model.RemoteDiagnostics)
}

type ServiceOption func(*Service)

func WithProviderFactory(factory ProviderFactoryFunc) ServiceOption {
	return func(s *Service) { s.factory = factory }
}

type libraryState struct {
	PublishedRev string `json:"published_rev"`
	Dirty        bool   `json:"dirty"`
	ChoiceNeeded bool   `json:"choice_needed"`
	LastError    string `json:"last_error,omitempty"`
}

type libraryRuntime struct {
	library model.RegisteredLibrary
	store   Store
	state   libraryState
}

type Service struct {
	appData string
	cfg     *config.Manager
	creds   credentials.Store
	client  *http.Client
	cache   *MediaCache
	factory ProviderFactoryFunc
	hooks   Hooks

	mu       sync.Mutex
	sessions map[string]*authSession
	libs     map[string]*libraryRuntime
	status   map[string]string
	dirtyCh  chan string
	cancel   context.CancelFunc
	closeDB  func()
	openDB   func() error
}

func NewService(appData string, cfg *config.Manager, creds credentials.Store, opts ...ServiceOption) (*Service, error) {
	cacheDir := filepath.Join(appData, config.RemoteCacheDirName)
	limit := uint64(config.DefaultRemoteCacheBytesLimit)
	if cfg != nil {
		cfgValue := cfg.Config()
		limit = cfgValue.EffectiveRemoteCacheBytesLimit()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{appData: appData, cfg: cfg, creds: creds, client: &http.Client{Timeout: 30 * time.Second}, cache: NewMediaCache(cacheDir, limit), sessions: map[string]*authSession{}, libs: map[string]*libraryRuntime{}, status: map[string]string{}, dirtyCh: make(chan string, 32), cancel: cancel}
	for _, opt := range opts {
		opt(s)
	}
	go s.loop(ctx)
	return s, nil
}
func (s *Service) SetHooks(h Hooks) { s.hooks = h }
func (s *Service) SetLibraryHooks(closeDB func(), openDB func() error) {
	s.closeDB = closeDB
	s.openDB = openDB
}
func (s *Service) Close() error {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, session := range s.sessions {
		session.close()
	}
	return nil
}
func (s *Service) statePath(id string) string {
	return filepath.Join(s.appData, "libraries", id, "sync-state.json")
}
func (s *Service) liveRoot(id string) string { return filepath.Join(s.appData, "libraries", id) }
func liveDBPath(root string) string          { return filepath.Join(root, cache.LibraryDatabaseFilename) }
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
func (s *Service) providerFor(ctx context.Context, lib model.RegisteredLibrary) (Store, error) {
	if s.factory != nil {
		return s.factory(ctx, lib)
	}
	if lib.Provider == nil || lib.ConnectionConfig == nil {
		return nil, errors.New("remote library connection is incomplete")
	}
	switch *lib.Provider {
	case model.RemoteProviderGoogleDrive:
		secret, err := loadOAuthSecret(s.creds, lib.ID)
		if err != nil {
			return nil, err
		}
		manager := newOAuthTokenManager(s.creds, lib.ID, lib.ConnectionConfig.OAuthClientID, secret.ClientSecret, endpointEnv("OPENKARA_GOOGLE_TOKEN_URL", googleDriveTokenURL), s.client, secret)
		return NewGoogleDriveProvider(lib.RemoteRootLocator, manager, s.client), nil
	case model.RemoteProviderDropbox:
		secret, err := loadOAuthSecret(s.creds, lib.ID)
		if err != nil {
			return nil, err
		}
		manager := newOAuthTokenManager(s.creds, lib.ID, lib.ConnectionConfig.AppKey, secret.AppSecret, endpointEnv("OPENKARA_DROPBOX_TOKEN_URL", dropboxTokenURL), s.client, secret)
		return NewDropboxProvider(lib.RemoteRootLocator, manager, s.client), nil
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
	if lib.Kind == model.LibraryKindSyncedFolder {
		if err := MigrateLegacyManifest(ctx, store); err != nil {
			return nil, err
		}
	} else if err := MigrateLegacyManifest(ctx, store); err != nil {
		return nil, err
	}
	rt := &libraryRuntime{library: lib, store: store, state: loadState(s.statePath(lib.ID))}
	s.mu.Lock()
	s.libs[lib.ID] = rt
	s.mu.Unlock()
	return rt, nil
}
func (s *Service) remoteLibraries() []model.RegisteredLibrary {
	out := []model.RegisteredLibrary{}
	if s.cfg == nil {
		return out
	}
	for _, lib := range s.cfg.Config().Libraries {
		if lib.Kind == model.LibraryKindRemote || lib.Kind == model.LibraryKindSyncedFolder {
			out = append(out, lib)
		}
	}
	return out
}
func (s *Service) loop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.checkAll(ctx)
		case id := <-s.dirtyCh:
			time.Sleep(2 * time.Second)
			s.publishLibrary(ctx, id, false)
		}
	}
}
func (s *Service) checkAll(ctx context.Context) {
	for _, lib := range s.remoteLibraries() {
		_ = s.CheckLibrary(ctx, lib.ID)
	}
}
func (s *Service) TriggerSync()                                { s.checkAll(context.Background()) }
func (s *Service) RecoverOperations(ctx context.Context) error { s.checkAll(ctx); return nil }
func (s *Service) MarkDirty(libraryID string) {
	s.mu.Lock()
	if rt := s.libs[libraryID]; rt != nil {
		rt.state.Dirty = true
		_ = saveState(s.statePath(libraryID), rt.state)
		s.status[libraryID] = "offline"
	}
	s.mu.Unlock()
	select {
	case s.dirtyCh <- libraryID:
	default:
	}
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
	rev, _, err := rt.store.Stat(ctx, snapshotObject)
	if err == ErrNotFound {
		if rt.state.Dirty {
			return s.publishRuntime(ctx, rt, false)
		}
		return nil
	}
	if err != nil {
		s.setStatus(libraryID, "offline", err)
		return err
	}
	if rev == rt.state.PublishedRev {
		s.setStatus(libraryID, "up_to_date", nil)
		return nil
	}
	if rt.state.Dirty || rt.state.ChoiceNeeded {
		rt.state.ChoiceNeeded = true
		_ = saveState(s.statePath(libraryID), rt.state)
		s.setStatus(libraryID, "choice_needed", nil)
		s.emitDiagnostics()
		return nil
	}
	return s.adoptRemote(ctx, rt, rev)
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
func (s *Service) setStatus(id, status string, cause error) {
	s.mu.Lock()
	s.status[id] = status
	if rt := s.libs[id]; rt != nil {
		if cause != nil {
			rt.state.LastError = cause.Error()
		} else {
			rt.state.LastError = ""
		}
		_ = saveState(s.statePath(id), rt.state)
	}
	s.mu.Unlock()
	s.emitDiagnostics()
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
func appendMediaPath(out []string, seen map[string]bool, value sql.NullString) []string {
	if !value.Valid {
		return out
	}
	p := strings.ReplaceAll(value.String, "\\", "/")
	if (strings.HasPrefix(p, "media/") || strings.HasPrefix(p, "media-g/") || strings.HasPrefix(p, "stems/") || strings.HasPrefix(p, "artwork/")) && !seen[p] {
		seen[p] = true
		out = append(out, p)
	}
	return out
}
func referencedMedia(dbPath string) ([]string, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	seen := map[string]bool{}
	out := []string{}
	scan := func(query string, cols int) error {
		rows, err := db.Query(query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			values := make([]sql.NullString, cols)
			dest := make([]any, cols)
			for i := range values {
				dest[i] = &values[i]
			}
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			for _, value := range values {
				out = appendMediaPath(out, seen, value)
			}
		}
		return rows.Err()
	}
	if err := scan(`SELECT file_path,cdg_path,artwork_thumb_path,artwork_preview_path FROM songs`, 4); err != nil {
		return nil, err
	}
	if err := scan(`SELECT vocals_path,accomp_path,drums_path,bass_path,other_path FROM stems`, 5); err != nil {
		return nil, err
	}
	return out, nil
}
func vacuumSnapshot(liveDB string) (string, error) {
	tmp, err := os.CreateTemp("", "openkara-snapshot-*.db")
	if err != nil {
		return "", err
	}
	path := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(path)
	db, err := sql.Open("sqlite", liveDB)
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
func uploadFile(ctx context.Context, store Store, root, rel string, overwrite bool) error {
	p := filepath.Join(root, filepath.FromSlash(rel))
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	ifRev := ""
	if overwrite {
		if rev, _, statErr := store.Stat(ctx, rel); statErr == nil {
			ifRev = rev
		} else if statErr != ErrNotFound {
			return statErr
		}
	}
	_, err = store.Put(ctx, rel, f, st.Size(), ifRev)
	if err == ErrConflict && overwrite {
		return nil
	}
	if err == ErrConflict && !overwrite {
		// Immutable media is content-addressed; an existing object is already the needed object.
		return nil
	}
	return err
}
func (s *Service) publishRuntime(ctx context.Context, rt *libraryRuntime, overwrite bool) error {
	id := rt.library.ID
	s.setStatus(id, "publishing", nil)
	dbRoot := s.liveRoot(id)
	mediaRoot := dbRoot
	if rt.library.Kind == model.LibraryKindSyncedFolder && rt.library.RootPath != "" {
		mediaRoot = rt.library.RootPath
	}
	liveDB := liveDBPath(dbRoot)
	if _, err := os.Stat(liveDB); err != nil {
		s.setStatus(id, "offline", err)
		return err
	}
	media, err := referencedMedia(liveDB)
	if err != nil {
		s.setStatus(id, "offline", err)
		return err
	}
	for _, rel := range media {
		if err := uploadFile(ctx, rt.store, mediaRoot, rel, false); err != nil {
			s.setStatus(id, "offline", err)
			return err
		}
	}
	snapshot, err := vacuumSnapshot(liveDB)
	if err != nil {
		s.setStatus(id, "offline", err)
		return err
	}
	defer os.Remove(snapshot)
	f, err := os.Open(snapshot)
	if err != nil {
		return err
	}
	st, _ := f.Stat()
	ifRev := rt.state.PublishedRev
	if overwrite {
		rev, _, statErr := rt.store.Stat(ctx, snapshotObject)
		if statErr != nil && statErr != ErrNotFound {
			_ = f.Close()
			return statErr
		}
		ifRev = rev
	}
	newRev, putErr := rt.store.Put(ctx, snapshotObject, f, st.Size(), ifRev)
	_ = f.Close()
	if putErr == ErrConflict {
		rt.state.ChoiceNeeded = true
		_ = saveState(s.statePath(id), rt.state)
		s.setStatus(id, "choice_needed", putErr)
		return putErr
	}
	if putErr != nil {
		s.setStatus(id, "offline", putErr)
		return putErr
	}
	rt.state.PublishedRev = newRev
	rt.state.Dirty = false
	rt.state.ChoiceNeeded = false
	rt.state.LastError = ""
	_ = saveState(s.statePath(id), rt.state)
	s.setStatus(id, "up_to_date", nil)
	return nil
}
func (s *Service) adoptRemote(ctx context.Context, rt *libraryRuntime, expectedRev string) error {
	id := rt.library.ID
	reader, err := rt.store.ReadRange(ctx, snapshotObject, 0, -1)
	if err != nil {
		return err
	}
	defer reader.Close()
	root := s.liveRoot(id)
	if rt.library.Kind != model.LibraryKindRemote && rt.library.Kind != model.LibraryKindSyncedFolder && rt.library.RootPath != "" {
		root = rt.library.RootPath
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	dbPath := liveDBPath(root)
	tmp := dbPath + ".incoming"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, reader)
	syncErr := out.Sync()
	closeErr := out.Close()
	if err := firstError(copyErr, syncErr, closeErr); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if s.closeDB != nil {
		s.closeDB()
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if s.openDB != nil {
		_ = s.openDB()
	}
	rt.state.PublishedRev = expectedRev
	rt.state.Dirty = false
	rt.state.ChoiceNeeded = false
	_ = saveState(s.statePath(id), rt.state)
	s.setStatus(id, "up_to_date", nil)
	return nil
}
func (s *Service) ResolveConflict(ctx context.Context, operationID string, resolution model.RemoteConflictResolution, songIDs []string) error {
	id := operationID
	if active := s.cfg.Config().ActiveLibraryID; active != nil {
		id = *active
	}
	lib := s.findLibrary(id)
	if lib == nil {
		return errors.New("synced library not found")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return err
	}
	if resolution == model.RemoteConflictKeepLocal {
		return s.publishRuntime(ctx, rt, true)
	}
	rev, _, err := rt.store.Stat(ctx, snapshotObject)
	if err != nil {
		return err
	}
	return s.adoptRemote(ctx, rt, rev)
}
func (s *Service) Diagnostics(ctx context.Context) (model.RemoteDiagnostics, error) {
	d := model.RemoteDiagnostics{HasActiveRemote: len(s.remoteLibraries()) > 0, RecentOperations: []model.RemoteOperation{}}
	if active := s.cfg.Config().ActiveLibraryID; active != nil {
		s.mu.Lock()
		state := s.status[*active]
		rt := s.libs[*active]
		s.mu.Unlock()
		d.LocalState = state
		if rt != nil && rt.state.ChoiceNeeded {
			d.Conflict = &model.RemoteConflict{OperationID: *active, WholeRepository: true}
		}
		if rt != nil && rt.state.LastError != "" {
			msg := rt.state.LastError
			d.LastErrorCode = &msg
		}
	}
	return d, nil
}
func (s *Service) emitDiagnostics() {
	if s.hooks.Diagnostics != nil {
		d, _ := s.Diagnostics(context.Background())
		s.hooks.Diagnostics(d)
	}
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
func (s *Service) PinSong(ctx context.Context, songHash string) error {
	rel, err := s.portableMediaPath(songHash)
	if err != nil {
		return err
	}
	return s.cache.Pin(ctx, activeID(s.cfg), rel)
}
func (s *Service) UnpinSong(ctx context.Context, songHash string) error {
	rel, err := s.portableMediaPath(songHash)
	if err != nil {
		return err
	}
	return s.cache.Unpin(ctx, activeID(s.cfg), rel)
}
func activeID(cfg *config.Manager) string {
	if cfg != nil && cfg.Config().ActiveLibraryID != nil {
		return *cfg.Config().ActiveLibraryID
	}
	return ""
}
func (s *Service) portableMediaPath(songHash string) (string, error) {
	cfgValue := s.cfg.Config()
	active := cfgValue.ActiveLibrary()
	if active == nil {
		return "", os.ErrNotExist
	}
	dbPath := liveDBPath(s.liveRoot(active.ID))
	if active.CachedDBPath != nil && *active.CachedDBPath != "" {
		dbPath = *active.CachedDBPath
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var rel string
	if err := db.QueryRow(`SELECT file_path FROM songs WHERE hash = ?`, songHash).Scan(&rel); err != nil {
		return "", err
	}
	rel = strings.ReplaceAll(rel, "\\", "/")
	if err := ValidateObjectPath(rel); err != nil || (!strings.HasPrefix(rel, "media/") && !strings.HasPrefix(rel, "media-g/")) {
		return "", ErrIntegrity
	}
	return rel, nil
}
func (s *Service) OpenRangeReader(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error) {
	cfgValue := s.cfg.Config()
	active := cfgValue.ActiveLibrary()
	if active == nil || active.Kind != model.LibraryKindRemote {
		return nil, 0, os.ErrNotExist
	}
	rt, err := s.runtimeFor(ctx, *active)
	if err != nil {
		return nil, 0, err
	}
	rel, err := s.portableMediaPath(songID)
	if err != nil {
		return nil, 0, err
	}
	reader, err := s.cache.OpenRangeReader(ctx, rt.store, active.ID, rel, 0)
	if err != nil {
		return nil, 0, err
	}
	if rr, ok := reader.(*RangeReader); ok {
		return reader, int64(rr.Size()), nil
	}
	return reader, 0, nil
}
func (s *Service) BeginAuth(ctx context.Context, provider model.RemoteProvider, cfg model.RemoteConnectionConfig) (model.RemoteAuthStart, error) {
	var session *authSession
	var err error
	switch provider {
	case model.RemoteProviderGoogleDrive:
		clientID := firstNonempty(cfg.OAuthClientID, os.Getenv("OPENKARA_GOOGLE_DRIVE_CLIENT_ID"))
		session, err = startLoopbackOAuthSession(ctx, provider, clientID, oauthSecretFromEnv("OPENKARA_GOOGLE_DRIVE_CLIENT_SECRET"), endpointEnv("OPENKARA_GOOGLE_AUTH_URL", googleDriveAuthURL), endpointEnv("OPENKARA_GOOGLE_TOKEN_URL", googleDriveTokenURL), s.client, nil, false, func(ctx context.Context, token string) (string, error) { return driveAccountID(ctx, s.client, token) })
	case model.RemoteProviderDropbox:
		appKey := firstNonempty(cfg.AppKey, os.Getenv("OPENKARA_DROPBOX_APP_KEY"))
		session, err = startLoopbackOAuthSession(ctx, provider, appKey, oauthSecretFromEnv("OPENKARA_DROPBOX_APP_SECRET"), endpointEnv("OPENKARA_DROPBOX_AUTH_URL", dropboxAuthURL), endpointEnv("OPENKARA_DROPBOX_TOKEN_URL", dropboxTokenURL), s.client, nil, false, func(ctx context.Context, token string) (string, error) { return dropboxAccountID(ctx, s.client, token) })
	case model.RemoteProviderWebDAV:
		probe, err := NewWebDAVProvider(cfg.ServerURL, cfg.CredentialKey, cfg.WebDAVPassword, s.client)
		if err != nil {
			return model.RemoteAuthStart{}, err
		}
		if err := probe.TestConnection(ctx); err != nil {
			return model.RemoteAuthStart{}, err
		}
		id, _ := randomToken(8)
		session = &authSession{sessionID: "webdav-" + id, provider: provider, state: model.RemoteAuthReady, expiresAtMS: time.Now().Add(15 * time.Minute).UnixMilli(), accountID: cfg.CredentialKey, config: cfg}
	default:
		return model.RemoteAuthStart{}, fmt.Errorf("unsupported provider %q", provider)
	}
	if err != nil {
		return model.RemoteAuthStart{}, err
	}
	s.mu.Lock()
	s.sessions[session.sessionID] = session
	s.mu.Unlock()
	out := model.RemoteAuthStart{SessionID: session.sessionID, Provider: provider, ExpiresAtMS: &session.expiresAtMS}
	if session.authorizationURL != "" {
		out.AuthorizationURL = &session.authorizationURL
	}
	return out, nil
}
func (s *Service) PollAuth(ctx context.Context, sessionID string) (model.RemoteAuthStatus, error) {
	s.mu.Lock()
	session := s.sessions[sessionID]
	s.mu.Unlock()
	if session == nil {
		return model.RemoteAuthStatus{}, errors.New("remote authorization session not found")
	}
	return session.snapshot(), nil
}
func (s *Service) CancelAuth(ctx context.Context, sessionID string) error {
	s.mu.Lock()
	session := s.sessions[sessionID]
	delete(s.sessions, sessionID)
	s.mu.Unlock()
	if session != nil {
		session.close()
	}
	return nil
}
func (s *Service) sessionFor(id string) (*authSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session := s.sessions[id]
	if session == nil {
		return nil, errors.New("remote authorization session not found")
	}
	return session, nil
}
func (s *Service) ListRemoteRoots(ctx context.Context, provider model.RemoteProvider, cfg model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error) {
	var store Store
	var account string
	var err error
	// Reuse the latest completed session for OAuth providers.
	for _, session := range s.sessions {
		if session.provider == provider && session.state == model.RemoteAuthReady {
			account = session.accountID
			if provider == model.RemoteProviderGoogleDrive {
				store = NewGoogleDriveProvider("root", staticTokenProvider(session.accessToken), s.client)
			} else if provider == model.RemoteProviderDropbox {
				store = NewDropboxProvider("/", staticTokenProvider(session.accessToken), s.client)
			}
			break
		}
	}
	if provider == model.RemoteProviderWebDAV {
		store, err = NewWebDAVProvider(cfg.ServerURL, cfg.CredentialKey, cfg.WebDAVPassword, s.client)
		account = cfg.CredentialKey
	}
	if err != nil || store == nil {
		return nil, firstError(err, errors.New("sign in first"))
	}
	dirs, err := store.ListDirs(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]model.RemoteLibraryCandidate, 0, len(dirs)+1)
	for _, dir := range dirs {
		out = append(out, model.RemoteLibraryCandidate{Provider: provider, RemoteRootLocator: dir.Path, RemotePathDisplay: dir.Path, DisplayName: dir.Name, AccountID: &account})
	}
	return out, nil
}
func (s *Service) AddRemoteLibrary(ctx context.Context, candidate model.RemoteLibraryCandidate, connection model.RemoteConnectionConfig) (model.LibraryRegistrySnapshot, error) {
	account := ""
	if candidate.AccountID != nil {
		account = *candidate.AccountID
	}
	name := firstNonempty(candidate.DisplayName, candidate.RemotePathDisplay, candidate.RemoteRootLocator, "Remote Library")
	if candidate.RemoteRootLocator == "" {
		candidate.RemoteRootLocator = slugify(name)
	}
	id := config.LibraryIDForPath(string(candidate.Provider) + "/" + account + "/" + candidate.RemoteRootLocator)
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: id, DisplayName: name, Provider: &candidate.Provider, AccountID: account, RemoteRootLocator: candidate.RemoteRootLocator, RemotePathDisplay: firstNonempty(candidate.RemotePathDisplay, candidate.RemoteRootLocator), ConnectionConfig: &connection}
	root := s.liveRoot(id)
	if err := os.MkdirAll(filepath.Join(root, "media"), 0o755); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	dbPath := liveDBPath(root)
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		db, err := cache.Open(dbPath)
		if err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
		_ = db.Close()
	}
	lib.CachedDBPath = &dbPath
	if err := s.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID == id {
				c.Libraries[i] = lib
				c.ActiveLibraryID = &c.Libraries[i].ID
				return
			}
		}
		c.Libraries = append(c.Libraries, lib)
		c.ActiveLibraryID = &c.Libraries[len(c.Libraries)-1].ID
	}); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	// Persist the just-completed sign-in under the registered library id.
	for _, session := range s.sessions {
		if session.provider == candidate.Provider && session.state == model.RemoteAuthReady {
			if candidate.Provider == model.RemoteProviderWebDAV {
				_ = saveWebDAVSecret(s.creds, id, connection.CredentialKey, connection.WebDAVPassword)
			} else {
				_ = saveOAuthSecret(s.creds, id, oauthSecret{AccessToken: session.accessToken, RefreshToken: session.refreshToken, AccessTokenExpiresAtMS: session.expiresTokenMS})
			}
		}
	}
	if rt, err := s.runtimeFor(ctx, lib); err == nil {
		if rev, _, statErr := rt.store.Stat(ctx, snapshotObject); statErr == nil {
			_ = s.adoptRemote(ctx, rt, rev)
		} else {
			rt.state.Dirty = true
			_ = s.publishRuntime(ctx, rt, false)
		}
	}
	return model.LibraryRegistrySnapshot{ActiveLibraryID: &id, Libraries: s.cfg.Config().Libraries}, nil
}
func (s *Service) OpenAuthorizationURL(ctx context.Context, raw string) error {
	if raw == "" {
		return errors.New("authorization URL is empty")
	}
	var cmd *exec.Cmd
	if os.Getenv("OS") == "Windows_NT" {
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", raw)
	} else if filepath.Separator == '/' {
		if _, err := exec.LookPath("open"); err == nil {
			cmd = exec.Command("open", raw)
		} else {
			cmd = exec.Command("xdg-open", raw)
		}
	}
	if cmd == nil {
		return errors.New("unsupported platform")
	}
	return cmd.Start()
}

func (s *Service) RegisterSyncedFolder(ctx context.Context, rootPath, display string) (model.LibraryRegistrySnapshot, error) {
	rootPath = filepath.Clean(rootPath)
	id := config.LibraryIDForPath("synced:" + rootPath)
	if _, err := os.Stat(rootPath); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if _, err := librarypkg.OpenRoot(rootPath); err != nil {
		if _, createErr := librarypkg.CreateRoot(rootPath); createErr != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	dbPath := filepath.Join(s.liveRoot(id), cache.LibraryDatabaseFilename)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	lib := model.RegisteredLibrary{Kind: model.LibraryKindSyncedFolder, ID: id, DisplayName: firstNonempty(display, filepath.Base(rootPath)), RootPath: rootPath, CachedDBPath: &dbPath}
	if err := s.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID == id {
				c.Libraries[i] = lib
				c.ActiveLibraryID = &c.Libraries[i].ID
				return
			}
		}
		c.Libraries = append(c.Libraries, lib)
		c.ActiveLibraryID = &c.Libraries[len(c.Libraries)-1].ID
	}); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	rt, err := s.runtimeFor(ctx, lib)
	if err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if rev, _, err := rt.store.Stat(ctx, snapshotObject); err == nil {
		if err := s.adoptRemote(ctx, rt, rev); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	} else if err == ErrNotFound {
		db, err := cache.Open(dbPath)
		if err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
		_ = db.Close()
		rt.state.Dirty = true
		_ = s.publishRuntime(ctx, rt, false)
	}
	return model.LibraryRegistrySnapshot{ActiveLibraryID: &id, Libraries: s.cfg.Config().Libraries}, nil
}

func ICloudDriveRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	root := filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs")
	if st, err := os.Stat(root); err == nil && st.IsDir() {
		return root
	}
	return ""
}
func ICloudDriveLibraryRoot() string {
	root := ICloudDriveRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "OpenKara", "Library")
}
func ICloudDriveSourcesRoot() string {
	root := ICloudDriveRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "OpenKara", "Sources")
}
func ICloudDriveLibraryExists() bool {
	root := ICloudDriveLibraryRoot()
	if root == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(root, snapshotObject)); err == nil {
		return true
	}
	_, err := librarypkg.OpenRoot(root)
	return err == nil
}

func (s *Service) EnableICloudDrive(ctx context.Context, moveActive bool) (model.LibraryRegistrySnapshot, error) {
	libraryRoot := ICloudDriveLibraryRoot()
	if libraryRoot == "" {
		return model.LibraryRegistrySnapshot{}, errors.New("iCloud Drive is not available")
	}
	exists := ICloudDriveLibraryExists()
	if !exists && moveActive {
		if err := s.copyActiveLibraryToICloud(libraryRoot); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	} else if !exists {
		if _, err := librarypkg.CreateRoot(libraryRoot); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	return s.RegisterSyncedFolder(ctx, libraryRoot, "iCloud Drive")
}

func (s *Service) copyActiveLibraryToICloud(dst string) error {
	cfgValue := s.cfg.Config()
	active := cfgValue.ActiveLibrary()
	if active == nil || active.Kind != model.LibraryKindLocal || active.RootPath == "" {
		return errors.New("no active local library to move")
	}
	src := active.RootPath
	if _, err := librarypkg.OpenRoot(src); err != nil {
		return err
	}
	if _, err := librarypkg.CreateRoot(dst); err != nil {
		return err
	}
	for _, dir := range []string{"media", "media-g", "stems", "artwork"} {
		if err := copyDirectoryTree(filepath.Join(src, dir), filepath.Join(dst, dir)); err != nil {
			return err
		}
	}
	snapshot, err := vacuumSnapshot(filepath.Join(src, cache.LibraryDatabaseFilename))
	if err != nil {
		return err
	}
	defer os.Remove(snapshot)
	data, err := os.ReadFile(snapshot)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, snapshotObject), data, 0o600)
}

func copyDirectoryTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err == nil {
			_, err = io.Copy(out, in)
		}
		if out == nil {
			_ = in.Close()
			return err
		}
		return errors.Join(err, in.Close(), out.Close())
	})
}
