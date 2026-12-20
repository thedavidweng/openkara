package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	librarypkg "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

func (s *Service) BeginAuth(ctx context.Context, provider model.RemoteProvider, cfg model.RemoteConnectionConfig) (model.RemoteAuthStart, error) {
	var session *authSession
	var err error
	switch provider {
	case model.RemoteProviderGoogleDrive, model.RemoteProviderDropbox:
		spec := oauthProviders[provider]
		configuredID := cfg.OAuthClientID
		if provider == model.RemoteProviderDropbox {
			configuredID = cfg.AppKey
		}
		clientID, clientSecret, resolveErr := resolveOAuthCredentials(provider, spec, configuredID)
		if resolveErr != nil {
			return model.RemoteAuthStart{}, resolveErr
		}
		session, err = startLoopbackOAuthSession(ctx, provider, spec, clientID, clientSecret, s.client)
	case model.RemoteProviderWebDAV:
		probe, err := NewWebDAVProvider(cfg.ServerURL, cfg.CredentialKey, cfg.WebDAVPassword, s.client)
		if err != nil {
			return model.RemoteAuthStart{}, err
		}
		if err := probe.TestConnection(ctx); err != nil {
			return model.RemoteAuthStart{}, err
		}
		id, _ := randomToken(8)
		session = &authSession{sessionID: "webdav-" + id, provider: provider, state: model.RemoteAuthReady, accountID: cfg.CredentialKey}
	default:
		return model.RemoteAuthStart{}, fmt.Errorf("unsupported provider %q", provider)
	}
	if err != nil {
		return model.RemoteAuthStart{}, err
	}
	s.mu.Lock()
	s.sessions[session.sessionID] = session
	s.mu.Unlock()
	out := model.RemoteAuthStart{SessionID: session.sessionID, Provider: provider}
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
	if _, err := librarypkg.OpenRoot(root); err != nil {
		if _, err := librarypkg.CreateRoot(root); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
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
	if candidate.Provider == model.RemoteProviderWebDAV {
		if err := ensureWebDAVRemoteRoot(ctx, connection.ServerURL, candidate.RemoteRootLocator, connection.CredentialKey, connection.WebDAVPassword, s.client); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	if err := upsertActiveLibrary(s.cfg, lib); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	// Persist the just-completed sign-in under the registered library id.
	s.persistSessionCredentials(id, candidate.Provider, connection)
	if err := s.initializeLibrary(ctx, lib, dbPath); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	return model.LibraryRegistrySnapshot{ActiveLibraryID: &id, Libraries: s.cfg.Config().Libraries}, nil
}

func (s *Service) readySession(provider model.RemoteProvider) *authSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, session := range s.sessions {
		if session.provider == provider && session.state == model.RemoteAuthReady {
			return session
		}
	}
	return nil
}

func (s *Service) authenticatedStore(provider model.RemoteProvider, cfg model.RemoteConnectionConfig, root string) (Store, string, *authSession, error) {
	if provider == model.RemoteProviderWebDAV {
		rootURL, err := JoinWebDAVRootURL(cfg.ServerURL, root)
		if err != nil {
			return nil, "", nil, err
		}
		store, err := NewWebDAVProvider(rootURL, cfg.CredentialKey, cfg.WebDAVPassword, s.client)
		return store, cfg.CredentialKey, nil, err
	}
	session := s.readySession(provider)
	if session == nil {
		return nil, "", nil, errors.New("sign in first")
	}
	tokens := staticTokenProvider(session.accessToken)
	if provider == model.RemoteProviderGoogleDrive {
		return NewGoogleDriveProvider(root, tokens, s.client), session.accountID, session, nil
	}
	if provider == model.RemoteProviderDropbox {
		return NewDropboxProvider(root, tokens, s.client), session.accountID, session, nil
	}
	return nil, "", nil, fmt.Errorf("unsupported provider %q", provider)
}

// ReauthorizationNeeded reports whether a Google Drive library credential is
// known to lack the full-folder access current sync operations require.
func (s *Service) ReauthorizationNeeded(libraryID string) bool {
	lib := s.findLibrary(libraryID)
	if lib == nil || lib.Provider == nil || *lib.Provider != model.RemoteProviderGoogleDrive {
		return false
	}
	secret, err := loadOAuthSecret(s.creds, libraryID)
	return err == nil && googleDriveSecretNeedsReauthorization(secret)
}

// ReauthorizeRemoteLibrary replaces the credentials of an existing remote
// repository without changing its account or location.
func (s *Service) ReauthorizeRemoteLibrary(ctx context.Context, libraryID string, candidate model.RemoteLibraryCandidate, connection model.RemoteConnectionConfig) (model.LibraryRegistrySnapshot, error) {
	var current *model.RegisteredLibrary
	for _, lib := range s.cfg.Config().Libraries {
		if lib.ID == libraryID {
			copy := lib
			current = &copy
		}
	}
	if current == nil || current.Kind != model.LibraryKindRemote || current.Provider == nil {
		return model.LibraryRegistrySnapshot{}, errors.New("remote library not found")
	}
	if candidate.Provider != *current.Provider || candidate.RemoteRootLocator != current.RemoteRootLocator {
		return model.LibraryRegistrySnapshot{}, errors.New("remote repository location changed; confirm relocation before replacing the saved location")
	}
	store, account, session, err := s.authenticatedStore(candidate.Provider, connection, candidate.RemoteRootLocator)
	if err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if candidate.Provider != model.RemoteProviderWebDAV && current.AccountID != "" && account != current.AccountID {
		return model.LibraryRegistrySnapshot{}, errors.New("remote authorization used a different account")
	}
	if _, _, err := store.Stat(ctx, snapshotObject); err != nil && !errors.Is(err, ErrChoiceNeeded) {
		return model.LibraryRegistrySnapshot{}, err
	}
	// Retire the old runtime before replacing its state or credentials; an
	// in-flight refresh must finish first, and late work on it must not restore
	// object choices made under the old grant.
	s.retireRuntime(libraryID)
	if candidate.Provider == model.RemoteProviderWebDAV {
		if err := saveWebDAVSecret(s.creds, libraryID, connection.CredentialKey, connection.WebDAVPassword); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	} else if session != nil {
		if err := saveOAuthSecret(s.creds, libraryID, oauthSecret{AccessToken: session.accessToken, RefreshToken: session.refreshToken, AccessTokenExpiresAtMS: session.expiresTokenMS, Scope: session.scope}); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	connection.WebDAVPassword = ""
	if err := s.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID == libraryID {
				c.Libraries[i].AccountID = account
				c.Libraries[i].ConnectionConfig = &connection
			}
		}
	}); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	// A background sync could have recreated a runtime with the old credentials
	// while the registration update was in flight. Retire that runtime too.
	s.retireRuntime(libraryID)
	// Copies remembered under the old grant were picked without seeing the
	// whole folder, so the new grant chooses again. Clear them only after the
	// second retirement so a runtime recreated in the registration window cannot
	// repopulate them afterwards.
	state := loadState(s.statePath(libraryID))
	state.ObjectIDs = nil
	if err := saveState(s.statePath(libraryID), state); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	return model.LibraryRegistrySnapshot{ActiveLibraryID: s.cfg.Config().ActiveLibraryID, Libraries: s.cfg.Config().Libraries}, nil
}

