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
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

const (
	googleDriveScope        = "openid email https://www.googleapis.com/auth/drive.file"
	googleDriveAuthURL      = "https://accounts.google.com/o/oauth2/v2/auth"
	googleDriveTokenURL     = "https://oauth2.googleapis.com/token"
	googleDriveUserinfoURL  = "https://openidconnect.googleapis.com/v1/userinfo"
	googleDriveAPIBase      = "https://www.googleapis.com"
	dropboxAuthURL          = "https://www.dropbox.com/oauth2/authorize"
	dropboxTokenURL         = "https://api.dropboxapi.com/oauth2/token"
	dropboxAPIBase          = "https://api.dropboxapi.com"
	dropboxContentBase      = "https://content.dropboxapi.com"
	dropboxFixedRedirectURI = "http://localhost:53682/oauth2/callback"
	dropboxFixedPort        = 53682
	credentialServiceName   = "openkara-remote"
)

type oauthSecret struct {
	ClientSecret           *string `json:"client_secret,omitempty"`
	AppSecret              *string `json:"app_secret,omitempty"`
	AccessToken            string  `json:"access_token"`
	RefreshToken           string  `json:"refresh_token"`
	AccessTokenExpiresAtMS *int64  `json:"access_token_expires_at_ms"`
}

type webdavSecret struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

const dropboxRemoteLibraryScope = "files.metadata.read files.content.read files.content.write"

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

