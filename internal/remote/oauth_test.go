package remote

import (
	"os"
	"path/filepath"
	"testing"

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
