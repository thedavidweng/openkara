package remote

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestLoadBundledOAuthCredentials(t *testing.T) {
	dir := t.TempDir()
	oauthDir := filepath.Join(dir, "oauth")
	if err := os.MkdirAll(oauthDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oauthDir, "google-drive-client.json"), []byte(`{"installed":{"client_id":" google-id ","client_secret":" google-secret "}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oauthDir, "dropbox-client.json"), []byte(`{"app_key":" dropbox-key ","app_secret":" dropbox-secret "}`), 0o600); err != nil {
		t.Fatal(err)
	}

	googleID, googleSecret, err := loadBundledOAuthCredentials(dir, model.RemoteProviderGoogleDrive)
	if err != nil {
		t.Fatal(err)
	}
	if googleID != "google-id" || googleSecret == nil || *googleSecret != "google-secret" {
		t.Fatalf("unexpected Google credentials: %q %#v", googleID, googleSecret)
	}

	dropboxKey, dropboxSecret, err := loadBundledOAuthCredentials(dir, model.RemoteProviderDropbox)
	if err != nil {
		t.Fatal(err)
	}
	if dropboxKey != "dropbox-key" || dropboxSecret == nil || *dropboxSecret != "dropbox-secret" {
		t.Fatalf("unexpected Dropbox credentials: %q %#v", dropboxKey, dropboxSecret)
	}
}

func TestLoadBundledOAuthCredentialsMissing(t *testing.T) {
	id, secret, err := loadBundledOAuthCredentials(t.TempDir(), model.RemoteProviderGoogleDrive)
	if err != nil {
		t.Fatal(err)
	}
	if id != "" || secret != nil {
		t.Fatalf("expected no bundled credentials, got %q %#v", id, secret)
	}
}

func TestGoogleDriveAuthorizationUsesFullDriveScope(t *testing.T) {
	if !oauthScopeGranted(googleDriveScope, "https://www.googleapis.com/auth/drive") {
		t.Fatalf("Google Drive OAuth scope %q does not include full Drive access", googleDriveScope)
	}
	if oauthScopeGranted(googleDriveScope, "https://www.googleapis.com/auth/drive.file") {
		t.Fatalf("Google Drive OAuth scope %q still uses per-file access", googleDriveScope)
	}
}

func TestGoogleDriveScopeReauthorizationDetection(t *testing.T) {
	limited := oauthSecret{Scope: "openid email https://www.googleapis.com/auth/drive.file"}
	if !googleDriveSecretNeedsReauthorization(limited) {
		t.Fatal("drive.file token was not reported as needing reauthorization")
	}
	if !googleDriveSecretNeedsReauthorization(oauthSecret{AccessToken: "saved before scopes were recorded"}) {
		t.Fatal("token without a recorded scope was trusted as full-drive access")
	}
	full := oauthSecret{Scope: "openid email https://www.googleapis.com/auth/drive"}
	if googleDriveSecretNeedsReauthorization(full) {
		t.Fatal("full-drive token prompted for reauthorization")
	}
}

func TestOAuthRefreshStoresGrantedScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"access_token":"new-access","expires_in":3600,"scope":"openid email https://www.googleapis.com/auth/drive.file"}`)
	}))
	defer server.Close()
	creds := newMemoryCreds()
	expired := int64(1)
	secret := oauthSecret{AccessToken: "old", RefreshToken: "refresh", AccessTokenExpiresAtMS: &expired}
	if err := saveOAuthSecret(creds, "library", secret); err != nil {
		t.Fatal(err)
	}
	manager := newOAuthTokenManager(creds, "library", "client", nil, server.URL, server.Client(), secret)
	if token, err := manager.token(context.Background()); err != nil || token != "new-access" {
		t.Fatalf("refresh token=%q err=%v", token, err)
	}
	stored, err := loadOAuthSecret(creds, "library")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Scope != "openid email https://www.googleapis.com/auth/drive.file" {
		t.Fatalf("stored scope %q", stored.Scope)
	}
}

func TestGoogleDriveLibraryReportsReauthorizationFromStoredScope(t *testing.T) {
	svc := testService(t, t.TempDir())
	provider := model.RemoteProviderGoogleDrive
	connection := model.RemoteConnectionConfig{Type: provider}
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "drive", DisplayName: "Drive", Provider: &provider, ConnectionConfig: &connection}
	if err := svc.cfg.Update(func(c *config.AppConfig) {
		c.Libraries = append(c.Libraries, lib)
		c.ActiveLibraryID = &c.Libraries[0].ID
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveOAuthSecret(svc.creds, lib.ID, oauthSecret{AccessToken: "token", Scope: "openid email https://www.googleapis.com/auth/drive.file"}); err != nil {
		t.Fatal(err)
	}
	if !svc.ReauthorizationNeeded(lib.ID) {
		t.Fatal("library with a drive.file token did not report reauthorization needed")
	}
	if err := saveOAuthSecret(svc.creds, lib.ID, oauthSecret{AccessToken: "token", Scope: "openid email https://www.googleapis.com/auth/drive"}); err != nil {
		t.Fatal(err)
	}
	if svc.ReauthorizationNeeded(lib.ID) {
		t.Fatal("library with a full-drive token still reported reauthorization needed")
	}
}