func formEncode(values url.Values) string {
	return values.Encode()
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
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

func exchangeOAuthCode(ctx context.Context, client *http.Client, tokenURL string, values url.Values) (oauthTokenResponse, error) {
	if client == nil {
		client = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(formEncode(values)))
	if err != nil {
		return oauthTokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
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
		return oauthTokenResponse{}, fmt.Errorf("parse OAuth token response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := decoded.ErrorDesc
		if message == "" {
			message = decoded.Error
		}
		if message == "" {
			message = strings.TrimSpace(string(body))
		}
		return oauthTokenResponse{}, fmt.Errorf("OAuth token exchange failed with status %d: %s", resp.StatusCode, message)
	}
	if decoded.AccessToken == "" {
		return oauthTokenResponse{}, errors.New("OAuth token response did not include an access token")
	}
	return decoded, nil
}

func refreshOAuthToken(ctx context.Context, client *http.Client, tokenURL string, values url.Values) (oauthTokenResponse, error) {
	return exchangeOAuthCode(ctx, client, tokenURL, values)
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
	mu           sync.Mutex
	store        credentials.Store
	libraryID    string
	clientID     string
	clientSecret *string
	tokenURL     string
	client       *http.Client
	secret       oauthSecret
}

func newOAuthTokenManager(store credentials.Store, libraryID, clientID string, clientSecret *string, tokenURL string, client *http.Client, secret oauthSecret) *oauthTokenManager {
	if client == nil {
		client = http.DefaultClient
	}
	return &oauthTokenManager{store: store, libraryID: libraryID, clientID: clientID, clientSecret: clientSecret, tokenURL: tokenURL, client: client, secret: secret}
}

func loadOAuthSecret(store credentials.Store, libraryID string) (oauthSecret, error) {
	if store == nil {
		return oauthSecret{}, ErrAuthRequired
	}
	raw, err := store.Get(credentialServiceName, libraryID)
	if err != nil {
		return oauthSecret{}, err
	}
	var secret oauthSecret
	if err := json.Unmarshal([]byte(raw), &secret); err != nil {
		return oauthSecret{}, fmt.Errorf("parse stored OAuth credential: %w", err)
	}
	return secret, nil
}

func saveOAuthSecret(store credentials.Store, libraryID string, secret oauthSecret) error {
	if store == nil {
		return errors.New("credential store is unavailable")
	}
	data, err := json.Marshal(secret)
	if err != nil {
		return err
	}
	return store.Set(credentialServiceName, libraryID, string(data))
}

func saveWebDAVSecret(store credentials.Store, libraryID, username, password string) error {
	if store == nil {
		return errors.New("credential store is unavailable")
	}
	data, err := json.Marshal(webdavSecret{Username: username, Password: password})
	if err != nil {
		return err
	}
	return store.Set(credentialServiceName, libraryID, string(data))
}

func loadWebDAVSecret(store credentials.Store, libraryID string) (webdavSecret, error) {
	if store == nil {
		return webdavSecret{}, ErrAuthRequired
	}
	raw, err := store.Get(credentialServiceName, libraryID)
	if err != nil {
		return webdavSecret{}, err
	}
	var secret webdavSecret
	if err := json.Unmarshal([]byte(raw), &secret); err != nil {
		return webdavSecret{}, fmt.Errorf("parse stored WebDAV credential: %w", err)
	}
	return secret, nil
}

func (m *oauthTokenManager) token(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UnixMilli()
	if m.secret.AccessToken != "" {
		if m.secret.AccessTokenExpiresAtMS == nil || *m.secret.AccessTokenExpiresAtMS > now+60_000 {
			return m.secret.AccessToken, nil
		}
	}
	if m.secret.RefreshToken == "" {
		return "", ErrAuthRequired
	}
	values := url.Values{}
	values.Set("client_id", m.clientID)
	values.Set("refresh_token", m.secret.RefreshToken)
	values.Set("grant_type", "refresh_token")
	if m.clientSecret != nil && *m.clientSecret != "" {
		values.Set("client_secret", *m.clientSecret)
	}
	response, err := refreshOAuthToken(ctx, m.client, m.tokenURL, values)
	if err != nil {
		return "", err
	}
	m.secret.AccessToken = response.AccessToken
	if response.RefreshToken != "" {
		m.secret.RefreshToken = response.RefreshToken
	}
	m.secret.AccessTokenExpiresAtMS = tokenExpiryMS(response.ExpiresIn)
	if err := saveOAuthSecret(m.store, m.libraryID, m.secret); err != nil {
		return "", err
	}
	return m.secret.AccessToken, nil
}

type authSession struct {
	mu                sync.Mutex
	sessionID         string
	provider          model.RemoteProvider
	state             model.RemoteAuthState
	expiresAtMS       int64
	authorizationURL  string
	redirectURI       string
	stateToken        string
	codeVerifier      string
	clientID          string
	clientSecret      *string
	accessToken       string
	refreshToken      string
	expiresTokenMS    *int64
	accountID         string
	remoteRootLocator string
	displayName       string
	err               error
	server            *http.Server
	listener          net.Listener
	config            model.RemoteConnectionConfig
}

func (s *authSession) snapshot() model.RemoteAuthStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := model.RemoteAuthStatus{
		SessionID: s.sessionID,
		Provider:  s.provider,
		State:     s.state,
	}
	if s.remoteRootLocator != "" {
		locator := s.remoteRootLocator
		status.RemoteRootLocator = &locator
	}
	if s.displayName != "" {
		name := s.displayName
		status.DisplayName = &name
	}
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
	if accountID != "" {
		s.accountID = accountID
	} else if result.AccountID != "" {
		s.accountID = result.AccountID
	}
	if s.accountID == "" {
		s.accountID = s.sessionID
	}
	s.state = model.RemoteAuthReady
}

func (s *authSession) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
	s.state = model.RemoteAuthFailed
}

func (s *authSession) close() {
	if s.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = s.server.Shutdown(ctx)
		cancel()
	} else if s.listener != nil {
		_ = s.listener.Close()
	}
}

func commandErrorFromErr(err error) *model.CommandError {
	if err == nil {
		return nil
	}
	code := model.ErrInternal
	retryable := false
	fallback := model.FallbackKeepCurrentState
	switch {
	case errors.Is(err, ErrAuthRequired):
		code = model.ErrRemoteRepositoryUnavailable
		fallback = model.FallbackRefreshLibrary
	case errors.Is(err, ErrRemoteContention), errors.Is(err, context.DeadlineExceeded):
		code = model.ErrRemoteContention
		retryable = true
		fallback = model.FallbackRetry
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrConflict):
		code = model.ErrRemoteRepositoryUnavailable
		fallback = model.FallbackRefreshLibrary
	case errors.Is(err, ErrIntegrity):
		code = model.ErrRemoteRepositoryUnavailable
		fallback = model.FallbackRefreshLibrary
	}
	return &model.CommandError{Code: code, Message: err.Error(), Retryable: retryable, Fallback: fallback}
}

