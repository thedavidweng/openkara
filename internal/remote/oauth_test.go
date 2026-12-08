package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestOAuthLoopbackPKCECallbackAndTokenRefresh(t *testing.T) {
	var tokenCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		call := tokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			if r.Form.Get("code") != "auth-code" || r.Form.Get("code_verifier") == "" || r.Form.Get("client_id") != "client-id" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access-1", "refresh_token": "refresh-1", "expires_in": 1, "account_id": "account-1"})
		case "refresh_token":
			if r.Form.Get("refresh_token") != "refresh-1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access-2", "expires_in": 3600})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
		_ = call
	}))
	defer server.Close()

	ctx := context.Background()
	session, err := startLoopbackOAuthSession(ctx, model.RemoteProviderGoogleDrive, "client-id", nil, "https://auth.example/authorize", server.URL, server.Client(), nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.close()
	authURL, err := url.Parse(session.authorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	query := authURL.Query()
	if query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" || query.Get("scope") != googleDriveScope || query.Get("access_type") != "offline" {
		t.Fatalf("authorization query missing PKCE/offline fields: %s", session.authorizationURL)
	}
	callback, err := url.Parse(query.Get("redirect_uri"))
	if err != nil {
		t.Fatal(err)
	}
	callbackQuery := callback.Query()
	callbackQuery.Set("code", "auth-code")
	callbackQuery.Set("state", query.Get("state"))
	callback.RawQuery = callbackQuery.Encode()
	resp, err := server.Client().Get(callback.String())
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d", resp.StatusCode)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snapshot := session.snapshot()
		if snapshot.State == model.RemoteAuthReady {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if snapshot := session.snapshot(); snapshot.State != model.RemoteAuthReady {
		t.Fatalf("auth state = %s error=%+v", snapshot.State, snapshot.Error)
	}
	if session.accountID != "account-1" || session.refreshToken != "refresh-1" {
		t.Fatalf("session account/refresh = %q/%q", session.accountID, session.refreshToken)
	}

	// Force expiry and verify refresh is serialized, persisted, and uses the
	// rotating access token.
	store := credentials.NewMemoryStore()
	secret := oauthSecret{AccessToken: "access-1", RefreshToken: "refresh-1", AccessTokenExpiresAtMS: func() *int64 { v := time.Now().UnixMilli(); return &v }()}
	manager := newOAuthTokenManager(store, "library", "client-id", nil, server.URL, server.Client(), secret)
	token, err := manager.token(ctx)
	if err != nil {
		t.Fatalf("refresh token: %v", err)
	}
	if token != "access-2" {
		t.Fatalf("refreshed token = %q", token)
	}
	stored, err := loadOAuthSecret(store, "library")
	if err != nil {
		t.Fatal(err)
	}
	if stored.AccessToken != "access-2" || stored.RefreshToken != "refresh-1" {
		t.Fatalf("stored secret after refresh = %+v", stored)
	}
	if tokenCalls.Load() < 2 {
		t.Fatalf("token endpoint calls = %d", tokenCalls.Load())
	}
	if !strings.Contains(session.authorizationURL, "prompt=consent") {
		t.Fatal("Google authorization URL did not request consent for a refresh token")
	}
}
