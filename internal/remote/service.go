package remote

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	librarydb "github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

var _ contracts.RemoteService = (*Service)(nil)

type ProviderFactoryFunc func(context.Context, model.RegisteredLibrary) (StorageProvider, error)
type ServiceOption func(*Service)

type Service struct {
	appDataDir      string
	config          *config.Manager
	bus             *events.Bus
	creds           credentials.Store
	httpClient      *http.Client
	urlOpener       func(string) error
	providerFactory ProviderFactoryFunc
	cache           *MediaCache
	authMu          sync.Mutex
	authSessions    map[string]*authSession
	syncMu          sync.Mutex
	triggerMu       sync.Mutex
	syncTimer       *time.Timer
	syncRequests    chan struct{}
	syncStop        chan struct{}
	syncStopOnce    sync.Once
	syncWorkerDone  chan struct{}
	libraryUnsub    func()
	closed          bool
}

func WithHTTPClient(client *http.Client) ServiceOption {
	return func(s *Service) {
		if client != nil {
			s.httpClient = client
		}
	}
}
func WithURLOpener(opener func(string) error) ServiceOption {
	return func(s *Service) {
		if opener != nil {
			s.urlOpener = opener
		}
	}
}
func WithProviderFactory(factory ProviderFactoryFunc) ServiceOption {
	return func(s *Service) { s.providerFactory = factory }
}

func NewService(appDataDir string, configManager *config.Manager, bus *events.Bus, store credentials.Store, options ...ServiceOption) (*Service, error) {
	var err error
	if appDataDir == "" {
		if appDataDir, err = config.AppDataDir(); err != nil {
			return nil, err
		}
	}
	if configManager == nil {
		if configManager, err = config.Open(appDataDir); err != nil {
			return nil, err
		}
	}
	if bus == nil {
		bus = events.NewBus()
	}
	if err = os.MkdirAll(appDataDir, 0o755); err != nil {
		return nil, err
	}
	s := &Service{appDataDir: appDataDir, config: configManager, bus: bus, creds: store, httpClient: http.DefaultClient, urlOpener: defaultURLOpener, authSessions: map[string]*authSession{}, syncRequests: make(chan struct{}, 1), syncStop: make(chan struct{}), syncWorkerDone: make(chan struct{})}
	for _, option := range options {
		option(s)
	}
	appConfig := configManager.Config()
	s.cache = NewMediaCache(filepath.Join(appDataDir, config.RemoteCacheDirName), appConfig.EffectiveRemoteCacheBytesLimit())
	if err = s.cache.Reconcile(context.Background()); err != nil {
		return nil, err
	}
	go s.backgroundSyncWorker()
	s.libraryUnsub = events.Subscribe(bus, events.LibraryUpdated, func(events.LibraryUpdatedEvent) { s.TriggerSync() })
	return s, nil
}