func startLoopbackOAuthSession(ctx context.Context, provider model.RemoteProvider, clientID string, clientSecret *string, authURL, tokenURL string, client *http.Client, extraAuth url.Values, exchangeAuth bool, accountID func(context.Context, string) (string, error)) (*authSession, error) {
	if clientID == "" {
		return nil, fmt.Errorf("%w: OAuth client id is missing", ErrAuthRequired)
	}
	if client == nil {
		client = http.DefaultClient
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
	sessionID = string(provider) + "-" + sessionID

	address := "127.0.0.1:0"
	redirectHost := "127.0.0.1"
	if provider == model.RemoteProviderDropbox {
		address = fmt.Sprintf("127.0.0.1:%d", dropboxFixedPort)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("start OAuth loopback listener: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	redirectURI := fmt.Sprintf("http://%s:%d/oauth2/callback", redirectHost, port)
	if provider == model.RemoteProviderDropbox {
		redirectURI = dropboxFixedRedirectURI
	}

	session := &authSession{
		sessionID:    sessionID,
		provider:     provider,
		state:        model.RemoteAuthPending,
		expiresAtMS:  time.Now().Add(15 * time.Minute).UnixMilli(),
		redirectURI:  redirectURI,
		stateToken:   stateToken,
		codeVerifier: verifier,
		clientID:     clientID,
		clientSecret: clientSecret,
		listener:     listener,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth2/callback", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("state") != stateToken {
			session.fail(errors.New("OAuth state token did not match"))
			http.Error(w, "Invalid OAuth state.", http.StatusBadRequest)
			return
		}
		if oauthErr := query.Get("error"); oauthErr != "" {
			err := fmt.Errorf("OAuth authorization failed: %s", oauthErr)
			session.fail(err)
			http.Error(w, "Authorization failed. You can return to OpenKara.", http.StatusBadRequest)
			return
		}
		code := query.Get("code")
		if code == "" {
			session.fail(errors.New("OAuth callback did not include an authorization code"))
			http.Error(w, "Missing authorization code.", http.StatusBadRequest)
			return
		}
		values := url.Values{}
		values.Set("client_id", clientID)
		values.Set("code", code)
		values.Set("grant_type", "authorization_code")
		values.Set("redirect_uri", redirectURI)
		values.Set("code_verifier", verifier)
		if clientSecret != nil && *clientSecret != "" {
			values.Set("client_secret", *clientSecret)
		}
		result, err := exchangeOAuthCode(r.Context(), client, tokenURL, values)
		if err != nil {
			session.fail(err)
			http.Error(w, "Token exchange failed. You can return to OpenKara.", http.StatusBadGateway)
			return
		}
		account := result.AccountID
		if accountID != nil {
			resolved, err := accountID(r.Context(), result.AccessToken)
			if err == nil {
				account = resolved
			}
		}
		session.complete(result, account)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "OpenKara sign-in completed. You can close this window.")
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	session.server = server
	go func() {
		_ = server.Serve(listener)
	}()

	query := url.Values{}
	query.Set("client_id", clientID)
	query.Set("redirect_uri", redirectURI)
	query.Set("response_type", "code")
	query.Set("state", stateToken)
	query.Set("code_challenge", pkceChallenge(verifier))
	query.Set("code_challenge_method", "S256")
	if provider == model.RemoteProviderGoogleDrive {
		query.Set("scope", googleDriveScope)
		query.Set("access_type", "offline")
		query.Set("prompt", "consent")
	}
	if provider == model.RemoteProviderDropbox {
		query.Set("token_access_type", "offline")
		query.Set("scope", dropboxRemoteLibraryScope)
	}
	for key, values := range extraAuth {
		for _, value := range values {
			query.Set(key, value)
		}
	}
	separator := "?"
	if strings.Contains(authURL, "?") {
		separator = "&"
	}
	session.authorizationURL = authURL + separator + query.Encode()
	_ = exchangeAuth // reserved for providers whose callback exchange differs
	return session, nil
}
