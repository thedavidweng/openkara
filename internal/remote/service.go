package remote

import (
	"context"
	"crypto/sha256"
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

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

var _ contracts.RemoteService = (*Service)(nil)

type ProviderFactoryFunc func(context.Context, model.RegisteredLibrary) (StorageProvider, error)

type Service struct {
	appDataDir string
	config     *config.Manager
	bus        *events.Bus
	creds      credentials.Store
	httpClient *http.Client
	urlOpener  func(string) error

	control  *ControlDB
	cache    *MediaCache
	executor *DurableExecutor

	providerFactory ProviderFactoryFunc

	authMu       sync.Mutex
	authSessions map[string]*authSession

	syncMu sync.Mutex

	triggerMu      sync.Mutex
	syncRequests   chan struct{}
	syncTimer      *time.Timer
	syncStop       chan struct{}
	syncStopOnce   sync.Once
	syncWorkerDone chan struct{}
	syncDebounce   time.Duration
	libraryUnsub   func()
	closed         bool
}

type ServiceOption func(*Service)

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

// WithProviderFactory is the test and embedding seam for deterministic
// providers. Production wiring leaves it nil and uses the real provider
// adapters plus credentials.Store.
func WithProviderFactory(factory ProviderFactoryFunc) ServiceOption {
	return func(s *Service) { s.providerFactory = factory }
}

func NewService(appDataDir string, configManager *config.Manager, bus *events.Bus, store credentials.Store, options ...ServiceOption) (*Service, error) {
	if appDataDir == "" {
		var err error
		appDataDir, err = config.AppDataDir()
		if err != nil {
			return nil, err
		}
	}
	if configManager == nil {
		var err error
		configManager, err = config.Open(appDataDir)
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(appDataDir, 0o755); err != nil {
		return nil, err
	}
	control, err := OpenControlDB(filepath.Join(appDataDir, ControlDBFilename))
	if err != nil {
		return nil, err
	}
	if bus == nil {
		bus = events.NewBus()
	}
	service := &Service{
		appDataDir:   appDataDir,
		config:       configManager,
		bus:          bus,
		creds:        store,
		httpClient:   http.DefaultClient,
		urlOpener:    defaultURLOpener,
		control:      control,
		authSessions: make(map[string]*authSession),
	}
	for _, option := range options {
		option(service)
	}
	service.migrateWebDAVSecrets()
	currentConfig := configManager.Config()
	limit := currentConfig.EffectiveRemoteCacheBytesLimit()
	service.cache = NewMediaCache(filepath.Join(appDataDir, config.RemoteCacheDirName), control, limit)
	service.executor = NewDurableExecutor(control, bus)
	if err := service.cache.Reconcile(context.Background()); err != nil {
		_ = control.Close()
		return nil, err
	}
	service.syncRequests = make(chan struct{}, 1)
	service.syncStop = make(chan struct{})
	service.syncWorkerDone = make(chan struct{})
	service.syncDebounce = 150 * time.Millisecond
	go service.backgroundSyncWorker()
	service.libraryUnsub = events.Subscribe(service.bus, events.LibraryUpdated, func(events.LibraryUpdatedEvent) {
		service.TriggerSync()
	})
	return service, nil
}

// TriggerSync schedules one serialized background synchronization. Repeated
// mutations inside the debounce window coalesce into a single sync; mutations
// that arrive while a sync is running queue exactly one follow-up pass.
func (s *Service) TriggerSync() {
	s.triggerMu.Lock()
	defer s.triggerMu.Unlock()
	if s.closed || s.syncRequests == nil {
		return
	}
	if s.syncTimer != nil {
		s.syncTimer.Stop()
	}
	s.syncTimer = time.AfterFunc(s.syncDebounce, func() {
		select {
		case s.syncRequests <- struct{}{}:
		default:
		case <-s.syncStop:
		}
	})
}

func (s *Service) backgroundSyncWorker() {
	defer close(s.syncWorkerDone)
	backoff := 500 * time.Millisecond
	for {
		select {
		case <-s.syncStop:
			return
		case <-s.syncRequests:
		}
		err := s.Sync(context.Background())
		if err == nil {
			backoff = 500 * time.Millisecond
			continue
		}
		if errors.Is(err, context.Canceled) {
			continue
		}
		timer := time.NewTimer(backoff)
		select {
		case <-s.syncStop:
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 8*time.Second {
			backoff *= 2
		}
		// The failed attempt is retried even if no new mutation arrived.
		select {
		case s.syncRequests <- struct{}{}:
		default:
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
	if s.syncStop != nil {
		s.syncStopOnce.Do(func() { close(s.syncStop) })
		<-s.syncWorkerDone
	}
	s.authMu.Lock()
	for _, session := range s.authSessions {
		session.close()
	}
	s.authSessions = make(map[string]*authSession)
	s.authMu.Unlock()
	return s.control.Close()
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

func nowExpiryPointer(duration time.Duration) *int64 {
	value := time.Now().Add(duration).UnixMilli()
	return &value
}

func (s *Service) BeginAuth(ctx context.Context, provider model.RemoteProvider, connectionConfig model.RemoteConnectionConfig) (model.RemoteAuthStart, error) {
	switch provider {
	case model.RemoteProviderGoogleDrive:
		clientID := firstNonempty(connectionConfig.OAuthClientID, os.Getenv("OPENKARA_GOOGLE_DRIVE_CLIENT_ID"))
		var clientSecret *string
		if value := strings.TrimSpace(os.Getenv("OPENKARA_GOOGLE_DRIVE_CLIENT_SECRET")); value != "" {
			clientSecret = &value
		}
		session, err := startLoopbackOAuthSession(ctx, provider, clientID, clientSecret, endpointEnv("OPENKARA_GOOGLE_AUTH_URL", googleDriveAuthURL), endpointEnv("OPENKARA_GOOGLE_TOKEN_URL", googleDriveTokenURL), s.httpClient, nil, false, func(ctx context.Context, token string) (string, error) {
			return googleDriveAccountID(ctx, s.httpClient, token)
		})
		if err != nil {
			return model.RemoteAuthStart{}, err
		}
		session.config = connectionConfig
		s.storeAuthSession(session)
		return model.RemoteAuthStart{SessionID: session.sessionID, Provider: provider, AuthorizationURL: &session.authorizationURL, ExpiresAtMS: nowExpiryPointer(15 * time.Minute)}, nil
	case model.RemoteProviderDropbox:
		appKey := firstNonempty(connectionConfig.AppKey, os.Getenv("OPENKARA_DROPBOX_APP_KEY"))
		var appSecret *string
		if value := strings.TrimSpace(os.Getenv("OPENKARA_DROPBOX_APP_SECRET")); value != "" {
			appSecret = &value
		}
		session, err := startLoopbackOAuthSession(ctx, provider, appKey, appSecret, endpointEnv("OPENKARA_DROPBOX_AUTH_URL", dropboxAuthURL), endpointEnv("OPENKARA_DROPBOX_TOKEN_URL", dropboxTokenURL), s.httpClient, nil, false, func(ctx context.Context, token string) (string, error) {
			return dropboxAccountID(ctx, s.httpClient, token)
		})
		if err != nil {
			return model.RemoteAuthStart{}, err
		}
		session.config = connectionConfig
		s.storeAuthSession(session)
		return model.RemoteAuthStart{SessionID: session.sessionID, Provider: provider, AuthorizationURL: &session.authorizationURL, ExpiresAtMS: nowExpiryPointer(15 * time.Minute)}, nil
	case model.RemoteProviderWebDAV:
		if strings.TrimSpace(connectionConfig.ServerURL) == "" {
			return model.RemoteAuthStart{}, errors.New("WebDAV server_url is required")
		}
		sessionID, err := randomToken(16)
		if err != nil {
			return model.RemoteAuthStart{}, err
		}
		username := connectionConfig.OAuthClientID
		password := webdavConfigPassword(connectionConfig)
		probe, err := NewWebDAVProvider(connectionConfig.ServerURL, username, password, s.httpClient)
		if err != nil {
			return model.RemoteAuthStart{}, err
		}
		if err := probe.TestConnection(ctx); err != nil {
			return model.RemoteAuthStart{}, err
		}
		host := "webdav"
		if parsed, err := url.Parse(connectionConfig.ServerURL); err == nil && parsed.Host != "" {
			host = parsed.Host
		}
		session := &authSession{
			sessionID:   "webdav-" + sessionID,
			provider:    provider,
			state:       model.RemoteAuthReady,
			expiresAtMS: time.Now().Add(15 * time.Minute).UnixMilli(),
			accountID:   username + "@" + host,
			config:      connectionConfig,
		}
		s.storeAuthSession(session)
		return model.RemoteAuthStart{SessionID: session.sessionID, Provider: provider, AuthorizationURL: nil, ExpiresAtMS: nowExpiryPointer(15 * time.Minute)}, nil
	default:
		return model.RemoteAuthStart{}, fmt.Errorf("unsupported remote provider %q", provider)
	}
}

func firstNonempty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (s *Service) storeAuthSession(session *authSession) {
	s.authMu.Lock()
	s.authSessions[session.sessionID] = session
	s.authMu.Unlock()
}

func (s *Service) PollAuth(ctx context.Context, sessionID string) (model.RemoteAuthStatus, error) {
	s.authMu.Lock()
	session, exists := s.authSessions[sessionID]
	s.authMu.Unlock()
	if !exists {
		return model.RemoteAuthStatus{}, fmt.Errorf("remote auth session %q was not found", sessionID)
	}
	select {
	case <-ctx.Done():
		return model.RemoteAuthStatus{}, ctx.Err()
	default:
	}
	session.mu.Lock()
	if session.state == model.RemoteAuthPending && time.Now().UnixMilli() > session.expiresAtMS {
		session.state = model.RemoteAuthFailed
		session.err = errors.New("remote authorization session expired")
	}
	session.mu.Unlock()
	return session.snapshot(), nil
}

func (s *Service) CancelAuth(ctx context.Context, sessionID string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	s.authMu.Lock()
	session, exists := s.authSessions[sessionID]
	delete(s.authSessions, sessionID)
	s.authMu.Unlock()
	if exists {
		session.close()
	}
	return nil
}

func (s *Service) OpenAuthorizationURL(ctx context.Context, rawURL string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	return s.urlOpener(rawURL)
}

func (s *Service) readySessions(provider model.RemoteProvider) []*authSession {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	out := make([]*authSession, 0)
	for _, session := range s.authSessions {
		session.mu.Lock()
		if session.provider == provider && session.state == model.RemoteAuthReady {
			out = append(out, session)
		}
		session.mu.Unlock()
	}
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

type remoteFolderListing struct {
	Locator     string
	DisplayName string
}

func googleDriveListRootFolders(ctx context.Context, client *http.Client, token string) ([]remoteFolderListing, error) {
	if client == nil {
		client = http.DefaultClient
	}
	query := url.Values{}
	query.Set("q", "mimeType='application/vnd.google-apps.folder' and trashed=false")
	query.Set("fields", "files(id,name)")
	query.Set("pageSize", "100")
	query.Set("supportsAllDrives", "true")
	query.Set("includeItemsFromAllDrives", "true")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpointEnv("OPENKARA_GOOGLE_API_BASE", googleDriveAPIBase)+"/drive/v3/files?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Google Drive folder list failed with status %d", resp.StatusCode)
	}
	var decoded struct {
		Files []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return nil, err
	}
	out := make([]remoteFolderListing, 0, len(decoded.Files))
	for _, file := range decoded.Files {
		if file.ID != "" {
			out = append(out, remoteFolderListing{Locator: file.ID, DisplayName: file.Name})
		}
	}
	return out, nil
}

func dropboxListRootFolders(ctx context.Context, client *http.Client, token string) ([]remoteFolderListing, error) {
	provider := NewDropboxProvider("/probe-root", staticTokenProvider(token), client)
	resp, err := provider.rpc(ctx, "/2/files/list_folder", map[string]any{"path": "", "recursive": false, "include_deleted": false})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, dropboxStatusError(resp)
	}
	var decoded struct {
		Entries []struct {
			Tag         string `json:".tag"`
			Name        string `json:"name"`
			PathDisplay string `json:"path_display"`
		} `json:"entries"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return nil, err
	}
	out := make([]remoteFolderListing, 0)
	for _, entry := range decoded.Entries {
		if entry.Tag == "folder" && entry.PathDisplay != "" {
			out = append(out, remoteFolderListing{Locator: entry.PathDisplay, DisplayName: entry.Name})
		}
	}
	return out, nil
}

func (s *Service) ListRemoteRoots(ctx context.Context, provider model.RemoteProvider, connectionConfig model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	sessions := s.readySessions(provider)
	out := make([]model.RemoteLibraryCandidate, 0, len(sessions))
	for _, session := range sessions {
		session.mu.Lock()
		locator := session.remoteRootLocator
		displayName := session.displayName
		if displayName == "" {
			displayName = "Remote Repository"
		}
		if locator == "" {
			switch provider {
			case model.RemoteProviderDropbox:
				locator = NormalizeDropboxRootPath("", displayName)
			case model.RemoteProviderWebDAV:
				rootPath := slugify(displayName)
				joined, err := JoinWebDAVRootURL(session.config.ServerURL, rootPath)
				if err == nil {
					locator = joined
				}
			case model.RemoteProviderGoogleDrive:
				locator = ""
			}
		}
		accountID := session.accountID
		accessToken := session.accessToken
		session.mu.Unlock()
		if accessToken != "" {
			var folders []remoteFolderListing
			var listErr error
			switch provider {
			case model.RemoteProviderGoogleDrive:
				folders, listErr = googleDriveListRootFolders(ctx, s.httpClient, accessToken)
			case model.RemoteProviderDropbox:
				folders, listErr = dropboxListRootFolders(ctx, s.httpClient, accessToken)
			}
			if listErr == nil && len(folders) != 0 {
				for _, folder := range folders {
					name := folder.DisplayName
					if name == "" {
						name = displayName
					}
					out = append(out, model.RemoteLibraryCandidate{
						Provider: provider, RemoteRootLocator: folder.Locator,
						RemotePathDisplay: computeRemotePathDisplay(provider, folder.Locator, name),
						DisplayName:       name, AccountID: &accountID,
					})
				}
				continue
			}
		}
		if provider == model.RemoteProviderGoogleDrive && locator == "" {
			// Drive folder ids are allocated when the folder is created or
			// explicitly chosen; an unbound id cannot be represented honestly.
			continue
		}
		out = append(out, model.RemoteLibraryCandidate{
			Provider:          provider,
			RemoteRootLocator: locator,
			RemotePathDisplay: computeRemotePathDisplay(provider, locator, displayName),
			DisplayName:       displayName,
			AccountID:         &accountID,
		})
	}
	return out, nil
}

func selectAuthSession(sessions []*authSession, candidate model.RemoteLibraryCandidate) *authSession {
	for index := len(sessions) - 1; index >= 0; index-- {
		session := sessions[index]
		session.mu.Lock()
		matches := true
		if candidate.AccountID != nil && *candidate.AccountID != "" && session.accountID != "" && session.accountID != *candidate.AccountID {
			matches = false
		}
		if candidate.RemoteRootLocator != "" && session.remoteRootLocator != "" && session.remoteRootLocator != candidate.RemoteRootLocator {
			matches = false
		}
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
	marker := map[string]any{
		"version":    1,
		"created_at": time.Now().Unix(),
		"identifier": "com.openkara.library",
	}
	data, err := json.MarshalIndent(marker, "", "  ")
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
	for _, dir := range []string{"media", "media-g", "stems", "artwork", filepath.Join(".openkara", "base"), filepath.Join(".openkara", "candidates"), filepath.Join(".openkara", "rebase")} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			return err
		}
	}
	return initializeLibraryDatabase(filepath.Join(root, "openkara.db"))
}

func initializeLibraryDatabase(path string) error {
	db, err := openSQLite(path)
	if err != nil {
		return err
	}
	defer db.Close()
	statements := []string{
		`PRAGMA foreign_keys=ON`,
		`CREATE TABLE IF NOT EXISTS songs (
		  hash TEXT PRIMARY KEY,
		  file_path TEXT,
		  title TEXT,
		  artist TEXT,
		  album TEXT,
		  duration_ms INTEGER,
		  cover_art BLOB,
		  imported_at INTEGER NOT NULL,
		  original_ext TEXT,
		  cdg_path TEXT,
		  media_g_container TEXT,
		  instrumental INTEGER NOT NULL DEFAULT 0,
		  language TEXT,
		  audio_source_kind TEXT NOT NULL DEFAULT 'original',
		  artwork_thumb_path TEXT,
		  artwork_preview_path TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS stems (
		  song_hash TEXT PRIMARY KEY REFERENCES songs(hash),
		  vocals_path TEXT NOT NULL,
		  accomp_path TEXT NOT NULL,
		  separated_at INTEGER NOT NULL,
		  drums_path TEXT,
		  bass_path TEXT,
		  other_path TEXT,
		  model_variant TEXT DEFAULT 'htdemucs'
		)`,
		`CREATE TABLE IF NOT EXISTS lyrics (
		  song_hash TEXT PRIMARY KEY REFERENCES songs(hash),
		  lrc TEXT NOT NULL,
		  source TEXT NOT NULL,
		  offset_ms INTEGER NOT NULL DEFAULT 0,
		  fetched_at INTEGER NOT NULL,
		  word_timed_checked_at INTEGER
		)`,
		`CREATE TABLE IF NOT EXISTS library_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS playlists (
		  id TEXT PRIMARY KEY,
		  name TEXT NOT NULL,
		  created_at INTEGER NOT NULL,
		  updated_at INTEGER NOT NULL,
		  sort_order INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS playlist_songs (
		  playlist_id TEXT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
		  song_hash TEXT NOT NULL REFERENCES songs(hash) ON DELETE CASCADE,
		  added_at INTEGER NOT NULL,
		  sort_order INTEGER NOT NULL DEFAULT 0,
		  singer TEXT,
		  PRIMARY KEY (playlist_id, song_hash)
		)`,
		`CREATE TABLE IF NOT EXISTS rotation_state (
		  id INTEGER PRIMARY KEY DEFAULT 1 CHECK (id = 1),
		  singer_names TEXT NOT NULL DEFAULT '[]',
		  current_index INTEGER NOT NULL DEFAULT 0,
		  mode TEXT NOT NULL DEFAULT 'round_robin',
		  active INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS waveforms (
		  song_hash TEXT NOT NULL,
		  buckets INTEGER NOT NULL CHECK (buckets BETWEEN 24 AND 1000),
		  peaks BLOB NOT NULL,
		  PRIMARY KEY (song_hash, buckets),
		  FOREIGN KEY (song_hash) REFERENCES songs(hash) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS remote_publish_outbox (
		  operation_id TEXT PRIMARY KEY NOT NULL,
		  song_ids_json TEXT NOT NULL,
		  whole_repository INTEGER NOT NULL DEFAULT 0,
		  expected_generation INTEGER,
		  source_db_digest TEXT,
		  created_at_ms INTEGER NOT NULL,
		  projected_at_ms INTEGER
		)`,
		`CREATE TABLE IF NOT EXISTS streaming_track_identities (
		  source TEXT NOT NULL,
		  remote_track_id TEXT NOT NULL,
		  song_hash TEXT NOT NULL REFERENCES songs(hash) ON DELETE CASCADE,
		  PRIMARY KEY (source, remote_track_id)
		)`,
		`CREATE TABLE IF NOT EXISTS playlist_origin_stamps (
		  source TEXT NOT NULL,
		  remote_playlist_id TEXT NOT NULL,
		  playlist_id TEXT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
		  PRIMARY KEY (source, remote_playlist_id)
		)`,
		`CREATE TABLE IF NOT EXISTS playable_matches (
		  source TEXT NOT NULL,
		  remote_track_id TEXT NOT NULL,
		  match_source TEXT NOT NULL,
		  match_remote_track_id TEXT NOT NULL,
		  matched_at_ms INTEGER NOT NULL,
		  PRIMARY KEY (source, remote_track_id)
		)`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) AddRemoteLibrary(ctx context.Context, candidate model.RemoteLibraryCandidate, connectionConfig model.RemoteConnectionConfig) (model.LibraryRegistrySnapshot, error) {
	sessions := s.readySessions(candidate.Provider)
	session := selectAuthSession(sessions, candidate)
	if session == nil && candidate.Provider != model.RemoteProviderWebDAV {
		return model.LibraryRegistrySnapshot{}, fmt.Errorf("%w: no ready authorization session for %s", ErrAuthRequired, candidate.Provider)
	}
	locator := candidate.RemoteRootLocator
	displayName := candidate.DisplayName
	if displayName == "" {
		displayName = "Remote Repository"
	}
	accountID := ""
	if candidate.AccountID != nil {
		accountID = *candidate.AccountID
	}
	if session != nil {
		session.mu.Lock()
		if accountID == "" {
			accountID = session.accountID
		}
		session.mu.Unlock()
	}
	if accountID == "" {
		accountID = string(candidate.Provider)
	}

	switch candidate.Provider {
	case model.RemoteProviderGoogleDrive:
		if session == nil {
			return model.LibraryRegistrySnapshot{}, ErrAuthRequired
		}
		session.mu.Lock()
		token := session.accessToken
		session.mu.Unlock()
		if locator == "" {
			var err error
			locator, err = googleDriveCreateRoot(ctx, s.httpClient, token, displayName)
			if err != nil {
				return model.LibraryRegistrySnapshot{}, err
			}
		}
	case model.RemoteProviderDropbox:
		if session == nil {
			return model.LibraryRegistrySnapshot{}, ErrAuthRequired
		}
		if locator == "" {
			locator = NormalizeDropboxRootPath("", displayName)
		}
		session.mu.Lock()
		token := session.accessToken
		session.mu.Unlock()
		provider := NewDropboxProvider(locator, staticTokenProvider(token), s.httpClient)
		if err := provider.EnsureDir(ctx, ""); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	case model.RemoteProviderWebDAV:
		rootPath := slugify(displayName)
		if locator == "" {
			joined, err := JoinWebDAVRootURL(connectionConfig.ServerURL, rootPath)
			if err != nil {
				return model.LibraryRegistrySnapshot{}, err
			}
			locator = joined
		}
	default:
		return model.LibraryRegistrySnapshot{}, fmt.Errorf("unsupported remote provider %q", candidate.Provider)
	}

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
		switch candidate.Provider {
		case model.RemoteProviderGoogleDrive:
			secret := oauthSecret{ClientSecret: session.clientSecret, AccessToken: session.accessToken, RefreshToken: session.refreshToken, AccessTokenExpiresAtMS: session.expiresTokenMS}
			if secret.RefreshToken == "" {
				session.mu.Unlock()
				return model.LibraryRegistrySnapshot{}, errors.New("Google Drive did not return a refresh token")
			}
			if err := saveOAuthSecret(s.creds, libraryID, secret); err != nil {
				session.mu.Unlock()
				return model.LibraryRegistrySnapshot{}, err
			}
			connectionCopy.OAuthClientID = session.clientID
		case model.RemoteProviderDropbox:
			secret := oauthSecret{AppSecret: session.clientSecret, AccessToken: session.accessToken, RefreshToken: session.refreshToken, AccessTokenExpiresAtMS: session.expiresTokenMS}
			if secret.RefreshToken == "" {
				session.mu.Unlock()
				return model.LibraryRegistrySnapshot{}, errors.New("Dropbox did not return a refresh token")
			}
			if err := saveOAuthSecret(s.creds, libraryID, secret); err != nil {
				session.mu.Unlock()
				return model.LibraryRegistrySnapshot{}, err
			}
			connectionCopy.AppKey = session.clientID
		case model.RemoteProviderWebDAV:
			if err := saveWebDAVSecret(s.creds, libraryID, session.config.OAuthClientID, webdavConfigPassword(session.config)); err != nil {
				session.mu.Unlock()
				return model.LibraryRegistrySnapshot{}, err
			}
			connectionCopy.ServerURL = session.config.ServerURL
			connectionCopy.OAuthClientID = session.config.OAuthClientID
		}
		session.remoteRootLocator = locator
		session.displayName = displayName
		session.mu.Unlock()
	} else if candidate.Provider == model.RemoteProviderWebDAV {
		if err := saveWebDAVSecret(s.creds, libraryID, connectionConfig.OAuthClientID, webdavConfigPassword(connectionConfig)); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	if candidate.Provider == model.RemoteProviderWebDAV {
		connectionCopy.CredentialKey = libraryID
		connectionCopy.AppKey = ""
		connectionCopy.WebDAVPassword = ""
	}

	cachedDB := filepath.Join(workingRoot, "openkara.db")
	provider := candidate.Provider
	remotePathDisplay := candidate.RemotePathDisplay
	if remotePathDisplay == "" {
		remotePathDisplay = computeRemotePathDisplay(candidate.Provider, locator, displayName)
	}
	library := model.RegisteredLibrary{
		Kind:              model.LibraryKindRemote,
		ID:                libraryID,
		DisplayName:       displayName,
		Provider:          &provider,
		AccountID:         accountID,
		RemoteRootLocator: locator,
		RemotePathDisplay: remotePathDisplay,
		ConnectionConfig:  &connectionCopy,
		CachedDBPath:      &cachedDB,
	}
	if err := s.config.Update(func(cfg *config.AppConfig) {
		replaced := false
		for i := range cfg.Libraries {
			if cfg.Libraries[i].ID == libraryID {
				cfg.Libraries[i] = library
				replaced = true
				break
			}
		}
		if !replaced {
			cfg.Libraries = append(cfg.Libraries, library)
		}
		cfg.ActiveLibraryID = &libraryID
	}); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if err := s.ensureRepositoryState(ctx, library); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	storage, err := s.providerFor(ctx, library)
	if err == nil {
		_ = storage.EnsureDir(ctx, "")
		marker, readErr := os.ReadFile(filepath.Join(workingRoot, ".openkara-library"))
		if readErr == nil {
			_, _ = storage.PutImmutable(ctx, ".openkara-library", marker)
		}
		// Existing repositories are opened; new repositories simply have no
		// manifest yet. A failed pull is not hidden because it means the remote
		// location cannot be trusted as a repository.
		if pull, pullErr := PullRemoteSnapshot(ctx, storage, workingRoot, cachedDB); pullErr != nil {
			return model.LibraryRegistrySnapshot{}, pullErr
		} else if pull.Changed {
			if err := s.recordPullSuccess(ctx, library, pull); err != nil {
				return model.LibraryRegistrySnapshot{}, err
			}
		}
	}
	return s.registrySnapshot(), nil
}

func (s *Service) registrySnapshot() model.LibraryRegistrySnapshot {
	cfg := s.config.Config()
	libraries := append([]model.RegisteredLibrary(nil), cfg.Libraries...)
	return model.LibraryRegistrySnapshot{ActiveLibraryID: cfg.ActiveLibraryID, Libraries: libraries}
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
		username, password := secret.Username, secret.Password
		root := library.RemoteRootLocator
		if root == "" && library.ConnectionConfig != nil {
			root = library.ConnectionConfig.ServerURL
		}
		return NewWebDAVProvider(root, username, password, s.httpClient)
	case model.RemoteProviderGoogleDrive:
		secret, err := loadOAuthSecret(s.creds, library.ID)
		if err != nil {
			return nil, err
		}
		clientID := ""
		if library.ConnectionConfig != nil {
			clientID = library.ConnectionConfig.OAuthClientID
		}
		clientID = firstNonempty(clientID, os.Getenv("OPENKARA_GOOGLE_DRIVE_CLIENT_ID"))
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
		appKey = firstNonempty(appKey, os.Getenv("OPENKARA_DROPBOX_APP_KEY"))
		manager := newOAuthTokenManager(s.creds, library.ID, appKey, secret.AppSecret, endpointEnv("OPENKARA_DROPBOX_TOKEN_URL", dropboxTokenURL), s.httpClient, secret)
		return NewDropboxProvider(library.RemoteRootLocator, manager, s.httpClient), nil
	default:
		return nil, fmt.Errorf("unsupported remote provider %q", *library.Provider)
	}
}

func (s *Service) ensureRepositoryState(ctx context.Context, library model.RegisteredLibrary) error {
	_, exists, err := s.control.GetRepositoryState(ctx, library.ID)
	if err != nil || exists {
		return err
	}
	repositoryID, err := repositoryIDForNewLibrary()
	if err != nil {
		return err
	}
	writerID, err := writerIDForInstallation(s.control, ctx, library.ID)
	if err != nil {
		return err
	}
	return s.control.UpsertRepositoryState(ctx, RepositoryStateRow{
		LibraryID:           library.ID,
		CommittedGeneration: 0,
		LocalBaseGeneration: 0,
		LocalState:          LocalStateClean,
		RepositoryID:        &repositoryID,
		WriterID:            &writerID,
	})
}

func payloadCovers(payload OperationPayload, row libraryOutboxRow) bool {
	if row.WholeRepository {
		return payload.WholeRepository
	}
	if payload.WholeRepository {
		return true
	}
	seen := make(map[string]bool, len(payload.SongIDs))
	for _, songID := range payload.SongIDs {
		seen[songID] = true
	}
	for _, songID := range row.SongIDs {
		if !seen[songID] {
			return false
		}
	}
	return true
}

// projectLibraryOutbox moves library-local mutation intents into the durable
// control plane, then removes them from the portable database. Projection uses
// the outbox operation id, so a crash can never duplicate the intended publish.
func (s *Service) projectLibraryOutbox(ctx context.Context, library model.RegisteredLibrary) error {
	_, database, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	rows, err := readLibraryOutbox(database)
	if err != nil {
		return err
	}
	for _, row := range rows {
		payload := OperationPayload{SongIDs: sortedStrings(row.SongIDs), WholeRepository: row.WholeRepository, Detail: stringPointerOrNil("Recovered from library outbox")}
		encoded, err := payload.JSON()
		if err != nil {
			return err
		}
		existing, exists, err := s.control.GetOperation(ctx, row.OperationID)
		if err != nil {
			return err
		}
		if exists {
			existingPayload, payloadErr := ParseOperationPayload(existing.PayloadJSON)
			if payloadErr == nil && payloadCovers(existingPayload, row) {
				if err := clearLibraryOutboxRows(database, []string{row.OperationID}); err != nil {
					return err
				}
				continue
			}
			if terminalOperationState(existing.State) {
				// A terminal operation that does not cover this intent must not
				// be reopened; keeping the library row is the fail-closed state.
				continue
			}
		}
		if !exists {
			expected := row.ExpectedGeneration
			operation := OperationRow{
				OperationID:        row.OperationID,
				LibraryID:          library.ID,
				Kind:               model.RemoteOperationPublish,
				State:              model.RemoteOperationPrepared,
				ExpectedGeneration: expected,
				PayloadJSON:        encoded,
				CreatedAtMS:        row.CreatedAtMS,
			}
			if err := s.control.CreateOperation(ctx, operation); err != nil {
				return err
			}
		}
		if err := clearLibraryOutboxRows(database, []string{row.OperationID}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) operationLibrary(libraryID string) (model.RegisteredLibrary, error) {
	cfg := s.config.Config()
	for _, library := range cfg.Libraries {
		if library.ID == libraryID {
			return library, nil
		}
	}
	return model.RegisteredLibrary{}, fmt.Errorf("remote library %q is not registered", libraryID)
}

func (s *Service) executeOperation(ctx context.Context, operation OperationRow) error {
	switch operation.Kind {
	case model.RemoteOperationPublish:
		return s.executePublishOperation(ctx, operation)
	case model.RemoteOperationPull:
		return s.executePullOperation(ctx, operation)
	default:
		operation.State = model.RemoteOperationFailed
		err := fmt.Errorf("remote operation kind %s is not executable by the sync engine", operation.Kind)
		payload, _ := ParseOperationPayload(operation.PayloadJSON)
		_, _ = s.executor.transition(ctx, operation, operation.State, payload, err)
		return err
	}
}

func protocolStepForPublishStep(step PublishStep) (string, uint8, string) {
	switch step {
	case PublishStepReadManifest:
		return "prepared", 5, "Reading remote manifest"
	case PublishStepUploadAssets:
		return "assets_done", 15, "Verifying remote assets"
	case PublishStepPrepareSnapshot:
		return "candidate_ready", 50, "Preparing candidate database"
	case PublishStepRebase:
		return "candidate_ready", 60, "Rebasing onto the newer remote version"
	case PublishStepUploadSnapshot:
		return "candidate_uploaded", 70, "Uploading database snapshot"
	case PublishStepCommitManifest:
		return "candidate_uploaded", 85, "Committing repository manifest"
	case PublishStepVerifyManifest:
		return "candidate_uploaded", 90, "Verifying manifest"
	default:
		return "prepared", 0, "Preparing publish"
	}
}

func conflictRecordToModel(record ConflictRecord, operationID string) model.RemoteConflict {
	songs := make([]model.RemoteConflictSong, 0, len(record.Songs))
	for _, song := range record.Songs {
		songs = append(songs, model.RemoteConflictSong{SongID: song.SongID, Title: song.Title, Artist: song.Artist})
	}
	return model.RemoteConflict{OperationID: operationID, RemoteGeneration: record.RemoteGeneration, Songs: songs, WholeRepository: record.WholeRepository}
}

func conflictFromCore(operationID string, conflict *PrePublishConflict) ConflictRecord {
	songs := make([]ConflictSongRecord, 0, len(conflict.Songs))
	for _, song := range conflict.Songs {
		songs = append(songs, ConflictSongRecord{SongID: song.SongID, Title: song.Title, Artist: song.Artist})
	}
	return ConflictRecord{RemoteGeneration: conflict.RemoteGeneration, Songs: songs, WholeRepository: conflict.WholeRepository}
}

func approvedFromRecord(record *ConflictRecord) *ApprovedConflict {
	if record == nil {
		return nil
	}
	songIDs := make([]string, 0, len(record.Songs))
	for _, song := range record.Songs {
		songIDs = append(songIDs, song.SongID)
	}
	return &ApprovedConflict{RemoteGeneration: record.RemoteGeneration, SongIDs: songIDs, WholeRepository: record.WholeRepository}
}

func assetsFingerprint(workingRoot, database string, songIDs []string) (*string, error) {
	paths, err := referencedAssetPaths(database, songIDs)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	for _, relativePath := range paths {
		info, err := os.Stat(filepath.Join(workingRoot, filepath.FromSlash(relativePath)))
		if err != nil {
			continue
		}
		_, _ = fmt.Fprintf(h, "%s:%d\n", relativePath, info.Size())
	}
	encoded := hex.EncodeToString(h.Sum(nil))
	return &encoded, nil
}

func (s *Service) executePublishOperation(ctx context.Context, operation OperationRow) error {
	library, err := s.operationLibrary(operation.LibraryID)
	if err != nil {
		return err
	}
	workingRoot, database, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	provider, err := s.providerFor(ctx, library)
	if err != nil {
		return err
	}
	if err := s.ensureRepositoryState(ctx, library); err != nil {
		return err
	}
	state, _, err := s.control.GetRepositoryState(ctx, operation.LibraryID)
	if err != nil {
		return err
	}
	payload, err := ParseOperationPayload(operation.PayloadJSON)
	if err != nil {
		return fmt.Errorf("publish operation %s has invalid payload JSON: %w", operation.OperationID, err)
	}
	expected := state.LocalBaseGeneration
	if operation.ExpectedGeneration != nil {
		expected = *operation.ExpectedGeneration
	}
	if operation.State != model.RemoteOperationRunning {
		operation.State = model.RemoteOperationRunning
	}
	operation.ExpectedGeneration = &expected
	state.LocalState = LocalStatePublishing
	state.ActiveOperationID = &operation.OperationID
	if err := s.control.UpsertRepositoryState(ctx, state); err != nil {
		return err
	}
	payload.Percent = 1
	operation, err = s.executor.transition(ctx, operation, model.RemoteOperationRunning, payload, nil)
	if err != nil {
		return err
	}
	s.executor.emitStatuses(payload, library.ID, model.UploadRunning, 1, payload.Detail, nil)
	policy := ConflictPolicy{KeepLocal: approvedFromRecord(payload.KeepLocalApproval)}
	request := PublishRequest{
		RepositoryID:       stringValue(state.RepositoryID),
		WriterID:           stringValue(state.WriterID),
		OperationID:        operation.OperationID,
		ExpectedGeneration: expected,
		ExpectedBaseSHA256: state.LocalBaseSHA256,
		Changes:            ChangeSet{SongIDs: append([]string(nil), payload.SongIDs...), WholeRepository: payload.WholeRepository},
		ConflictPolicy:     policy,
	}
	if request.RepositoryID == "" || request.WriterID == "" {
		if err := s.ensureRepositoryState(ctx, library); err != nil {
			return err
		}
		state, _, _ = s.control.GetRepositoryState(ctx, operation.LibraryID)
		request.RepositoryID = stringValue(state.RepositoryID)
		request.WriterID = stringValue(state.WriterID)
	}
	step := func(step PublishStep) {
		protocol, percent, detail := protocolStepForPublishStep(step)
		payload.ProtocolStep = &protocol
		payload.Percent = percent
		payload.Detail = &detail
		state := model.RemoteOperationRunning
		if step == PublishStepCommitManifest {
			state = model.RemoteOperationCommitting
		} else if step == PublishStepVerifyManifest {
			state = model.RemoteOperationVerifying
		}
		if updated, err := s.executor.transition(ctx, operation, state, payload, nil); err == nil {
			operation = updated
		}
		s.executor.emitStatuses(payload, library.ID, model.UploadRunning, percent, payload.Detail, nil)
	}
	outcome, publishErr := PublishChanges(ctx, provider, workingRoot, database, request, step)
	if publishErr != nil {
		return s.recordOperationFailure(ctx, operation, payload, library.ID, publishErr)
	}
	if outcome.Kind == PublishConflicted {
		record := conflictFromCore(operation.OperationID, outcome.Conflict)
		payload.PrePublishConflict = &record
		payload.KeepLocalApproval = nil
		payload.Percent = 0
		operation.TargetGeneration = nil
		if _, err := s.executor.transition(ctx, operation, model.RemoteOperationConflicted, payload, nil); err != nil {
			return err
		}
		state.LocalState = LocalStateConflicted
		state.ActiveOperationID = &operation.OperationID
		if err := s.control.UpsertRepositoryState(ctx, state); err != nil {
			return err
		}
		modelConflict := conflictRecordToModel(record, operation.OperationID)
		s.executor.emitConflict(modelConflict)
		if diagnostics, err := s.Diagnostics(ctx); err == nil {
			s.executor.emitDiagnostics(diagnostics)
		}
		return fmt.Errorf("%w: pre-publish conflict at remote generation %d", ErrConflict, record.RemoteGeneration)
	}
	if outcome.Snapshot == nil {
		return s.recordOperationFailure(ctx, operation, payload, library.ID, fmt.Errorf("%w: publish ended without a committed snapshot", ErrIntegrity))
	}
	return s.completePublication(ctx, operation, payload, *outcome.Snapshot)
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func (s *Service) completePublication(ctx context.Context, operation OperationRow, payload OperationPayload, snapshot CommittedSnapshot) error {
	library, err := s.operationLibrary(operation.LibraryID)
	if err != nil {
		return err
	}
	state, exists, err := s.control.GetRepositoryState(ctx, operation.LibraryID)
	if err != nil {
		return err
	}
	if !exists {
		if err := s.ensureRepositoryState(ctx, library); err != nil {
			return err
		}
		state, _, err = s.control.GetRepositoryState(ctx, operation.LibraryID)
		if err != nil {
			return err
		}
	}
	now := time.Now().UnixMilli()
	state.CommittedGeneration = snapshot.Generation
	state.CommittedManifestRevision = snapshot.ManifestRevision
	state.LocalBaseGeneration = snapshot.Generation
	state.LocalDBDigest = &snapshot.DatabaseSHA256
	state.LocalBaseSHA256 = &snapshot.DatabaseSHA256
	state.LocalState = LocalStateClean
	state.ActiveOperationID = nil
	state.LastSuccessAtMS = &now
	state.LastErrorCode = nil
	if err := s.control.UpsertRepositoryState(ctx, state); err != nil {
		return err
	}
	payload.Percent = 100
	payload.PrePublishConflict = nil
	payload.CandidateRelativePath = &snapshot.DatabasePath
	payload.CandidateSize = &snapshot.DatabaseSizeBytes
	payload.CandidateSHA256 = &snapshot.DatabaseSHA256
	detail := fmt.Sprintf("committed generation %d", snapshot.Generation)
	payload.Detail = &detail
	operation.TargetGeneration = &snapshot.Generation
	operation.CandidateDBDigest = &snapshot.DatabaseSHA256
	if _, err := s.executor.transition(ctx, operation, model.RemoteOperationCompleted, payload, nil); err != nil {
		return err
	}
	if snapshot.ManifestRevision != nil {
		revision := *snapshot.ManifestRevision
		_ = s.config.Update(func(cfg *config.AppConfig) {
			for i := range cfg.Libraries {
				if cfg.Libraries[i].ID == library.ID {
					cfg.Libraries[i].RemoteRevision = &revision
				}
			}
		})
	}
	s.executor.emitStatuses(payload, library.ID, model.UploadCompleted, 100, payload.Detail, nil)
	if diagnostics, err := s.Diagnostics(ctx); err == nil {
		s.executor.emitDiagnostics(diagnostics)
	}
	return nil
}

func (s *Service) recordOperationFailure(ctx context.Context, operation OperationRow, payload OperationPayload, libraryID string, operationErr error) error {
	retryable := errors.Is(operationErr, ErrRemoteContention) || errors.Is(operationErr, context.DeadlineExceeded) || (!errors.Is(operationErr, ErrIntegrity) && !errors.Is(operationErr, ErrAuthRequired) && !errors.Is(operationErr, ErrConflict) && !errors.Is(operationErr, ErrUnmergeable))
	state := model.RemoteOperationFailed
	if retryable && !errors.Is(operationErr, context.Canceled) {
		state = model.RemoteOperationRetryWait
		next := time.Now().Add(30 * time.Second).UnixMilli()
		operation.NextAttemptAtMS = &next
	}
	operation.AttemptCount++
	if _, err := s.executor.transition(ctx, operation, state, payload, operationErr); err != nil {
		return err
	}
	if repo, exists, err := s.control.GetRepositoryState(ctx, libraryID); err == nil && exists {
		code, _ := operationErrorFields(operationErr)
		repo.LastErrorCode = code
		if errors.Is(operationErr, ErrAuthRequired) {
			repo.LocalState = LocalStateReauthRequired
		} else if repo.LocalState == LocalStatePublishing {
			repo.LocalState = LocalStateDirty
		}
		_ = s.control.UpsertRepositoryState(ctx, repo)
	}
	s.executor.emitStatuses(payload, libraryID, model.UploadFailed, payload.Percent, payload.Detail, operationErr)
	if diagnostics, err := s.Diagnostics(ctx); err == nil {
		s.executor.emitDiagnostics(diagnostics)
	}
	return operationErr
}

func (s *Service) executePullOperation(ctx context.Context, operation OperationRow) error {
	library, err := s.operationLibrary(operation.LibraryID)
	if err != nil {
		return err
	}
	provider, err := s.providerFor(ctx, library)
	if err != nil {
		return err
	}
	workingRoot, database, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	payload, _ := ParseOperationPayload(operation.PayloadJSON)
	operation, err = s.executor.transition(ctx, operation, model.RemoteOperationRunning, payload, nil)
	if err != nil {
		return err
	}
	result, err := PullRemoteSnapshot(ctx, provider, workingRoot, database)
	if err != nil {
		return s.recordOperationFailure(ctx, operation, payload, library.ID, err)
	}
	if err := s.recordPullSuccess(ctx, library, result); err != nil {
		return err
	}
	payload.Percent = 100
	detail := "remote snapshot installed"
	if !result.Changed {
		detail = "remote snapshot already current"
	}
	payload.Detail = &detail
	if _, err := s.executor.transition(ctx, operation, model.RemoteOperationCompleted, payload, nil); err != nil {
		return err
	}
	return nil
}

func (s *Service) recordPullSuccess(ctx context.Context, library model.RegisteredLibrary, result PullResult) error {
	if !result.Changed {
		return nil
	}
	if err := s.ensureRepositoryState(ctx, library); err != nil {
		return err
	}
	state, _, err := s.control.GetRepositoryState(ctx, library.ID)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	state.CommittedGeneration = result.Generation
	state.CommittedManifestRevision = result.ManifestRevision
	state.LocalBaseGeneration = result.Generation
	state.LocalDBDigest = &result.DatabaseSHA256
	state.LocalBaseSHA256 = &result.DatabaseSHA256
	state.LocalState = LocalStateClean
	state.ActiveOperationID = nil
	state.LastSuccessAtMS = &now
	state.LastErrorCode = nil
	if result.Manifest != nil {
		state.RepositoryID = &result.Manifest.RepositoryID
	}
	if err := s.control.UpsertRepositoryState(ctx, state); err != nil {
		return err
	}
	if result.ManifestRevision != nil {
		revision := *result.ManifestRevision
		_ = s.config.Update(func(cfg *config.AppConfig) {
			for i := range cfg.Libraries {
				if cfg.Libraries[i].ID == library.ID {
					cfg.Libraries[i].RemoteRevision = &revision
				}
			}
		})
	}
	return nil
}

func (s *Service) pullIfNeeded(ctx context.Context, library model.RegisteredLibrary, force bool) error {
	provider, err := s.providerFor(ctx, library)
	if err != nil {
		return err
	}
	state, exists, err := s.control.GetRepositoryState(ctx, library.ID)
	if err != nil {
		return err
	}
	if exists && !force && (state.LocalState == LocalStateDirty || state.LocalState == LocalStatePublishing || state.LocalState == LocalStateConflicted) {
		return nil
	}
	probe, err := readManifest(ctx, provider)
	if err != nil {
		return err
	}
	if exists && probe.Manifest != nil && probe.Manifest.Generation < state.LocalBaseGeneration {
		return prePublishTimeTravelError(state.LocalBaseGeneration, probe.Manifest.Generation)
	}
	if exists && probe.Manifest != nil && probe.Manifest.Generation == state.LocalBaseGeneration && probe.Manifest.DatabaseSHA256 == stringValue(state.LocalBaseSHA256) {
		return nil
	}
	operationID, err := randomToken(12)
	if err != nil {
		return err
	}
	payload := OperationPayload{WholeRepository: true, Detail: stringPointerOrNil("pull remote revision")}
	encoded, err := payload.JSON()
	if err != nil {
		return err
	}
	operation := OperationRow{
		OperationID: "pull-" + operationID,
		LibraryID:   library.ID,
		Kind:        model.RemoteOperationPull,
		State:       model.RemoteOperationPrepared,
		PayloadJSON: encoded,
	}
	if probe.Manifest != nil {
		operation.TargetGeneration = &probe.Manifest.Generation
	}
	if err := s.control.CreateOperation(ctx, operation); err != nil {
		return err
	}
	return s.executePullOperation(ctx, operation)
}

// Sync projects any machine-local library outbox rows, replays pending
// durable operations, publishes local intent before pulling, then refreshes
// the remote revision when the working copy is clean.
func (s *Service) Sync(ctx context.Context) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return nil
	}
	workingRoot, _, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	if err := initializeRemoteLibraryRoot(workingRoot); err != nil {
		return err
	}
	if err := s.ensureRepositoryState(ctx, library); err != nil {
		return err
	}
	if err := s.projectLibraryOutbox(ctx, library); err != nil {
		return err
	}
	if err := ResumePendingOperations(ctx, s.control, s.executeOperation); err != nil {
		return err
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
	operationID, err := randomToken(12)
	if err != nil {
		return err
	}
	payload := OperationPayload{SongIDs: []string{songID}, Detail: stringPointerOrNil("upload song")}
	encoded, err := payload.JSON()
	if err != nil {
		return err
	}
	state, exists, err := s.control.GetRepositoryState(ctx, library.ID)
	if err != nil {
		return err
	}
	var expected *int64
	if exists {
		value := state.LocalBaseGeneration
		expected = &value
	}
	operation := OperationRow{
		OperationID:        "publish-" + operationID,
		LibraryID:          library.ID,
		Kind:               model.RemoteOperationPublish,
		State:              model.RemoteOperationPending,
		ExpectedGeneration: expected,
		PayloadJSON:        encoded,
	}
	if err := s.control.CreateOperation(ctx, operation); err != nil {
		return err
	}
	return s.executePublishOperation(ctx, operation)
}

func (s *Service) DeleteRemoteSong(ctx context.Context, songID string) error {
	// Deletion is a publication of the already-mutated working snapshot scoped
	// to the deleted song group. The object itself is immutable and remains
	// available to older generations until GC.
	return s.UploadSong(ctx, songID)
}

func (s *Service) Diagnostics(ctx context.Context) (model.RemoteDiagnostics, error) {
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return model.RemoteDiagnostics{HasActiveRemote: false, LocalState: ""}, nil
	}
	if err := s.ensureRepositoryState(ctx, library); err != nil {
		return model.RemoteDiagnostics{}, err
	}
	state, _, err := s.control.GetRepositoryState(ctx, library.ID)
	if err != nil {
		return model.RemoteDiagnostics{}, err
	}
	operations, err := s.control.ListOperations(ctx, library.ID, 20)
	if err != nil {
		return model.RemoteDiagnostics{}, err
	}
	recent := make([]model.RemoteOperation, 0, len(operations))
	var conflict *model.RemoteConflict
	for _, operation := range operations {
		recent = append(recent, operationToModel(operation))
		if conflict == nil && operation.State == model.RemoteOperationConflicted {
			payload, err := ParseOperationPayload(operation.PayloadJSON)
			if err == nil && payload.PrePublishConflict != nil {
				modelConflict := conflictRecordToModel(*payload.PrePublishConflict, operation.OperationID)
				conflict = &modelConflict
			}
		}
	}
	_, database, err := workingRootForLibrary(library)
	var digest *string
	if err == nil {
		if value, digestErr := databaseDigest(database); digestErr == nil {
			digest = &value
		}
	}
	return model.RemoteDiagnostics{
		HasActiveRemote:     true,
		RepositoryID:        state.RepositoryID,
		WriterID:            state.WriterID,
		CommittedGeneration: state.CommittedGeneration,
		LocalBaseGeneration: state.LocalBaseGeneration,
		LocalState:          string(state.LocalState),
		LocalDBDigest:       digest,
		ActiveOperationID:   state.ActiveOperationID,
		LastSuccessAtMS:     state.LastSuccessAtMS,
		LastErrorCode:       state.LastErrorCode,
		RecentOperations:    recent,
		Conflict:            conflict,
	}, nil
}

func (s *Service) ResolveConflict(ctx context.Context, operationID string, resolution model.RemoteConflictResolution, songIDs []string) error {
	operation, exists, err := s.control.GetOperation(ctx, operationID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("remote operation %q was not found", operationID)
	}
	if operation.State != model.RemoteOperationConflicted {
		return errors.New("remote operation is not conflicted")
	}
	payload, err := ParseOperationPayload(operation.PayloadJSON)
	if err != nil {
		return err
	}
	if payload.PrePublishConflict == nil {
		return errors.New("conflicted operation has no pre-publish conflict record")
	}
	conflict := payload.PrePublishConflict
	switch resolution {
	case model.RemoteConflictKeepLocal:
		approvedSongs := songIDs
		if len(approvedSongs) == 0 {
			for _, song := range conflict.Songs {
				approvedSongs = append(approvedSongs, song.SongID)
			}
		}
		allowed := make(map[string]bool)
		for _, song := range conflict.Songs {
			allowed[song.SongID] = true
		}
		for _, songID := range approvedSongs {
			if !conflict.WholeRepository && !allowed[songID] {
				return fmt.Errorf("song %q is outside the recorded conflict approval", songID)
			}
		}
		records := make([]ConflictSongRecord, 0, len(approvedSongs))
		for _, songID := range approvedSongs {
			record := ConflictSongRecord{SongID: songID}
			for _, song := range conflict.Songs {
				if song.SongID == songID {
					record = song
				}
			}
			records = append(records, record)
		}
		payload.KeepLocalApproval = &ConflictRecord{RemoteGeneration: conflict.RemoteGeneration, Songs: records, WholeRepository: conflict.WholeRepository && len(songIDs) == 0}
		payload.PrePublishConflict = nil
		updated, err := s.executor.transition(ctx, operation, model.RemoteOperationPending, payload, nil)
		if err != nil {
			return err
		}
		return s.executePublishOperation(ctx, updated)
	case model.RemoteConflictUseRemote:
		library, err := s.operationLibrary(operation.LibraryID)
		if err != nil {
			return err
		}
		provider, err := s.providerFor(ctx, library)
		if err != nil {
			return err
		}
		workingRoot, database, err := workingRootForLibrary(library)
		if err != nil {
			return err
		}
		result, err := PullRemoteSnapshot(ctx, provider, workingRoot, database)
		if err != nil {
			return err
		}
		if err := s.recordPullSuccess(ctx, library, result); err != nil {
			return err
		}
		payload.PrePublishConflict = nil
		payload.KeepLocalApproval = nil
		if _, err := s.executor.transition(ctx, operation, model.RemoteOperationCancelled, payload, nil); err != nil {
			return err
		}
		return nil
	default:
		return fmt.Errorf("unknown remote conflict resolution %q", resolution)
	}
}

func webdavConfigPassword(config model.RemoteConnectionConfig) string {
	if config.WebDAVPassword != "" {
		return config.WebDAVPassword
	}
	return config.AppKey
}

func (s *Service) migrateWebDAVSecrets() {
	cfg := s.config.Config()
	needsUpdate := false
	for _, library := range cfg.Libraries {
		connection := library.ConnectionConfig
		if connection == nil || library.Provider == nil || *library.Provider != model.RemoteProviderWebDAV {
			continue
		}
		password := webdavConfigPassword(*connection)
		if password != "" {
			credentialKey := connection.CredentialKey
			if credentialKey == "" {
				credentialKey = library.ID
			}
			// Best-effort migration: even if the platform store is unavailable the
			// config scrub below still prevents plaintext persistence.
			_ = saveWebDAVSecret(s.creds, credentialKey, connection.OAuthClientID, password)
		}
		if password != "" || connection.CredentialKey == "" {
			needsUpdate = true
		}
	}
	if !needsUpdate {
		return
	}
	_ = s.config.Update(func(cfg *config.AppConfig) {
		for i := range cfg.Libraries {
			library := &cfg.Libraries[i]
			connection := library.ConnectionConfig
			if connection == nil || library.Provider == nil || *library.Provider != model.RemoteProviderWebDAV {
				continue
			}
			copy := *connection
			if copy.CredentialKey == "" {
				copy.CredentialKey = library.ID
			}
			copy.AppKey = ""
			copy.WebDAVPassword = ""
			library.ConnectionConfig = &copy
		}
	})
}

func (s *Service) IsPinned(ctx context.Context, songHash string) bool {
	library, ok := s.activeRemoteLibrary()
	if !ok || songHash == "" {
		return false
	}
	_, database, err := workingRootForLibrary(library)
	if err != nil {
		return false
	}
	required, err := referencedAssetPaths(database, []string{songHash})
	if err != nil || len(required) == 0 {
		return false
	}
	songs, paths, err := s.control.ListCachePins(ctx, library.ID)
	if err != nil {
		return false
	}
	pinned := make(map[string]bool)
	for i, song := range songs {
		if song == songHash && i < len(paths) {
			pinned[paths[i]] = true
		}
	}
	for _, path := range required {
		if !pinned[path] {
			return false
		}
	}
	return true
}

func (s *Service) CacheStats(ctx context.Context) (model.RemoteCacheStats, error) {
	return s.cache.Stats(ctx)
}

func (s *Service) SetCacheLimit(ctx context.Context, bytes uint64) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	s.cache.SetLimit(bytes)
	return s.config.Update(func(cfg *config.AppConfig) {
		cfg.RemoteCacheBytesLimit = &bytes
	})
}

func (s *Service) ClearCache(ctx context.Context) error {
	return s.cache.Clear(ctx)
}

// PinSong marks every asset referenced by a song as protected offline media
// and downloads missing bytes through the cache.
func (s *Service) PinSong(ctx context.Context, songID string) error {
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return errors.New("the active library is not a remote repository")
	}
	provider, err := s.providerFor(ctx, library)
	if err != nil {
		return err
	}
	_, database, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	paths, err := referencedAssetPaths(database, []string{songID})
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("song %q has no remote assets", songID)
	}
	pinnedSongs, pinnedPaths, _ := s.control.ListCachePins(ctx, library.ID)
	preexisting := make(map[string]bool)
	for i, song := range pinnedSongs {
		if song == songID && i < len(pinnedPaths) {
			preexisting[pinnedPaths[i]] = true
		}
	}
	completed := make([]string, 0, len(paths))
	unpinPartial := func() {
		for _, path := range completed {
			_ = s.cache.Unpin(context.Background(), library.ID, songID, path)
		}
	}
	for _, path := range paths {
		if err := s.cache.Pin(ctx, library.ID, songID, path); err != nil {
			unpinPartial()
			return err
		}
		if !preexisting[path] {
			completed = append(completed, path)
		}
		meta, err := statRemoteObject(ctx, provider, path)
		if err != nil {
			unpinPartial()
			return err
		}
		for offset := uint64(0); offset < meta.Size; {
			length := uint64(SnapshotDownloadChunk)
			if meta.Size-offset < length {
				length = meta.Size - offset
			}
			if _, err := s.cache.Read(ctx, provider, library.ID, path, meta.Revision, meta.Size, offset, length); err != nil {
				unpinPartial()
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
	_, database, err := workingRootForLibrary(library)
	if err != nil {
		return err
	}
	paths, err := referencedAssetPaths(database, []string{songID})
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := s.cache.Unpin(ctx, library.ID, songID, path); err != nil {
			return err
		}
	}
	return nil
}

// OpenRangeReaderPath returns a seekable range reader for a repository object.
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

// OpenRangeReader returns a seekable reader for the primary media asset of a
// song in the active remote repository.
func (s *Service) OpenRangeReader(ctx context.Context, songHash string) (io.ReadSeekCloser, int64, error) {
	library, ok := s.activeRemoteLibrary()
	if !ok {
		return nil, 0, errors.New("the active library is not a remote repository")
	}
	_, database, err := workingRootForLibrary(library)
	if err != nil {
		return nil, 0, err
	}
	paths, err := referencedAssetPaths(database, []string{songHash})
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

// RecoverOperations performs startup reconciliation and then replays pending
// durable operations. NewService deliberately does not perform network replay;
// applications call this at the point startup recovery is allowed to use the
// network.
func (s *Service) RecoverOperations(ctx context.Context) error {
	hooks := RecoveryHooks{
		ProviderForOperation: func(ctx context.Context, operation OperationRow) (StorageProvider, error) {
			library, err := s.operationLibrary(operation.LibraryID)
			if err != nil {
				return nil, err
			}
			return s.providerFor(ctx, library)
		},
		CompletePublication: func(ctx context.Context, operation OperationRow, snapshot CommittedSnapshot) error {
			payload, err := ParseOperationPayload(operation.PayloadJSON)
			if err != nil {
				return err
			}
			library, err := s.operationLibrary(operation.LibraryID)
			if err != nil {
				return err
			}
			workingRoot, _, err := workingRootForLibrary(library)
			if err != nil {
				return err
			}
			basePath := filepath.Join(workingRoot, ".openkara", "base", fmt.Sprintf("%d.sqlite", snapshot.Generation))
			if _, err := os.Stat(basePath); errors.Is(err, os.ErrNotExist) {
				provider, providerErr := s.providerFor(ctx, library)
				if providerErr != nil {
					return providerErr
				}
				if err := downloadObjectAtomic(ctx, provider, snapshot.DatabasePath, basePath, snapshot.DatabaseSizeBytes, snapshot.DatabaseSHA256); err != nil {
					return err
				}
			}
			return s.completePublication(ctx, operation, payload, snapshot)
		},
	}
	if err := ReconcileStartupOperations(ctx, s.control, hooks); err != nil {
		return err
	}
	return ResumePendingOperations(ctx, s.control, s.executeOperation)
}
