package sourcehost

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

func registryDocServer(t *testing.T, registryID string) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"format_version": 1,
			"registry_id":    registryID,
			"display_name":   "Mirror Registry",
			"homepage":       server.URL,
			"packages":       []any{},
		})
	}))
	t.Cleanup(server.Close)
	return server
}

func TestLoadDropsLegacyDuplicateRegistryAliases(t *testing.T) {
	server := registryDocServer(t, "org.test.mirrored")
	dataRoot := filepath.Join(t.TempDir(), "streaming-sources")
	refreshed := uint64(1)
	doc := registryDocument{FormatVersion: 1, RegistryID: "org.test.mirrored", DisplayName: "Mirror Registry", Homepage: server.URL, Packages: []registryPackage{}}
	entries := []map[string]any{}
	for _, suffix := range []string{"/a/registry.json", "/b/registry.json"} {
		entries = append(entries, map[string]any{
			"url":          server.URL + suffix,
			"registry_id":  "org.test.mirrored",
			"refreshed_at": refreshed,
			"document":     doc,
		})
	}
	writeState(t, dataRoot, map[string]any{
		"generation": 4,
		"sources":    map[string]any{},
		"registries": entries,
	})

	h, err := New(Options{DataRoot: dataRoot, Credentials: credentials.NewMemoryStore(), AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	registries, err := h.ListRegistries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range registries {
		if entry.RegistryID == "org.test.mirrored" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one surviving alias, got %d registries: %+v", count, registries)
	}

	// The surviving alias must refresh without an identity conflict.
	if _, err := h.RefreshRegistries(ctx); err != nil {
		t.Fatalf("refresh after dedupe failed: %v", err)
	}
	registries, err = h.ListRegistries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range registries {
		if entry.RegistryID == "org.test.mirrored" && entry.LastError != nil {
			t.Fatalf("surviving alias still rejects refresh: %+v", entry.LastError)
		}
	}
}

func TestRemoveRegistryDropsSourceCredentials(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	h := newTestHost(t)
	installFixture(t, h, fixture)
	ctx := context.Background()

	challenge, err := h.BeginSignIn(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	poll, err := h.PollSignIn(ctx, "fixture", challenge.Challenge)
	if err != nil || poll.State != model.AuthPollComplete {
		t.Fatalf("sign-in did not complete: %+v err=%v", poll, err)
	}
	if _, err := h.credentials.Get("openkara-streaming", "fixture"); err != nil {
		t.Fatalf("expected stored credentials before removal: %v", err)
	}

	if _, err := h.RemoveRegistry(ctx, fixture.registryID); err != nil {
		t.Fatal(err)
	}
	if raw, err := h.credentials.Get("openkara-streaming", "fixture"); err == nil {
		t.Fatalf("credentials must be dropped with the owning registry, got %q", raw)
	}
	// The installed source itself remains so the user keeps their library
	// integration; only the sign-in is revoked.
	if stored, err := h.StoredSource("fixture"); err != nil || stored.Active == nil {
		t.Fatalf("installed source should survive registry removal: %+v err=%v", stored, err)
	}
}