func (s *Service) TriggerSync() {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	if s.closed {
		return
	}
	if s.syncTimer != nil {
		s.syncTimer.Stop()
	}
	s.syncTimer = time.AfterFunc(150*time.Millisecond, func() {
		select {
		case s.syncRequests <- struct{}{}:
		default:
		case <-s.syncStop:
		}
	})
}
func (s *Service) backgroundSyncWorker() {
	defer close(s.syncWorkerDone)
	for {
		select {
		case <-s.syncStop:
			return
		case <-s.syncRequests:
			_ = s.Sync(context.Background())
		}
	}
}
func (s *Service) Close() error {
	s.triggerMu.Lock()
	s.closed = true
	s.triggerMu.Unlock()
	if s.libraryUnsub != nil {
		s.libraryUnsub()
	}
	s.syncStopOnce.Do(func() { close(s.syncStop) })
	<-s.syncWorkerDone
	s.authMu.Lock()
	for _, session := range s.authSessions {
		session.close()
	}
	s.authSessions = map[string]*authSession{}
	s.authMu.Unlock()
	return nil
}
func defaultURLOpener(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return fmt.Errorf("invalid external authorization URL")
	}
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("open", rawURL)
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		command = exec.Command("xdg-open", rawURL)
	}
	return command.Start()
}
func firstNonempty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
func stringPointerOrNil(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
func intPointerOrNil(value int64) *int64 {
	if value == 0 {
		return nil
	}
	return &value
}
func expiryPointer(duration time.Duration) *int64 {
	value := time.Now().Add(duration).UnixMilli()
	return &value
}

func oauthSecretFromEnv(env string) *string {
	if value := strings.TrimSpace(os.Getenv(env)); value != "" {
		return &value
	}
	return nil
}
func (s *Service) BeginAuth(ctx context.Context, provider model.RemoteProvider, connectionConfig model.RemoteConnectionConfig) (model.RemoteAuthStart, error) {
	var session *authSession
	var err error
	switch provider {
	case model.RemoteProviderGoogleDrive:
		clientID := firstNonempty(connectionConfig.OAuthClientID, os.Getenv("OPENKARA_GOOGLE_DRIVE_CLIENT_ID"))
		session, err = startLoopbackOAuthSession(ctx, provider, clientID, oauthSecretFromEnv("OPENKARA_GOOGLE_DRIVE_CLIENT_SECRET"), endpointEnv("OPENKARA_GOOGLE_AUTH_URL", googleDriveAuthURL), endpointEnv("OPENKARA_GOOGLE_TOKEN_URL", googleDriveTokenURL), s.httpClient, nil, false, func(ctx context.Context, token string) (string, error) {
			return googleDriveAccountID(ctx, s.httpClient, token)
		})
	case model.RemoteProviderDropbox:
		appKey := firstNonempty(connectionConfig.AppKey, os.Getenv("OPENKARA_DROPBOX_APP_KEY"))
		session, err = startLoopbackOAuthSession(ctx, provider, appKey, oauthSecretFromEnv("OPENKARA_DROPBOX_APP_SECRET"), endpointEnv("OPENKARA_DROPBOX_AUTH_URL", dropboxAuthURL), endpointEnv("OPENKARA_DROPBOX_TOKEN_URL", dropboxTokenURL), s.httpClient, nil, false, func(ctx context.Context, token string) (string, error) {
			return dropboxAccountID(ctx, s.httpClient, token)
		})
	case model.RemoteProviderWebDAV:
		if strings.TrimSpace(connectionConfig.ServerURL) == "" {
			return model.RemoteAuthStart{}, errors.New("WebDAV server_url is required")
		}
		probe, err := NewWebDAVProvider(connectionConfig.ServerURL, connectionConfig.OAuthClientID, webdavConfigPassword(connectionConfig), s.httpClient)
		if err == nil {
			err = probe.TestConnection(ctx)
		}
		if err != nil {
			return model.RemoteAuthStart{}, err
		}
		token, err := randomToken(16)
		if err != nil {
			return model.RemoteAuthStart{}, err
		}
		host := "webdav"
		if parsed, parseErr := url.Parse(connectionConfig.ServerURL); parseErr == nil && parsed.Host != "" {
			host = parsed.Host
		}
		session = &authSession{sessionID: "webdav-" + token, provider: provider, state: model.RemoteAuthReady, expiresAtMS: time.Now().Add(15 * time.Minute).UnixMilli(), accountID: connectionConfig.OAuthClientID + "@" + host}
	default:
		return model.RemoteAuthStart{}, fmt.Errorf("unsupported remote provider %q", provider)
	}
	if err != nil {
		return model.RemoteAuthStart{}, err
	}
	session.config = connectionConfig
	s.authMu.Lock()
	s.authSessions[session.sessionID] = session
	s.authMu.Unlock()
	return model.RemoteAuthStart{SessionID: session.sessionID, Provider: provider, AuthorizationURL: stringPointerOrNil(session.authorizationURL), ExpiresAtMS: expiryPointer(15 * time.Minute)}, nil
}
func (s *Service) authSession(sessionID string) (*authSession, bool) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	session, ok := s.authSessions[sessionID]
	return session, ok
}
func (s *Service) PollAuth(ctx context.Context, sessionID string) (model.RemoteAuthStatus, error) {
	if err := ctx.Err(); err != nil {
		return model.RemoteAuthStatus{}, err
	}
	session, ok := s.authSession(sessionID)
	if !ok {
		return model.RemoteAuthStatus{}, fmt.Errorf("remote auth session %q was not found", sessionID)
	}
	session.mu.Lock()
	if session.state == model.RemoteAuthPending && time.Now().UnixMilli() > session.expiresAtMS {
		session.state, session.err = model.RemoteAuthFailed, errors.New("remote authorization session expired")
	}
	session.mu.Unlock()
	return session.snapshot(), nil
}
func (s *Service) CancelAuth(ctx context.Context, sessionID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.authMu.Lock()
	session, ok := s.authSessions[sessionID]
	delete(s.authSessions, sessionID)
	s.authMu.Unlock()
	if ok {
		session.close()
	}
	return nil
}
func (s *Service) OpenAuthorizationURL(ctx context.Context, rawURL string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.urlOpener(rawURL)
}
func (s *Service) readySessions(provider model.RemoteProvider) []*authSession {
	s.authMu.Lock()
	out := []*authSession{}
	for _, session := range s.authSessions {
		session.mu.Lock()
		if session.provider == provider && session.state == model.RemoteAuthReady {
			out = append(out, session)
		}
		session.mu.Unlock()
	}
	s.authMu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].sessionID < out[j].sessionID })
	return out
}
func computeRemotePathDisplay(provider model.RemoteProvider, locator, displayName string) string {
	switch provider {
	case model.RemoteProviderGoogleDrive:
		return "Google Drive / " + displayName
	case model.RemoteProviderDropbox:
		return "Dropbox " + locator
	case model.RemoteProviderWebDAV:
		return locator
	default:
		return displayName
	}
}
func (s *Service) ListRemoteRoots(ctx context.Context, provider model.RemoteProvider, connectionConfig model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := []model.RemoteLibraryCandidate{}
	for _, session := range s.readySessions(provider) {
		session.mu.Lock()
		locator, displayName, accountID := session.remoteRootLocator, firstNonempty(session.displayName, "Remote Repository"), session.accountID
		session.mu.Unlock()
		if locator == "" {
			switch provider {
			case model.RemoteProviderDropbox:
				locator = NormalizeDropboxRootPath("", displayName)
			case model.RemoteProviderWebDAV:
				locator, _ = JoinWebDAVRootURL(connectionConfig.ServerURL, slugify(displayName))
			}
		}
		out = append(out, model.RemoteLibraryCandidate{Provider: provider, RemoteRootLocator: locator, RemotePathDisplay: computeRemotePathDisplay(provider, locator, displayName), DisplayName: displayName, AccountID: &accountID})
	}
	return out, nil
}
func selectAuthSession(sessions []*authSession, candidate model.RemoteLibraryCandidate) *authSession {
	for i := len(sessions) - 1; i >= 0; i-- {
		session := sessions[i]
		session.mu.Lock()
		matches := (candidate.AccountID == nil || *candidate.AccountID == "" || session.accountID == "" || session.accountID == *candidate.AccountID) && (candidate.RemoteRootLocator == "" || session.remoteRootLocator == "" || session.remoteRootLocator == candidate.RemoteRootLocator)
		session.mu.Unlock()
		if matches {
			return session
		}
	}
	return nil
}
func remoteLibraryID(provider model.RemoteProvider, accountID, locator string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("remote:%s:%s:%s", provider, accountID, locator)))
	return "library-" + hex.EncodeToString(sum[:])
}
func createLibraryMarker(root string) error {
	data, err := json.MarshalIndent(map[string]any{"version": 1, "created_at": time.Now().Unix(), "identifier": "com.openkara.library"}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(root, ".openkara-library"), append(data, '\n'), 0o600)
}
func initializeRemoteLibraryRoot(root string) error {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, ".openkara-library")); errors.Is(err, os.ErrNotExist) {
		if err := createLibraryMarker(root); err != nil {
			return err
		}
	}
	for _, dir := range []string{"media", "media-g", "stems", "artwork", ".openkara/base", ".openkara/candidates", ".openkara/rebase", ".openkara/pull"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755); err != nil {
			return err
		}
	}
	db, err := librarydb.Open(filepath.Join(root, "openkara.db"))
	if err != nil {
		return err
	}
	return db.Close()
}
func webdavConfigPassword(config model.RemoteConnectionConfig) string {
	return firstNonempty(config.WebDAVPassword, config.AppKey)
}
func (s *Service) AddRemoteLibrary(ctx context.Context, candidate model.RemoteLibraryCandidate, connectionConfig model.RemoteConnectionConfig) (model.LibraryRegistrySnapshot, error) {
	session := selectAuthSession(s.readySessions(candidate.Provider), candidate)
	if session == nil && candidate.Provider != model.RemoteProviderWebDAV {
		return model.LibraryRegistrySnapshot{}, fmt.Errorf("%w: no ready authorization session for %s", ErrAuthRequired, candidate.Provider)
	}
	locator, displayName, accountID := candidate.RemoteRootLocator, firstNonempty(candidate.DisplayName, "Remote Repository"), ""
	if candidate.AccountID != nil {
		accountID = *candidate.AccountID
	}
	if session != nil {
		session.mu.Lock()
		accountID = firstNonempty(accountID, session.accountID)
		if candidate.Provider == model.RemoteProviderGoogleDrive && locator == "" {
			var err error
			if locator, err = googleDriveCreateRoot(ctx, s.httpClient, session.accessToken, displayName); err != nil {
				session.mu.Unlock()
				return model.LibraryRegistrySnapshot{}, err
			}
		}
		if candidate.Provider == model.RemoteProviderDropbox {
			locator = firstNonempty(locator, NormalizeDropboxRootPath("", displayName))
			if err := NewDropboxProvider(locator, staticTokenProvider(session.accessToken), s.httpClient).EnsureDir(ctx, ""); err != nil {
				session.mu.Unlock()
				return model.LibraryRegistrySnapshot{}, err
			}
		}
		session.mu.Unlock()
	}
	if candidate.Provider == model.RemoteProviderWebDAV && locator == "" {
		var err error
		if locator, err = JoinWebDAVRootURL(connectionConfig.ServerURL, slugify(displayName)); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	if candidate.Provider != model.RemoteProviderGoogleDrive && candidate.Provider != model.RemoteProviderDropbox && candidate.Provider != model.RemoteProviderWebDAV {
		return model.LibraryRegistrySnapshot{}, fmt.Errorf("unsupported remote provider %q", candidate.Provider)
	}
	accountID = firstNonempty(accountID, string(candidate.Provider))
	libraryID := remoteLibraryID(candidate.Provider, accountID, locator)
	workingRoot := filepath.Join(s.appDataDir, "remote-libraries", libraryID)
	if err := initializeRemoteLibraryRoot(workingRoot); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	connectionCopy := connectionConfig
	if connectionCopy.Type == "" {
		connectionCopy.Type = candidate.Provider
	}
	if session != nil {
		session.mu.Lock()
		if candidate.Provider == model.RemoteProviderWebDAV {
			if err := saveWebDAVSecret(s.creds, libraryID, session.config.OAuthClientID, webdavConfigPassword(session.config)); err != nil {
				session.mu.Unlock()
				return model.LibraryRegistrySnapshot{}, err
			}
			connectionCopy.ServerURL, connectionCopy.OAuthClientID = session.config.ServerURL, session.config.OAuthClientID
		} else {
			secret := oauthSecret{AccessToken: session.accessToken, RefreshToken: session.refreshToken, AccessTokenExpiresAtMS: session.expiresTokenMS}
			if candidate.Provider == model.RemoteProviderGoogleDrive {
				secret.ClientSecret = session.clientSecret
				connectionCopy.OAuthClientID = session.clientID
			} else {
				secret.AppSecret = session.clientSecret
				connectionCopy.AppKey = session.clientID
			}
			if secret.RefreshToken == "" {
				session.mu.Unlock()
				return model.LibraryRegistrySnapshot{}, errors.New("provider did not return a refresh token")
			}
			if err := saveOAuthSecret(s.creds, libraryID, secret); err != nil {
				session.mu.Unlock()
				return model.LibraryRegistrySnapshot{}, err
			}
		}
		session.remoteRootLocator, session.displayName = locator, displayName
		session.mu.Unlock()
	} else if candidate.Provider == model.RemoteProviderWebDAV {
		if err := saveWebDAVSecret(s.creds, libraryID, connectionConfig.OAuthClientID, webdavConfigPassword(connectionConfig)); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	if candidate.Provider == model.RemoteProviderWebDAV {
		connectionCopy.CredentialKey, connectionCopy.AppKey, connectionCopy.WebDAVPassword = libraryID, "", ""
	}
	cachedDB := filepath.Join(workingRoot, "openkara.db")
	providerKind := candidate.Provider
	library := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: libraryID, DisplayName: displayName, Provider: &providerKind, AccountID: accountID, RemoteRootLocator: locator, RemotePathDisplay: firstNonempty(candidate.RemotePathDisplay, computeRemotePathDisplay(candidate.Provider, locator, displayName)), ConnectionConfig: &connectionCopy, CachedDBPath: &cachedDB}
	if err := s.config.Update(func(cfg *config.AppConfig) {
		replaced := false
		for i := range cfg.Libraries {
			if cfg.Libraries[i].ID == libraryID {
				cfg.Libraries[i], replaced = library, true
			}
		}
		if !replaced {
			cfg.Libraries = append(cfg.Libraries, library)
		}
		cfg.ActiveLibraryID = &libraryID
	}); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if storage, err := s.providerFor(ctx, library); err == nil {
		_ = storage.EnsureDir(ctx, "")
		if marker, readErr := os.ReadFile(filepath.Join(workingRoot, ".openkara-library")); readErr == nil {
			_, _ = storage.PutImmutable(ctx, ".openkara-library", marker)
		}
		pull, pullErr := PullRemoteSnapshot(ctx, storage, workingRoot, cachedDB)
		if pullErr != nil {
			return model.LibraryRegistrySnapshot{}, pullErr
		}
		if pull.Changed {
			if err := s.recordPullSuccess(library, pull); err != nil {
				return model.LibraryRegistrySnapshot{}, err
			}
		}
	}
	return s.registrySnapshot(), nil
}
func (s *Service) registrySnapshot() model.LibraryRegistrySnapshot {
	cfg := s.config.Config()
	return model.LibraryRegistrySnapshot{ActiveLibraryID: cfg.ActiveLibraryID, Libraries: append([]model.RegisteredLibrary(nil), cfg.Libraries...)}
}

type storedConflict struct {
	OperationID        string                     `json:"operation_id"`
	RemoteGeneration   int64                      `json:"remote_generation"`
	Songs              []model.RemoteConflictSong `json:"songs"`
	WholeRepository    bool                       `json:"whole_repository"`
	RequestSongIDs     []string                   `json:"request_song_ids"`
	RequestWhole       bool                       `json:"request_whole"`
	ExpectedGeneration int64                      `json:"expected_generation"`
}
type repositorySyncState struct {
	RepositoryID        string                  `json:"repository_id"`
	WriterID            string                  `json:"writer_id"`
	CommittedGeneration int64                   `json:"committed_generation"`
	LocalBaseGeneration int64                   `json:"local_base_generation"`
	LocalBaseSHA256     string                  `json:"local_base_sha256"`
	LocalState          LocalState              `json:"local_state"`
	ActiveOperationID   string                  `json:"active_operation_id,omitempty"`
	LastSuccessAtMS     int64                   `json:"last_success_at_ms,omitempty"`
	LastErrorCode       string                  `json:"last_error_code,omitempty"`
	RecentOperations    []model.RemoteOperation `json:"recent_operations,omitempty"`
	Conflict            *storedConflict         `json:"conflict,omitempty"`
}

func syncStatePath(root string) string { return filepath.Join(root, ".openkara", "sync-state.json") }
func saveRepositoryState(root string, state repositorySyncState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(syncStatePath(root), append(data, '\n'), 0o600)
}
func loadRepositoryState(root string) (repositorySyncState, error) {
	var state repositorySyncState
	data, err := os.ReadFile(syncStatePath(root))
	if err == nil {
		if err := json.Unmarshal(data, &state); err != nil {
			return state, fmt.Errorf("parse remote sync state: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return state, err
	}
	if state.RepositoryID == "" || state.WriterID == "" {
		token, err := randomToken(16)
		if err != nil {
			return state, err
		}
		if state.RepositoryID == "" {
			state.RepositoryID = "repo-" + strings.ToLower(token)
		}
		if state.WriterID == "" {
			state.WriterID = "writer-" + strings.ToLower(token)
		}
	}
	if state.LocalState == "" {
		state.LocalState = LocalStateClean
	}
	return state, saveRepositoryState(root, state)
}
func operationErrorFields(err error) (*string, *string) {
	if err == nil {
		return nil, nil
	}
	code := "internal"
	switch {
	case errors.Is(err, ErrConflict):
		code = "remote_conflict"
	case errors.Is(err, ErrRemoteContention):
		code = "remote_contention"
	case errors.Is(err, ErrAuthRequired):
		code = "reauth_required"
	case errors.Is(err, ErrIntegrity):
		code = "remote_integrity_failed"
	case errors.Is(err, ErrNotFound):
		code = "remote_object_not_found"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		code = "cancelled"
	}
	return &code, stringPointerOrNil(err.Error())
}
func (s *Service) activeRemoteLibrary() (model.RegisteredLibrary, bool) {
	cfg := s.config.Config()
	active := cfg.ActiveLibrary()
	if active == nil || active.Kind != model.LibraryKindRemote || active.Provider == nil || active.CachedDBPath == nil {
		return model.RegisteredLibrary{}, false
	}
	return *active, true
}
func workingRootForLibrary(library model.RegisteredLibrary) (string, string, error) {
	if library.CachedDBPath == nil || *library.CachedDBPath == "" {
		return "", "", errors.New("remote repository is missing a cached working copy")
	}
	database := *library.CachedDBPath
	return filepath.Dir(database), database, nil
}
func (s *Service) operationLibrary(libraryID string) (model.RegisteredLibrary, error) {
	for _, library := range s.config.Config().Libraries {
		if library.ID == libraryID {
			return library, nil
		}
	}
	return model.RegisteredLibrary{}, fmt.Errorf("remote library %q is not registered", libraryID)
}
func (s *Service) providerFor(ctx context.Context, library model.RegisteredLibrary) (StorageProvider, error) {
	if s.providerFactory != nil {
		return s.providerFactory(ctx, library)
	}
	if library.Provider == nil {
		return nil, errors.New("library is not remote")
	}
	switch *library.Provider {
	case model.RemoteProviderWebDAV:
		credentialKey := library.ID
		if library.ConnectionConfig != nil && library.ConnectionConfig.CredentialKey != "" {
			credentialKey = library.ConnectionConfig.CredentialKey
		}
		secret, err := loadWebDAVSecret(s.creds, credentialKey)
		if err != nil && credentialKey != library.ID {
			secret, err = loadWebDAVSecret(s.creds, library.ID)
		}
		if err != nil {
			return nil, err
		}
		root := library.RemoteRootLocator
		if root == "" && library.ConnectionConfig != nil {
			root = library.ConnectionConfig.ServerURL
		}
		return NewWebDAVProvider(root, secret.Username, secret.Password, s.httpClient)
	case model.RemoteProviderGoogleDrive:
		secret, err := loadOAuthSecret(s.creds, library.ID)
		if err != nil {
			return nil, err
		}
		clientID := ""
		if library.ConnectionConfig != nil {
			clientID = library.ConnectionConfig.OAuthClientID
		}
		manager := newOAuthTokenManager(s.creds, library.ID, clientID, secret.ClientSecret, endpointEnv("OPENKARA_GOOGLE_TOKEN_URL", googleDriveTokenURL), s.httpClient, secret)
		return NewGoogleDriveProvider(library.RemoteRootLocator, manager, s.httpClient), nil
	case model.RemoteProviderDropbox:
		secret, err := loadOAuthSecret(s.creds, library.ID)
		if err != nil {
			return nil, err
		}
		appKey := ""
		if library.ConnectionConfig != nil {
			appKey = library.ConnectionConfig.AppKey
		}
		manager := newOAuthTokenManager(s.creds, library.ID, appKey, secret.AppSecret, endpointEnv("OPENKARA_DROPBOX_TOKEN_URL", dropboxTokenURL), s.httpClient, secret)
		return NewDropboxProvider(library.RemoteRootLocator, manager, s.httpClient), nil
	default:
		return nil, fmt.Errorf("unsupported remote provider %q", *library.Provider)
	}
}

type libraryOutboxRow struct {
	OperationID        string
	SongIDs            []string
	WholeRepository    bool
	ExpectedGeneration *int64
}

func readLibraryOutbox(databasePath string) ([]libraryOutboxRow, error) {
	db, err := openSQLite(databasePath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT operation_id,song_ids_json,whole_repository,expected_generation FROM remote_publish_outbox ORDER BY created_at_ms,rowid`)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []libraryOutboxRow{}
	for rows.Next() {
		var row libraryOutboxRow
		var songs string
		var whole int
		var expected sql.NullInt64
		if err := rows.Scan(&row.OperationID, &songs, &whole, &expected); err != nil {
			return nil, err
		}
		row.WholeRepository = whole != 0
		if expected.Valid {
			row.ExpectedGeneration = &expected.Int64
		}
		_ = json.Unmarshal([]byte(songs), &row.SongIDs)
		out = append(out, row)
	}
	return out, rows.Err()
}
func clearLibraryOutboxRows(databasePath string, operationIDs []string) error {
	if len(operationIDs) == 0 {
		return nil
	}
	db, err := openSQLite(databasePath)
	if err != nil {
		return err
	}
	defer db.Close()
	for _, operationID := range operationIDs {
		if _, err := db.Exec(`DELETE FROM remote_publish_outbox WHERE operation_id=?`, operationID); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) emitStatuses(songIDs []string, libraryID string, state model.UploadState, percent uint8, detail *string, err error) {
	if s.bus == nil {
		return
	}
	if len(songIDs) == 0 {
		songIDs = []string{""}
	}
	for _, songID := range songIDs {
		events.Publish(s.bus, events.RemoteUploadProgress, model.RemoteSyncStatus{SongID: songID, State: state, Percent: percent, RemoteLibraryID: &libraryID, Detail: detail, Error: commandErrorFromErr(err)})
		if state == model.UploadCompleted {
			events.Publish(s.bus, events.RemoteUploadComplete, model.RemoteSyncStatus{SongID: songID, State: state, Percent: percent, RemoteLibraryID: &libraryID, Detail: detail})
		}
	}
}
func conflictStateFromCore(operationID string, conflict *PrePublishConflict, requestSongIDs []string, requestWhole bool, expected int64) *storedConflict {
	songs := make([]model.RemoteConflictSong, 0, len(conflict.Songs))
	for _, song := range conflict.Songs {
		songs = append(songs, model.RemoteConflictSong{SongID: song.SongID, Title: song.Title, Artist: song.Artist})
	}
	return &storedConflict{OperationID: operationID, RemoteGeneration: conflict.RemoteGeneration, Songs: songs, WholeRepository: conflict.WholeRepository, RequestSongIDs: append([]string(nil), requestSongIDs...), RequestWhole: requestWhole, ExpectedGeneration: expected}
}
func sortedStrings(input []string) []string {
	out := append([]string(nil), input...)
	sort.Strings(out)
	return out
}
func (s *Service) emitDiagnostics() {
	if s.bus != nil {
		if diagnostics, err := s.Diagnostics(context.Background()); err == nil {
			events.Publish(s.bus, events.RemoteSyncStatusChanged, diagnostics)
		}
	}
}
func (s *Service) updateRemoteRevision(libraryID string, revision *string) {
	if revision == nil {
		return
	}
	value := *revision
	_ = s.config.Update(func(cfg *config.AppConfig) {
		for i := range cfg.Libraries {
			if cfg.Libraries[i].ID == libraryID {
				cfg.Libraries[i].RemoteRevision = &value
			}
		}
	})
}
func (s *Service) publish(ctx context.Context, library model.RegisteredLibrary, operationID string, songIDs []string, whole bool, expectedOverride *int64, approval *ApprovedConflict) error {
	workingRoot, database, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	state, err := loadRepositoryState(workingRoot)
	if err != nil {
		return err
	}
	expected := state.CommittedGeneration
	if expectedOverride != nil {
		expected = *expectedOverride
	}
	now := time.Now().UnixMilli()
	operation := model.RemoteOperation{OperationID: operationID, LibraryID: library.ID, Kind: model.RemoteOperationPublish, State: model.RemoteOperationRunning, ExpectedGeneration: &expected, CreatedAtMS: now, UpdatedAtMS: now}
	songIDs = sortedStrings(songIDs)
	s.emitStatuses(songIDs, library.ID, model.UploadRunning, 5, nil, nil)
	request := PublishRequest{RepositoryID: state.RepositoryID, WriterID: state.WriterID, OperationID: operationID, ExpectedGeneration: expected, ExpectedBaseSHA256: stringPointerOrNil(state.LocalBaseSHA256), Changes: ChangeSet{SongIDs: songIDs, WholeRepository: whole}}
	if approval != nil {
		request.ConflictPolicy.KeepLocal = approval
	}
	provider, err := s.providerFor(ctx, library)
	if err == nil {
		var outcome PublishOutcome
		outcome, err = PublishChanges(ctx, provider, workingRoot, database, request)
		if err == nil {
			switch outcome.Kind {
			case PublishConflicted:
				state.LocalState, state.Conflict = LocalStateConflicted, conflictStateFromCore(operationID, outcome.Conflict, songIDs, whole, expected)
				operation.State = model.RemoteOperationConflicted
				err = ErrConflict
			case PublishCommitted, PublishAlreadyCommitted:
				snapshot := outcome.Snapshot
				now = time.Now().UnixMilli()
				state.CommittedGeneration, state.LocalBaseGeneration, state.LocalBaseSHA256 = snapshot.Generation, snapshot.Generation, snapshot.DatabaseSHA256
				state.LocalState, state.ActiveOperationID, state.LastSuccessAtMS, state.LastErrorCode, state.Conflict = LocalStateClean, "", now, "", nil
				operation.State, operation.Percent, operation.TargetGeneration = model.RemoteOperationCompleted, 100, &snapshot.Generation
				s.updateRemoteRevision(library.ID, snapshot.ManifestRevision)
			default:
				err = fmt.Errorf("%w: publish ended without a committed snapshot", ErrIntegrity)
			}
		}
	}
	if err != nil && operation.State != model.RemoteOperationConflicted {
		operation.State = model.RemoteOperationFailed
		state.LocalState = LocalStateDirty
		state.LastErrorCode = "internal"
		if code, _ := operationErrorFields(err); code != nil {
			state.LastErrorCode = *code
		}
	}
	operation.ErrorCode, operation.ErrorDetail = operationErrorFields(err)
	operation.UpdatedAtMS = time.Now().UnixMilli()
	rememberOperation(&state, operation)
	if saveErr := saveRepositoryState(workingRoot, state); err == nil {
		err = saveErr
	}
	if err != nil {
		s.emitStatuses(songIDs, library.ID, model.UploadFailed, operation.Percent, nil, err)
	} else {
		detail := fmt.Sprintf("committed generation %d", state.CommittedGeneration)
		s.emitStatuses(songIDs, library.ID, model.UploadCompleted, 100, &detail, nil)
	}
	s.emitDiagnostics()
	return err
}
func rememberOperation(state *repositorySyncState, operation model.RemoteOperation) {
	for i, existing := range state.RecentOperations {
		if existing.OperationID == operation.OperationID {
			state.RecentOperations[i] = operation
			return
		}
	}
	state.RecentOperations = append([]model.RemoteOperation{operation}, state.RecentOperations...)
	if len(state.RecentOperations) > 20 {
		state.RecentOperations = state.RecentOperations[:20]
	}
}
func (s *Service) recordPullSuccess(library model.RegisteredLibrary, result PullResult) error {
	if !result.Changed {
		return nil
	}
	workingRoot, _, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	state, err := loadRepositoryState(workingRoot)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	state.CommittedGeneration, state.LocalBaseGeneration, state.LocalBaseSHA256 = result.Generation, result.Generation, result.DatabaseSHA256
	state.LocalState, state.ActiveOperationID, state.LastSuccessAtMS, state.LastErrorCode, state.Conflict = LocalStateClean, "", now, "", nil
	if result.Manifest != nil {
		state.RepositoryID = result.Manifest.RepositoryID
	}
	rememberOperation(&state, model.RemoteOperation{OperationID: "pull-" + fmt.Sprint(now), LibraryID: library.ID, Kind: model.RemoteOperationPull, State: model.RemoteOperationCompleted, TargetGeneration: &result.Generation, CreatedAtMS: now, UpdatedAtMS: now, Percent: 100})
	if err := saveRepositoryState(workingRoot, state); err != nil {
		return err
	}
	s.updateRemoteRevision(library.ID, result.ManifestRevision)
	return nil
}
func (s *Service) pullIfNeeded(ctx context.Context, library model.RegisteredLibrary, force bool) error {
	workingRoot, database, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	state, err := loadRepositoryState(workingRoot)
	if err != nil {
		return err
	}
	rows, err := readLibraryOutbox(database)
	if err != nil {
		return err
	}
	if state.Conflict != nil || (!force && (len(rows) != 0 || state.LocalState != LocalStateClean)) {
		return nil
	}
	provider, err := s.providerFor(ctx, library)
	if err != nil {
		return err
	}
	probe, err := readManifest(ctx, provider)
	if err != nil || probe.Manifest == nil {
		return err
	}
	if probe.Manifest.Generation < state.LocalBaseGeneration {
		return prePublishTimeTravelError(state.LocalBaseGeneration, probe.Manifest.Generation)
	}
	if probe.Manifest.Generation == state.LocalBaseGeneration && probe.Manifest.DatabaseSHA256 == state.LocalBaseSHA256 {
		return nil
	}
	result, err := PullRemoteSnapshot(ctx, provider, workingRoot, database)
	if err != nil {
		return err
	}
	return s.recordPullSuccess(library, result)
}
func (s *Service) Sync(ctx context.Context) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return nil
	}
	workingRoot, database, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	if err := initializeRemoteLibraryRoot(workingRoot); err != nil {
		return err
	}
	state, err := loadRepositoryState(workingRoot)
	if err != nil {
		return err
	}
	if state.Conflict != nil {
		return nil
	}
	rows, err := readLibraryOutbox(database)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := s.publish(ctx, library, row.OperationID, row.SongIDs, row.WholeRepository, row.ExpectedGeneration, nil); err != nil {
			return err
		}
		if err := clearLibraryOutboxRows(database, []string{row.OperationID}); err != nil {
			return err
		}
	}
	return s.pullIfNeeded(ctx, library, false)
}
func (s *Service) UploadSong(ctx context.Context, songID string) error {
	if strings.TrimSpace(songID) == "" {
		return errors.New("song id must not be empty")
	}
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return errors.New("the active library is not a remote repository")
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	token, err := randomToken(12)
	if err != nil {
		return err
	}
	return s.publish(ctx, library, "publish-"+token, []string{songID}, false, nil, nil)
}
func (s *Service) DeleteRemoteSong(ctx context.Context, songID string) error {
	return s.UploadSong(ctx, songID)
}
func (s *Service) Diagnostics(ctx context.Context) (model.RemoteDiagnostics, error) {
	if err := ctx.Err(); err != nil {
		return model.RemoteDiagnostics{}, err
	}
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return model.RemoteDiagnostics{HasActiveRemote: false}, nil
	}
	workingRoot, database, err := workingRootForLibrary(library)
	if err != nil {
		return model.RemoteDiagnostics{}, err
	}
	state, err := loadRepositoryState(workingRoot)
	if err != nil {
		return model.RemoteDiagnostics{}, err
	}
	var digest *string
	if value, err := databaseDigest(database); err == nil {
		digest = &value
	}
	var conflict *model.RemoteConflict
	if state.Conflict != nil {
		conflict = &model.RemoteConflict{OperationID: state.Conflict.OperationID, RemoteGeneration: state.Conflict.RemoteGeneration, Songs: append([]model.RemoteConflictSong(nil), state.Conflict.Songs...), WholeRepository: state.Conflict.WholeRepository}
	}
	return model.RemoteDiagnostics{HasActiveRemote: true, RepositoryID: stringPointerOrNil(state.RepositoryID), WriterID: stringPointerOrNil(state.WriterID), CommittedGeneration: state.CommittedGeneration, LocalBaseGeneration: state.LocalBaseGeneration, LocalState: string(state.LocalState), LocalDBDigest: digest, ActiveOperationID: stringPointerOrNil(state.ActiveOperationID), LastSuccessAtMS: intPointerOrNil(state.LastSuccessAtMS), LastErrorCode: stringPointerOrNil(state.LastErrorCode), RecentOperations: append([]model.RemoteOperation(nil), state.RecentOperations...), Conflict: conflict}, nil
}
func (s *Service) ResolveConflict(ctx context.Context, operationID string, resolution model.RemoteConflictResolution, songIDs []string) error {
	library, err := s.operationLibrary(libraryIDForOperation(s, operationID))
	if err != nil {
		return err
	}
	workingRoot, database, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	state, err := loadRepositoryState(workingRoot)
	if err != nil {
		return err
	}
	conflict := state.Conflict
	if conflict == nil || conflict.OperationID != operationID {
		return fmt.Errorf("remote operation %q is not conflicted", operationID)
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	switch resolution {
	case model.RemoteConflictKeepLocal:
		approved := append([]string(nil), songIDs...)
		if len(approved) == 0 {
			for _, song := range conflict.Songs {
				approved = append(approved, song.SongID)
			}
		}
		allowed := map[string]bool{}
		for _, song := range conflict.Songs {
			allowed[song.SongID] = true
		}
		for _, songID := range approved {
			if !conflict.WholeRepository && !allowed[songID] {
				return fmt.Errorf("song %q is outside the recorded conflict approval", songID)
			}
		}
		approval := &ApprovedConflict{RemoteGeneration: conflict.RemoteGeneration, SongIDs: approved, WholeRepository: conflict.WholeRepository && len(songIDs) == 0}
		expected := conflict.ExpectedGeneration
		if err := s.publish(ctx, library, operationID, conflict.RequestSongIDs, conflict.RequestWhole, &expected, approval); err != nil {
			return err
		}
		return clearLibraryOutboxRows(database, []string{operationID})
	case model.RemoteConflictUseRemote:
		provider, err := s.providerFor(ctx, library)
		if err != nil {
			return err
		}
		result, err := PullRemoteSnapshot(ctx, provider, workingRoot, database)
		if err != nil {
			return err
		}
		if err := clearLibraryOutboxRows(database, []string{operationID}); err != nil {
			return err
		}
		state.Conflict = nil
		if err := saveRepositoryState(workingRoot, state); err != nil {
			return err
		}
		return s.recordPullSuccess(library, result)
	default:
		return fmt.Errorf("unknown remote conflict resolution %q", resolution)
	}
}
func libraryIDForOperation(s *Service, operationID string) string {
	for _, library := range s.config.Config().Libraries {
		if library.Kind != model.LibraryKindRemote || library.CachedDBPath == nil {
			continue
		}
		if state, err := loadRepositoryState(filepath.Dir(*library.CachedDBPath)); err == nil && state.Conflict != nil && state.Conflict.OperationID == operationID {
			return library.ID
		}
	}
	return ""
}
func (s *Service) RecoverOperations(ctx context.Context) error { return s.Sync(ctx) }
func (s *Service) CacheStats(ctx context.Context) (model.RemoteCacheStats, error) {
	return s.cache.Stats(ctx)
}
func (s *Service) SetCacheLimit(ctx context.Context, bytes uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.cache.SetLimit(bytes)
	return s.config.Update(func(cfg *config.AppConfig) { cfg.RemoteCacheBytesLimit = &bytes })
}
func (s *Service) ClearCache(ctx context.Context) error { return s.cache.Clear(ctx) }
func (s *Service) remoteAssetPaths(library model.RegisteredLibrary, songID string) ([]string, error) {
	_, database, err := workingRootForLibrary(library)
	if err != nil {
		return nil, err
	}
	return referencedAssetPaths(database, []string{songID})
}
func (s *Service) PinSong(ctx context.Context, songID string) error {
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return errors.New("the active library is not a remote repository")
	}
	provider, err := s.providerFor(ctx, library)
	if err != nil {
		return err
	}
	paths, err := s.remoteAssetPaths(library, songID)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("song %q has no remote assets", songID)
	}
	completed := []string{}
	rollback := func() {
		for _, path := range completed {
			_ = s.cache.Unpin(context.Background(), library.ID, path)
		}
	}
	for _, path := range paths {
		if err := s.cache.Pin(ctx, library.ID, path); err != nil {
			rollback()
			return err
		}
		completed = append(completed, path)
		meta, err := statRemoteObject(ctx, provider, path)
		if err != nil {
			rollback()
			return err
		}
		for offset := uint64(0); offset < meta.Size; {
			length := min(uint64(SnapshotDownloadChunk), meta.Size-offset)
			if _, err := s.cache.Read(ctx, provider, library.ID, path, meta.Revision, meta.Size, offset, length); err != nil {
				rollback()
				return err
			}
			offset += length
		}
	}
	return nil
}
func (s *Service) UnpinSong(ctx context.Context, songID string) error {
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return errors.New("the active library is not a remote repository")
	}
	paths, err := s.remoteAssetPaths(library, songID)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := s.cache.Unpin(ctx, library.ID, path); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) IsPinned(ctx context.Context, songHash string) bool {
	if ctx.Err() != nil || songHash == "" {
		return false
	}
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return false
	}
	paths, err := s.remoteAssetPaths(library, songHash)
	if err != nil || len(paths) == 0 {
		return false
	}
	for _, path := range paths {
		if !s.cache.IsPinned(library.ID, path) {
			return false
		}
	}
	return true
}
func (s *Service) OpenRangeReaderPath(ctx context.Context, libraryID, relativePath string) (*RangeReader, error) {
	library, err := s.operationLibrary(libraryID)
	if err != nil {
		return nil, err
	}
	provider, err := s.providerFor(ctx, library)
	if err != nil {
		return nil, err
	}
	meta, err := statRemoteObject(ctx, provider, relativePath)
	if err != nil {
		return nil, err
	}
	return NewRangeReader(ctx, s.cache, provider, libraryID, relativePath, meta.Revision, meta.Size), nil
}
func (s *Service) OpenRangeReader(ctx context.Context, songHash string) (io.ReadSeekCloser, int64, error) {
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return nil, 0, errors.New("the active library is not a remote repository")
	}
	paths, err := s.remoteAssetPaths(library, songHash)
	if err != nil {
		return nil, 0, err
	}
	relativePath := ""
	for _, path := range paths {
		if strings.HasPrefix(path, "media/") {
			relativePath = path
			break
		}
	}
	if relativePath == "" {
		return nil, 0, fmt.Errorf("song %q has no primary remote media asset", songHash)
	}
	reader, err := s.OpenRangeReaderPath(ctx, library.ID, relativePath)
	if err != nil {
		return nil, 0, err
	}
	return reader, int64(reader.Size()), nil
}
