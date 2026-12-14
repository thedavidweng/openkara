package remote

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

const (
	googleDriveFullScope    = "https://www.googleapis.com/auth/drive"
	googleDriveScope        = "openid email " + googleDriveFullScope
	googleDriveAuthURL      = "https://accounts.google.com/o/oauth2/v2/auth"
	googleDriveTokenURL     = "https://oauth2.googleapis.com/token"
	dropboxAuthURL          = "https://www.dropbox.com/oauth2/authorize"
	dropboxTokenURL         = "https://api.dropboxapi.com/oauth2/token"
	dropboxAPIBase          = "https://api.dropboxapi.com"
	dropboxContentBase      = "https://content.dropboxapi.com"
	dropboxFixedRedirectURI = "http://localhost:53682/oauth2/callback"
	dropboxFixedPort        = 53682
	credentialServiceName   = "openkara-remote"
	dropboxMediaScope       = "files.metadata.read files.content.read files.content.write"
)

type oauthProviderSpec struct {
	authURL, tokenURL         string
	authEnv, tokenEnv         string
	clientIDEnv, clientSecret string
	scope                     string
	fixedRedirect             string
	extraAuth                 url.Values
	accountID                 func(context.Context, *http.Client, string) (string, error)
	newStore                  func(string, tokenProvider, *http.Client) Store
}

var oauthProviders = map[model.RemoteProvider]oauthProviderSpec{
	model.RemoteProviderGoogleDrive: {
		authURL: googleDriveAuthURL, tokenURL: googleDriveTokenURL,
		authEnv: "OPENKARA_GOOGLE_AUTH_URL", tokenEnv: "OPENKARA_GOOGLE_TOKEN_URL",
		clientIDEnv: "OPENKARA_GOOGLE_DRIVE_CLIENT_ID", clientSecret: "OPENKARA_GOOGLE_DRIVE_CLIENT_SECRET",
		scope:     googleDriveScope,
		extraAuth: url.Values{"access_type": {"offline"}, "prompt": {"consent"}},
		accountID: driveAccountID, newStore: func(root string, tokens tokenProvider, client *http.Client) Store {
			return NewGoogleDriveProvider(root, tokens, client)
		},
	},
	model.RemoteProviderDropbox: {
		authURL: dropboxAuthURL, tokenURL: dropboxTokenURL,
		authEnv: "OPENKARA_DROPBOX_AUTH_URL", tokenEnv: "OPENKARA_DROPBOX_TOKEN_URL",
		clientIDEnv: "OPENKARA_DROPBOX_APP_KEY", clientSecret: "OPENKARA_DROPBOX_APP_SECRET",
		scope: dropboxMediaScope, fixedRedirect: dropboxFixedRedirectURI,
		extraAuth: url.Values{"token_access_type": {"offline"}},
		accountID: dropboxAccountID, newStore: func(root string, tokens tokenProvider, client *http.Client) Store {
			return NewDropboxProvider(root, tokens, client)
		},
	},
}

type oauthSecret struct {
	ClientSecret           *string `json:"client_secret,omitempty"`
	AppSecret              *string `json:"app_secret,omitempty"`
	AccessToken            string  `json:"access_token"`
	RefreshToken           string  `json:"refresh_token"`
	AccessTokenExpiresAtMS *int64  `json:"access_token_expires_at_ms"`
	Scope                  string  `json:"scope,omitempty"`
}

func oauthClientSecret(provider model.RemoteProvider, secret oauthSecret) *string {
	if provider == model.RemoteProviderDropbox {
		return secret.AppSecret
	}
	return secret.ClientSecret
}

