package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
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
	if _, _, err := store.Stat(ctx, snapshotObject); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if candidate.Provider == model.RemoteProviderWebDAV {
		if err := saveWebDAVSecret(s.creds, libraryID, connection.CredentialKey, connection.WebDAVPassword); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	} else if session != nil {
		if err := saveOAuthSecret(s.creds, libraryID, oauthSecret{AccessToken: session.accessToken, RefreshToken: session.refreshToken, AccessTokenExpiresAtMS: session.expiresTokenMS}); err != nil {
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
	s.mu.Lock()
	delete(s.libs, libraryID)
	s.mu.Unlock()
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
func (s *Service) RemoveRemoteLibrary(ctx context.Context, libraryID string) (model.LibraryRegistrySnapshot, error) {
	if err := ctx.Err(); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	current := s.cfg.Config()
	var found, wasActive bool
	for _, lib := range current.Libraries {
		if lib.ID == libraryID && lib.Kind == model.LibraryKindRemote {
			found = true
			wasActive = current.ActiveLibraryID != nil && *current.ActiveLibraryID == libraryID
			break
		}
	}
	if !found {
		return model.LibraryRegistrySnapshot{}, errors.New("remote library not found")
	}
	if wasActive && s.library.CloseActive != nil {
		s.library.CloseActive()
	}
	if err := s.cfg.Update(func(c *config.AppConfig) {
		kept := c.Libraries[:0]
		for _, lib := range c.Libraries {
			if lib.ID != libraryID {
				kept = append(kept, lib)
			}
		}
		c.Libraries = kept
		if c.ActiveLibraryID != nil && *c.ActiveLibraryID == libraryID {
			c.ActiveLibraryID = nil
			if len(kept) > 0 {
				id := kept[0].ID
				c.ActiveLibraryID = &id
			}
		}
	}); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	if s.creds != nil {
		if err := s.creds.Delete(credentialServiceName, libraryID); err != nil && !errors.Is(err, credentials.ErrNotFound) {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	s.mu.Lock()
	rt := s.libs[libraryID]
	delete(s.libs, libraryID)
	s.mu.Unlock()
	if rt != nil {
		rt.mu.Lock()
		rt.mu.Unlock()
	}
	if err := os.RemoveAll(s.liveRoot(libraryID)); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	cfgValue := s.cfg.Config()
	if wasActive && cfgValue.ActiveLibraryID != nil && s.library.OpenActive != nil {
		if err := s.library.OpenActive(); err != nil {
			return model.LibraryRegistrySnapshot{}, err
		}
	}
	return model.LibraryRegistrySnapshot{ActiveLibraryID: cfgValue.ActiveLibraryID, Libraries: cfgValue.Libraries}, nil
}

func (s *Service) persistSessionCredentials(libraryID string, provider model.RemoteProvider, connection model.RemoteConnectionConfig) {
	for _, session := range s.sessions {
		if session.provider != provider || session.state != model.RemoteAuthReady {
			continue
		}
		if provider == model.RemoteProviderWebDAV {
			_ = saveWebDAVSecret(s.creds, libraryID, connection.CredentialKey, connection.WebDAVPassword)
		} else {
			_ = saveOAuthSecret(s.creds, libraryID, oauthSecret{AccessToken: session.accessToken, RefreshToken: session.refreshToken, AccessTokenExpiresAtMS: session.expiresTokenMS})
		}
	}
}

func (s *Service) replaceRemoteRegistration(libraryID string, candidate model.RemoteLibraryCandidate, connection model.RemoteConnectionConfig) (*model.RegisteredLibrary, error) {
	var updated *model.RegisteredLibrary
	err := s.cfg.Update(func(c *config.AppConfig) {
		for i := range c.Libraries {
			if c.Libraries[i].ID != libraryID {
				continue
			}
			lib := &c.Libraries[i]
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

func (s *Service) resetRuntime(libraryID string) {
	s.mu.Lock()
	delete(s.libs, libraryID)
	s.mu.Unlock()
}

func (s *Service) RelocateRemoteLibrary(ctx context.Context, libraryID string, candidate model.RemoteLibraryCandidate, connection model.RemoteConnectionConfig) (model.LibraryRegistrySnapshot, error) {
	if candidate.RemoteRootLocator == "" {
		return model.LibraryRegistrySnapshot{}, errors.New("new remote root is empty")
	}
	updated, err := s.replaceRemoteRegistration(libraryID, candidate, connection)
	if err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	s.persistSessionCredentials(libraryID, candidate.Provider, connection)
	s.resetRuntime(libraryID)
	statePath := s.statePath(libraryID)
	state := loadState(statePath)
	state.PublishedRev = ""
	state.MediaUploaded = nil
	state.Dirty = true
	state.MutationSeq++
	state.ChoiceNeeded = false
	if err := saveState(statePath, state); err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	dbPath := liveDBPath(s.liveRoot(libraryID))
	if updated.CachedDBPath != nil {
		dbPath = *updated.CachedDBPath
	}
	if err := s.initializeLibrary(ctx, *updated, dbPath); err != nil {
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
