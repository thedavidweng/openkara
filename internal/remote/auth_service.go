package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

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
	if err := upsertActiveLibrary(s.cfg, lib); err != nil {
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
	if err := s.initializeLibrary(ctx, lib, dbPath); err != nil {
		return model.LibraryRegistrySnapshot{}, err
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