func (s *Service) CreateRemoteLibrary(ctx context.Context, provider model.RemoteProvider, cfg model.RemoteConnectionConfig, displayName string) (model.RemoteLibraryCandidate, error) {
	if err := ctx.Err(); err != nil {
		return model.RemoteLibraryCandidate{}, err
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		return model.RemoteLibraryCandidate{}, errors.New("remote library name is empty")
	}
	account := cfg.CredentialKey
	if provider != model.RemoteProviderWebDAV {
		account = ""
		for _, session := range s.sessions {
			if session.provider == provider && session.state == model.RemoteAuthReady {
				account = session.accountID
				break
			}
		}
		if account == "" {
			return model.RemoteLibraryCandidate{}, errors.New("sign in first")
		}
	}
	locator := slugify(displayName)
	return model.RemoteLibraryCandidate{Provider: provider, RemoteRootLocator: locator, RemotePathDisplay: locator, DisplayName: displayName, AccountID: &account}, nil
}

// RemoveRemoteLibrary unregisters a cloud library and deletes its app-managed
// working copy, sync state, and stored credential. It deliberately does not
// delete the remote repository objects; destructive cloud deletion needs a
// provider-level recursive delete operation that the snapshot Store boundary
// does not expose.
func (s *Service) persistSessionCredentials(libraryID string, provider model.RemoteProvider, connection model.RemoteConnectionConfig) {
	if provider == model.RemoteProviderWebDAV {
		_ = saveWebDAVSecret(s.creds, libraryID, connection.CredentialKey, connection.WebDAVPassword)
		return
	}
	for _, session := range s.sessions {
		if session.provider != provider || session.state != model.RemoteAuthReady {
			continue
		}
		_ = saveOAuthSecret(s.creds, libraryID, oauthSecret{AccessToken: session.accessToken, RefreshToken: session.refreshToken, AccessTokenExpiresAtMS: session.expiresTokenMS, Scope: session.scope})
	}
}