type webdavSecret struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func randomToken(bytesLen int) (string, error) {
	buf := make([]byte, bytesLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
func endpointEnv(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return strings.TrimRight(value, "/")
	}
	return fallback
}

type oauthTokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	AccountID    string `json:"account_id"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func exchangeOAuthCode(ctx context.Context, client *http.Client, tokenURL string, values url.Values) (oauthTokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(values.Encode()))
	if err != nil {
		return oauthTokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClientOrDefault(client).Do(req)
	if err != nil {
		return oauthTokenResponse{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return oauthTokenResponse{}, err
	}
	var decoded oauthTokenResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return decoded, fmt.Errorf("parse OAuth token response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := firstNonempty(decoded.ErrorDesc, decoded.Error, strings.TrimSpace(string(body)))
		return oauthTokenResponse{}, fmt.Errorf("OAuth token exchange failed with status %d: %s", resp.StatusCode, message)
	}
	if decoded.AccessToken == "" {
		return oauthTokenResponse{}, errors.New("OAuth token response did not include an access token")
	}
	return decoded, nil
}
func tokenExpiryMS(expiresIn int64) *int64 {
	if expiresIn <= 0 {
		return nil
	}
	value := time.Now().Add(time.Duration(expiresIn) * time.Second).UnixMilli()
	return &value
}

// oauthTokenManager owns one stored OAuth credential. Refresh is serialized
// per manager and the updated secret is persisted before use.
type oauthTokenManager struct {
	mu                  sync.RWMutex
	store               credentials.Store
	libraryID, clientID string
	clientSecret        *string
	tokenURL            string
	client              *http.Client
	secret              oauthSecret
	refreshInflight     atomic.Bool
}

func newOAuthTokenManager(store credentials.Store, libraryID, clientID string, clientSecret *string, tokenURL string, client *http.Client, secret oauthSecret) *oauthTokenManager {
	return &oauthTokenManager{store: store, libraryID: libraryID, clientID: clientID, clientSecret: clientSecret, tokenURL: tokenURL, client: httpClientOrDefault(client), secret: secret}
}
func loadCredential[T any](store credentials.Store, libraryID, parseError string) (T, error) {
	var secret T
	if store == nil {
		return secret, ErrAuthRequired
	}
	raw, err := store.Get(credentialServiceName, libraryID)
	if err != nil {
		return secret, err
	}
	if err := json.Unmarshal([]byte(raw), &secret); err != nil {
		return secret, fmt.Errorf("%s: %w", parseError, err)
	}
	return secret, nil
}
func saveCredential(store credentials.Store, libraryID string, secret any) error {
	if store == nil {
		return errors.New("credential store is unavailable")
	}
	data, err := json.Marshal(secret)
	if err != nil {
		return err
	}
	return store.Set(credentialServiceName, libraryID, string(data))
}
func loadOAuthSecret(store credentials.Store, libraryID string) (oauthSecret, error) {
	return loadCredential[oauthSecret](store, libraryID, "parse stored OAuth credential")
}
func saveOAuthSecret(store credentials.Store, libraryID string, secret oauthSecret) error {
	return saveCredential(store, libraryID, secret)
}
func saveWebDAVSecret(store credentials.Store, libraryID, username, password string) error {
	return saveCredential(store, libraryID, webdavSecret{Username: username, Password: password})
}
func loadWebDAVSecret(store credentials.Store, libraryID string) (webdavSecret, error) {
	return loadCredential[webdavSecret](store, libraryID, "parse stored WebDAV credential")
}
func oauthAccessTokenValid(secret oauthSecret, nowMS int64) bool {
	return secret.AccessToken != "" && (secret.AccessTokenExpiresAtMS == nil || *secret.AccessTokenExpiresAtMS > nowMS+60_000)
}

func oauthAccessTokenRefreshDue(secret oauthSecret, nowMS int64) bool {
	if secret.AccessTokenExpiresAtMS == nil {
		return false
	}
	remaining := *secret.AccessTokenExpiresAtMS - nowMS
	return remaining > 60_000 && remaining <= 5*time.Minute.Milliseconds()
}

func (m *oauthTokenManager) token(ctx context.Context) (string, error) {
	nowMS := time.Now().UnixMilli()
	m.mu.RLock()
	if oauthAccessTokenValid(m.secret, nowMS) {
		token := m.secret.AccessToken
		refreshDue := oauthAccessTokenRefreshDue(m.secret, nowMS)
		m.mu.RUnlock()
		if refreshDue {
			m.startProactiveRefresh()
		}
		return token, nil
	}
	m.mu.RUnlock()
	return m.refreshAccessToken(ctx, false)
}

func (m *oauthTokenManager) startProactiveRefresh() {
	if !m.refreshInflight.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer m.refreshInflight.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		m.proactiveRefresh(ctx)
	}()
}

// proactiveRefresh exchanges the refresh token without holding m.mu across
// network I/O so concurrent playback token reads never block.
func (m *oauthTokenManager) proactiveRefresh(ctx context.Context) {
	nowMS := time.Now().UnixMilli()
	m.mu.RLock()
	if !oauthAccessTokenRefreshDue(m.secret, nowMS) || m.secret.RefreshToken == "" {
		m.mu.RUnlock()
		return
	}
	refreshToken := m.secret.RefreshToken
	clientID := m.clientID
	clientSecret := m.clientSecret
	tokenURL := m.tokenURL
	client := m.client
	m.mu.RUnlock()

	values := url.Values{"client_id": {clientID}, "refresh_token": {refreshToken}, "grant_type": {"refresh_token"}}
	if clientSecret != nil && *clientSecret != "" {
		values.Set("client_secret", *clientSecret)
	}
	response, err := exchangeOAuthCode(ctx, client, tokenURL, values)
	if err != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secret.RefreshToken != refreshToken {
		return
	}
	m.secret.AccessToken = response.AccessToken
	if response.RefreshToken != "" {
		m.secret.RefreshToken = response.RefreshToken
	}
	m.secret.AccessTokenExpiresAtMS = tokenExpiryMS(response.ExpiresIn)
	if response.Scope != "" {
		m.secret.Scope = response.Scope
	}
	_ = saveOAuthSecret(m.store, m.libraryID, m.secret)
}

func (m *oauthTokenManager) invalidate(failedToken string) {
	if failedToken == "" {
		return
	}
	m.mu.Lock()
	if m.secret.AccessToken == failedToken {
		m.secret.AccessToken = ""
		m.secret.AccessTokenExpiresAtMS = nil
	}
	m.mu.Unlock()
}

func (m *oauthTokenManager) refreshAccessToken(ctx context.Context, proactive bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	nowMS := time.Now().UnixMilli()
	if oauthAccessTokenValid(m.secret, nowMS) && (!proactive || !oauthAccessTokenRefreshDue(m.secret, nowMS)) {
		return m.secret.AccessToken, nil
	}
	if m.secret.RefreshToken == "" {
		return "", ErrAuthRequired
	}
	values := url.Values{"client_id": {m.clientID}, "refresh_token": {m.secret.RefreshToken}, "grant_type": {"refresh_token"}}
	if m.clientSecret != nil && *m.clientSecret != "" {
		values.Set("client_secret", *m.clientSecret)
	}
	response, err := exchangeOAuthCode(ctx, m.client, m.tokenURL, values)
	if err != nil {
		return "", err
	}
	m.secret.AccessToken = response.AccessToken
	if response.RefreshToken != "" {
		m.secret.RefreshToken = response.RefreshToken
	}
	m.secret.AccessTokenExpiresAtMS = tokenExpiryMS(response.ExpiresIn)
	if response.Scope != "" {
		m.secret.Scope = response.Scope
	}
	if err := saveOAuthSecret(m.store, m.libraryID, m.secret); err != nil {
		return "", err
	}
	return m.secret.AccessToken, nil
}

type authSession struct {
	mu                        sync.Mutex
	sessionID                 string
	provider                  model.RemoteProvider
	state                     model.RemoteAuthState
	authorizationURL          string
	accessToken, refreshToken string
	expiresTokenMS            *int64
	scope                     string
	accountID                 string
	err                       error
	server                    *http.Server
}

func (s *authSession) snapshot() model.RemoteAuthStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := model.RemoteAuthStatus{SessionID: s.sessionID, Provider: s.provider, State: s.state}
	if s.err != nil {
		status.Error = commandErrorFromErr(s.err)
	}
	return status
}
func (s *authSession) complete(result oauthTokenResponse, accountID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accessToken = result.AccessToken
	if result.RefreshToken != "" {
		s.refreshToken = result.RefreshToken
	}
	s.expiresTokenMS = tokenExpiryMS(result.ExpiresIn)
	s.scope = result.Scope
	s.accountID = firstNonempty(accountID, result.AccountID, s.sessionID)
	s.state = model.RemoteAuthReady
}
func (s *authSession) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err, s.state = err, model.RemoteAuthFailed
}
func (s *authSession) close() {
	if s.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = s.server.Shutdown(ctx)
		cancel()
	}
}
func commandErrorFromErr(err error) *model.CommandError {
	if err == nil {
		return nil
	}
	code, retryable, fallback := model.ErrInternal, false, model.FallbackKeepCurrentState
	switch {
	case errors.Is(err, ErrAuthRequired), errors.Is(err, ErrNotFound), errors.Is(err, ErrConflict), errors.Is(err, ErrIntegrity):
		code, fallback = model.ErrRemoteRepositoryUnavailable, model.FallbackRefreshLibrary
	case errors.Is(err, context.DeadlineExceeded):
		code, retryable, fallback = model.ErrRemoteContention, true, model.FallbackRetry
	}
	return &model.CommandError{Code: code, Message: err.Error(), Retryable: retryable, Fallback: fallback}
}

func startLoopbackOAuthSession(ctx context.Context, provider model.RemoteProvider, spec oauthProviderSpec, clientID string, clientSecret *string, client *http.Client) (*authSession, error) {
	if clientID == "" {
		return nil, fmt.Errorf("%w: OAuth client id is missing", ErrAuthRequired)
	}
	stateToken, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	verifier, err := randomToken(48)
	if err != nil {
		return nil, err
	}
	sessionID, err := randomToken(16)
	if err != nil {
		return nil, err
	}
	address := "127.0.0.1:0"
	if spec.fixedRedirect != "" {
		address = fmt.Sprintf("127.0.0.1:%d", dropboxFixedPort)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("start OAuth loopback listener: %w", err)
	}
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/oauth2/callback", listener.Addr().(*net.TCPAddr).Port)
	if spec.fixedRedirect != "" {
		redirectURI = spec.fixedRedirect
	}
	session := &authSession{sessionID: string(provider) + "-" + sessionID, provider: provider, state: model.RemoteAuthPending}
	tokenURL := endpointEnv(spec.tokenEnv, spec.tokenURL)
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth2/callback", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		fail := func(err error, message string, status int) {
			session.fail(err)
			http.Error(w, message, status)
		}
		if query.Get("state") != stateToken {
			fail(errors.New("OAuth state token did not match"), "Invalid OAuth state.", http.StatusBadRequest)
			return
		}
		if oauthErr := query.Get("error"); oauthErr != "" {
			fail(fmt.Errorf("OAuth authorization failed: %s", oauthErr), "Authorization failed. You can return to OpenKara.", http.StatusBadRequest)
			return
		}
		code := query.Get("code")
		if code == "" {
			fail(errors.New("OAuth callback did not include an authorization code"), "Missing authorization code.", http.StatusBadRequest)
			return
		}
		values := url.Values{"client_id": {clientID}, "code": {code}, "grant_type": {"authorization_code"}, "redirect_uri": {redirectURI}, "code_verifier": {verifier}}
		if clientSecret != nil && *clientSecret != "" {
			values.Set("client_secret", *clientSecret)
		}
		result, err := exchangeOAuthCode(r.Context(), client, tokenURL, values)
		if err != nil {
			fail(err, "Token exchange failed. You can return to OpenKara.", http.StatusBadGateway)
			return
		}
		account := result.AccountID
		if resolved, err := spec.accountID(r.Context(), client, result.AccessToken); err == nil {
			account = resolved
		}
		session.complete(result, account)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "OpenKara sign-in completed. You can close this window.")
	})
	session.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = session.server.Serve(listener) }()
	query := url.Values{"client_id": {clientID}, "redirect_uri": {redirectURI}, "response_type": {"code"}, "state": {stateToken}, "code_challenge": {pkceChallenge(verifier)}, "code_challenge_method": {"S256"}}
	if spec.scope != "" {
		query.Set("scope", spec.scope)
	}
	for key, values := range spec.extraAuth {
		for _, value := range values {
			query.Set(key, value)
		}
	}
	separator := "?"
	if strings.Contains(spec.authURL, "?") {
		separator = "&"
	}
	session.authorizationURL = endpointEnv(spec.authEnv, spec.authURL) + separator + query.Encode()
	return session, nil
}

func oauthScopeGranted(granted, wanted string) bool {
	for _, scope := range strings.Fields(granted) {
		if scope == wanted {
			return true
		}
	}
	return false
}

func googleDriveSecretNeedsReauthorization(secret oauthSecret) bool {
	return !oauthScopeGranted(secret.Scope, googleDriveFullScope)
}

func oauthSecretFromEnv(name string) *string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return &value
	}
	return nil
}

type bundledGoogleOAuthClient struct {
	Installed struct {
		ClientID     string  `json:"client_id"`
		ClientSecret *string `json:"client_secret"`
	} `json:"installed"`
}

type bundledDropboxOAuthClient struct {
	AppKey    string  `json:"app_key"`
	AppSecret *string `json:"app_secret"`
}

func loadBundledOAuthCredentials(resourceDir string, provider model.RemoteProvider) (string, *string, error) {
	var name string
	switch provider {
	case model.RemoteProviderGoogleDrive:
		name = "google-drive-client.json"
	case model.RemoteProviderDropbox:
		name = "dropbox-client.json"
	default:
		return "", nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(resourceDir, "oauth", name))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("read bundled OAuth client: %w", err)
	}
	if provider == model.RemoteProviderDropbox {
		var bundled bundledDropboxOAuthClient
		if err := json.Unmarshal(raw, &bundled); err != nil {
			return "", nil, fmt.Errorf("parse bundled Dropbox OAuth client: %w", err)
		}
		return strings.TrimSpace(bundled.AppKey), trimOptionalString(bundled.AppSecret), nil
	}
	var bundled bundledGoogleOAuthClient
	if err := json.Unmarshal(raw, &bundled); err != nil {
		return "", nil, fmt.Errorf("parse bundled Google OAuth client: %w", err)
	}
	return strings.TrimSpace(bundled.Installed.ClientID), trimOptionalString(bundled.Installed.ClientSecret), nil
}

func trimOptionalString(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func resolveOAuthCredentials(provider model.RemoteProvider, spec oauthProviderSpec, configuredID string) (string, *string, error) {
	if value := strings.TrimSpace(configuredID); value != "" {
		return value, oauthSecretFromEnv(spec.clientSecret), nil
	}
	if value := strings.TrimSpace(os.Getenv(spec.clientIDEnv)); value != "" {
		return value, oauthSecretFromEnv(spec.clientSecret), nil
	}
	resourceDir, err := mygo.App.Path(mygo.PathResources)
	if err != nil {
		return "", nil, err
	}
	return loadBundledOAuthCredentials(resourceDir, provider)
}