func relocatedRegistration(lib model.RegisteredLibrary, candidate model.RemoteLibraryCandidate, connection model.RemoteConnectionConfig) model.RegisteredLibrary {
	lib.Provider = &candidate.Provider
	if candidate.AccountID != nil {
		lib.AccountID = *candidate.AccountID
	}
	if candidate.RemoteRootLocator != "" {
		lib.RemoteRootLocator = candidate.RemoteRootLocator
	}
	if candidate.RemotePathDisplay != "" {
		lib.RemotePathDisplay = candidate.RemotePathDisplay
	}
	if candidate.DisplayName != "" {
		lib.DisplayName = candidate.DisplayName
	}
	lib.ConnectionConfig = &connection
	return lib
}

type relocationSnapshotPlan struct {
	present      bool
	choiceNeeded bool
	rev          string
	path         string
}

func (s *Service) relocationStore(ctx context.Context, lib model.RegisteredLibrary, connection model.RemoteConnectionConfig) (Store, error) {
	if s.factory != nil {
		return s.factory(ctx, lib)
	}
	if lib.Provider == nil {
		return nil, errors.New("remote library connection is incomplete")
	}
	if spec, ok := oauthProviders[*lib.Provider]; ok {
		s.mu.Lock()
		var accessToken string
		for _, session := range s.sessions {
			session.mu.Lock()
			ready := session.provider == *lib.Provider && session.state == model.RemoteAuthReady
			if ready {
				accessToken = session.accessToken
			}
			session.mu.Unlock()
			if ready {
				break
			}
		}
		s.mu.Unlock()
		if accessToken == "" {
			return nil, errors.New("sign in first")
		}
		return spec.newStore(lib.RemoteRootLocator, staticTokenProvider(accessToken), s.client), nil
	}
	if *lib.Provider == model.RemoteProviderWebDAV {
		root, err := JoinWebDAVRootURL(connection.ServerURL, lib.RemoteRootLocator)
		if err != nil {
			return nil, err
		}
		return NewWebDAVProvider(root, connection.CredentialKey, connection.WebDAVPassword, s.client)
	}
	return nil, fmt.Errorf("unsupported remote provider %q", *lib.Provider)
}

func prepareRelocationSnapshot(ctx context.Context, store Store, path string) (relocationSnapshotPlan, error) {
	var plan relocationSnapshotPlan
	if err := MigrateLegacyManifest(ctx, store); err != nil {
		return plan, err
	}
	rev, _, err := store.Stat(ctx, snapshotObject)
	if errors.Is(err, ErrNotFound) {
		return plan, nil
	}
	if errors.Is(err, ErrChoiceNeeded) {
		plan.choiceNeeded = true
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	reader, err := store.ReadRange(ctx, snapshotObject, 0, -1)
	if err != nil {
		return plan, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		_ = reader.Close()
		return plan, err
	}
	out, err := os.Create(path)
	if err != nil {
		_ = reader.Close()
		return plan, err
	}
	_, copyErr := io.Copy(out, reader)
	readerCloseErr := reader.Close()
	syncErr := out.Sync()
	closeErr := out.Close()
	if err := firstError(copyErr, readerCloseErr, syncErr, closeErr); err != nil {
		_ = os.Remove(path)
		return plan, err
	}
	if err := validateSnapshotDatabase(path); err != nil {
		_ = os.Remove(path)
		_ = removeSQLiteSidecars(path)
		return plan, err
	}
	plan.present = true
	plan.rev = rev
	plan.path = path
	return plan, nil
}

func (s *Service) replaceRemoteRegistration(libraryID string, candidate model.RemoteLibraryCandidate, connection model.RemoteConnectionConfig) (*model.RegisteredLibrary, error) {
	var updated *model.RegisteredLibrary
	err := s.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID != libraryID {
				continue
			}
			lib := &c.Libraries[i]
			*lib = relocatedRegistration(*lib, candidate, connection)
			copy := *lib
			updated = &copy
			return
		}
	})
	if err != nil {
		return nil, err
	}
	if updated == nil || updated.Kind != model.LibraryKindRemote {
		return nil, errors.New("remote library not found")
	}
	return updated, nil
}

func (s *Service) retireRuntime(libraryID string) {
	s.mu.Lock()
	rt := s.libs[libraryID]
	delete(s.libs, libraryID)
	s.mu.Unlock()
	if rt == nil {
		return
	}
	// Serialize retirement with any check or publish already using the old
	// credentials, then prevent late callers that already captured this runtime
	// from committing its Drive choices or sync state.
	rt.reconcileMu.Lock()
	rt.mu.Lock()
	rt.retired = true
	rt.mu.Unlock()
	rt.reconcileMu.Unlock()
}

func (s *Service) resetRuntime(libraryID string) {
	s.retireRuntime(libraryID)
}

type relocationSyncBaseline struct {
	mutationSeq  uint64
	pendingEdits bool
}

func (s *Service) captureRelocationSyncBaseline(libraryID string) relocationSyncBaseline {
	state := loadState(s.statePath(libraryID))
	baseline := relocationSyncBaseline{
		mutationSeq:  state.MutationSeq,
		pendingEdits: state.Dirty,
	}
	s.mu.Lock()
	rt := s.libs[libraryID]
	s.mu.Unlock()
	if rt != nil {
		rt.mu.Lock()
		baseline.mutationSeq = rt.state.MutationSeq
		baseline.pendingEdits = baseline.pendingEdits || rt.state.Dirty || rt.pendingMutationSignals.Load() != 0
		rt.mu.Unlock()
	}
	return baseline
}

func (s *Service) RelocateRemoteLibrary(ctx context.Context, libraryID string, candidate model.RemoteLibraryCandidate, connection model.RemoteConnectionConfig) (model.LibraryRegistrySnapshot, error) {
	if candidate.RemoteRootLocator == "" {
		return model.LibraryRegistrySnapshot{}, errors.New("new remote root is empty")
	}
	if candidate.Provider == model.RemoteProviderWebDAV {
		if err := ensureWebDAVRemoteRoot(ctx, connection.ServerURL, candidate.RemoteRootLocator, connection.CredentialKey, connection.WebDAVPassword, s.client); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	current := s.findLibrary(libraryID)
	if current == nil || current.Kind != model.LibraryKindRemote {
		return model.LibraryRegistrySnapshot{}, errors.New("remote library not found")
	}
	syncBaseline := s.captureRelocationSyncBaseline(libraryID)
	provisional := relocatedRegistration(*current, candidate, connection)
	store, err := s.relocationStore(ctx, provisional, connection)
	if err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	dbPath := liveDBPath(s.liveRoot(libraryID))
	if current.CachedDBPath != nil {
		dbPath = *current.CachedDBPath
	}
	// Download and validate the destination before changing the registration.
	// The same validated bytes are then adopted, so a corrupt or changing remote
	// snapshot can never leave the library pointed at a rejected repository.
	plan, err := prepareRelocationSnapshot(ctx, store, dbPath+".relocation")
	if err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	defer func() {
		if plan.path != "" {
			_ = os.Remove(plan.path)
			_ = removeSQLiteSidecars(plan.path)
		}
	}()
	updated, err := s.replaceRemoteRegistration(libraryID, candidate, connection)
	if err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	s.persistSessionCredentials(libraryID, candidate.Provider, connection)
	s.resetRuntime(libraryID)
	statePath := s.statePath(libraryID)
	state := loadState(statePath)
	pendingLocalEdits := syncBaseline.pendingEdits || state.Dirty || state.MutationSeq != syncBaseline.mutationSeq
	state.PublishedRev = ""
	state.ObjectIDs = nil
	state.OwnedObjectIDs = nil
	state.MediaUploaded = nil
	state.PendingDeletes = nil
	state.UploadStatuses = nil
	state.MutationSeq++
	state.ChoiceNeeded = false
	state.Dirty = pendingLocalEdits
	if state.Dirty {
		state.Status = StatePublishing
	} else {
		state.Status = StateUpToDate
	}
	state.LastError = ""
	if err := saveState(statePath, state); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if err := s.initializeLibraryWithRelocation(ctx, *updated, dbPath, plan); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	cfgValue := s.cfg.Config()
	return model.LibraryRegistrySnapshot{ActiveLibraryID: cfgValue.ActiveLibraryID, Libraries: cfgValue.Libraries}, nil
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
