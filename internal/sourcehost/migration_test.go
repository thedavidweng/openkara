package sourcehost

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

func writeSealedPackage(t *testing.T, dataRoot, slot string, manifest model.SourceManifest, source string) string {
	t.Helper()
	dir := filepath.Join(dataRoot, "packages", slot)
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(filepath.FromSlash(manifest.Entry))), 0o755); err != nil {
		t.Fatal(err)
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"manifest.json":  manifestJSON,
		manifest.Entry:   []byte(source),
		"NOTICE":         []byte("fixture notice\n"),
		"docs/readme.md": []byte("fixture package\n"),
	}
	for name, data := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	inventory := map[string]string{}
	err = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		inventory[filepath.ToSlash(rel)] = hex.EncodeToString(h.Sum(nil))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	seal, err := json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".verified-files.json"), seal, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func migrationFixture(t *testing.T, dataRoot string) (model.SourceManifest, string, string) {
	t.Helper()
	manifest := testManifest("fixture", "https://example.invalid")
	manifest.Entry = "dist/entry.mjs"
	source := `export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'fixture', package_id:'org.test.fixture', package_version:'1.0.0', session:{state:'signed_out',account:null}}; },
  ping(params) { return {value: params.value + 1}; }
}`
	sum := sha256.Sum256([]byte("generic fixture archive"))
	slot := hex.EncodeToString(sum[:])
	writeSealedPackage(t, dataRoot, slot, manifest, source)
	return manifest, slot, source
}

func writeState(t *testing.T, dataRoot string, state map[string]any) {
	t.Helper()
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dataRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataRoot, "state.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func openMigrationHost(t *testing.T, dataRoot string) *Host {
	t.Helper()
	h, err := New(Options{DataRoot: dataRoot, Credentials: credentials.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func assertHealedFixtureSource(t *testing.T, h *Host, packageDir string) {
	t.Helper()
	stored, err := h.StoredSource("fixture")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Active == nil || stored.Active.PackageDir != packageDir {
		t.Fatalf("active package dir was not healed: %+v", stored.Active)
	}
	if stored.RegistryID != "org.test.registry" || stored.PackageID != "org.test.fixture" {
		t.Fatalf("registry identity was not migrated: %+v", stored)
	}
	sources, err := h.ListSources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || sources[0].State != model.SourceReady || !sources[0].Loaded || sources[0].Running {
		t.Fatalf("fixture source is not ready and loaded: %+v", sources)
	}
	var ping struct {
		Value int `json:"value"`
	}
	if err := h.CallSource(context.Background(), "fixture", "ping", map[string]any{"value": 41}, &ping); err != nil {
		t.Fatal(err)
	}
	if ping.Value != 42 {
		t.Fatalf("bad ping response %+v", ping)
	}
}

func TestLoadMigratesTauriStateAndRootPackageLayout(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "streaming-sources")
	manifest, slot, _ := migrationFixture(t, dataRoot)
	packageDir := filepath.Join(dataRoot, "packages", slot)
	writeState(t, dataRoot, map[string]any{
		"sources": map[string]any{
			"fixture": map[string]any{
				"owner_binding": "registry:org.test.registry/org.test.fixture",
				"enabled":       true,
				"active": map[string]any{
					"manifest": manifest,
					"archive": map[string]any{
						"url": "https://example.invalid/package.tgz", "size": 1, "sha256": slot, "format": "tar.gz",
					},
					"registry": map[string]any{"registry_id": "org.test.registry", "package_id": "org.test.fixture"},
				},
				"package": map[string]any{"registry_id": "org.test.registry", "package_id": "org.test.fixture"},
			},
		},
		"registries": []any{map[string]any{"url": "https://example.invalid/registry.json", "registry_id": "org.test.registry"}},
	})
	h := openMigrationHost(t, dataRoot)
	assertHealedFixtureSource(t, h, packageDir)
}

func TestLoadHealsClobberedReleaseByScanningSealedPackageLayout(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "streaming-sources")
	manifest, _, _ := migrationFixture(t, dataRoot)
	writeState(t, dataRoot, map[string]any{
		"generation": 4,
		"sources": map[string]any{
			"fixture": map[string]any{
				"owner_binding": "registry:org.test.registry/org.test.fixture",
				"enabled":       true,
				"registry_id":   "org.test.registry",
				"package_id":    "org.test.fixture",
				"active": map[string]any{
					"manifest":       manifest,
					"archive_sha256": "",
					"package_dir":    "",
				},
			},
		},
		"registries": []any{map[string]any{"url": "https://example.invalid/registry.json", "registry_id": "org.test.registry", "official": false}},
	})
	h := openMigrationHost(t, dataRoot)
	var packageDir string
	stored, err := h.StoredSource("fixture")
	if err == nil && stored.Active != nil {
		packageDir = stored.Active.PackageDir
	}
	if packageDir == "" {
		t.Fatal("active package dir was not healed")
	}
	assertHealedFixtureSource(t, h, packageDir)
}

func legacyReleaseFixture(manifest model.SourceManifest, slot string, identity bool) map[string]any {
	release := map[string]any{
		"manifest": manifest,
		"archive": map[string]any{
			"url": "https://example.invalid/" + manifest.Version + ".tgz", "size": 1, "sha256": slot, "format": "tar.gz",
		},
	}
	if identity {
		release["registry"] = map[string]any{"registry_id": "org.test.registry", "package_id": manifest.PackageID}
	}
	return release
}

func TestLoadMigratesTauriSettingsAndPromotesStagedPackage(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "streaming-sources")
	manifest, activeSlot, _ := migrationFixture(t, dataRoot)
	stagedManifest := manifest
	stagedManifest.Version = "1.1.0"
	stagedSum := sha256.Sum256([]byte("staged fixture archive"))
	stagedSlot := hex.EncodeToString(stagedSum[:])
	writeSealedPackage(t, dataRoot, stagedSlot, stagedManifest, `export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'fixture', package_id:'org.test.fixture', package_version:'1.1.0', session:{state:'signed_out',account:null}}; },
  ping(params) { return {value: params.value + 2}; }
}`)
	pinned := "1.0.0"
	writeState(t, dataRoot, map[string]any{
		"sources": map[string]any{
			"fixture": map[string]any{
				"owner_binding":  "registry:org.test.registry/org.test.fixture",
				"enabled":        true,
				"pinned_version": pinned,
				"active":         legacyReleaseFixture(manifest, activeSlot, true),
				"staged":         legacyReleaseFixture(stagedManifest, stagedSlot, true),
				"package":        map[string]any{"registry_id": "org.test.registry", "package_id": "org.test.fixture"},
			},
		},
		"registries": []any{map[string]any{"url": "https://example.invalid/registry.json", "registry_id": "org.test.registry"}},
	})
	sentinel := filepath.Join(dataRoot, "source-storage", "fixture.json")
	if err := os.MkdirAll(filepath.Dir(sentinel), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sentinel, []byte(`{"key":"value"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	h := openMigrationHost(t, dataRoot)
	stored, err := h.StoredSource("fixture")
	if err != nil {
		t.Fatal(err)
	}
	if !stored.Enabled || stored.PinnedVersion == nil || *stored.PinnedVersion != pinned {
		t.Fatalf("source settings did not migrate: %+v", stored)
	}
	if stored.Active == nil || stored.Active.Manifest.Version != "1.1.0" || stored.Staged != nil {
		t.Fatalf("staged package was not promoted exactly once: %+v", stored)
	}
	if stored.Active.PackageDir != filepath.Join(dataRoot, "packages", stagedSlot) {
		t.Fatalf("staged package dir mismatch: %+v", stored.Active)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != `{"key":"value"}` {
		t.Fatalf("source storage was not preserved: %q %v", data, err)
	}
	first, err := os.ReadFile(filepath.Join(dataRoot, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	reopened := openMigrationHost(t, dataRoot)
	second, err := os.ReadFile(filepath.Join(dataRoot, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatal("migration was not a one-time conversion")
	}
	stored, err = reopened.StoredSource("fixture")
	if err != nil || stored.Active == nil || stored.Active.Manifest.Version != "1.1.0" {
		t.Fatalf("reopened state did not keep the promoted package: %+v %v", stored, err)
	}
}

func TestLoadMigratesTauriInstalledPackageSlot(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "streaming-sources")
	manifest, archiveSlot, source := migrationFixture(t, dataRoot)
	collisionSlot := archiveSlot + "-550e8400-e29b-41d4-a716-446655440000"
	writeSealedPackage(t, dataRoot, collisionSlot, manifest, source)
	release := legacyReleaseFixture(manifest, archiveSlot, true)
	release["installed_package"] = collisionSlot
	writeState(t, dataRoot, map[string]any{
		"sources": map[string]any{"fixture": map[string]any{
			"owner_binding": "registry:org.test.registry/org.test.fixture", "enabled": true, "active": release,
			"package": map[string]any{"registry_id": "org.test.registry", "package_id": "org.test.fixture"},
		}},
	})
	h := openMigrationHost(t, dataRoot)
	stored, err := h.StoredSource("fixture")
	if err != nil || stored.Active == nil {
		t.Fatalf("active release missing: %+v %v", stored, err)
	}
	if stored.Active.PackageDir != filepath.Join(dataRoot, "packages", collisionSlot) || stored.Active.ArchiveSHA256 != archiveSlot {
		t.Fatalf("installed_package slot did not survive: %+v", stored.Active)
	}
}

func TestLoadRestoresTauriRegistryCache(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "streaming-sources")
	writeState(t, dataRoot, map[string]any{
		"sources":    map[string]any{},
		"registries": []any{map[string]any{"url": "https://registry.example.invalid/registry.json", "registry_id": "org.test.registry"}},
	})
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, 64))
	cache := map[string]any{
		"https://registry.example.invalid/registry.json": map[string]any{
			"refreshed_at": 1700000000000,
			"document": map[string]any{
				"format_version": 1, "registry_id": "org.test.registry", "display_name": "Cached Registry", "homepage": "https://registry.example.invalid/",
				"packages": []any{map[string]any{
					"package_id": "org.test.fixture", "source_id": "fixture", "name": "Cached Source", "description": "cached", "license": "MIT",
					"versions": []any{map[string]any{"version": "1.0.0", "protocol_majors": []int{2}, "minimum_host_version": "0.1.0", "size": 1, "integrity": integrity, "urls": []string{"https://example.invalid/package.tgz"}, "resource_origins": []string{"https://example.invalid"}, "media_origins": []string{"https://example.invalid"}, "capabilities": []string{"playlists"}}},
				}},
			},
		},
	}
	data, err := json.Marshal(cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataRoot, "registry-cache.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	h := openMigrationHost(t, dataRoot)
	registries, err := h.ListRegistries(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(registries) != 2 || registries[1].DisplayName != "Cached Registry" || registries[1].RefreshedAt == nil {
		t.Fatalf("registry cache did not migrate: %+v", registries)
	}
	market, err := h.MarketEntries(context.Background())
	if err != nil || len(market) != 1 || market[0].Name != "Cached Source" {
		t.Fatalf("cached market package missing: %+v %v", market, err)
	}
}

func writeNodePackage(t *testing.T, dataRoot, slot string, manifest model.SourceManifest) string {
	t.Helper()
	dir := filepath.Join(dataRoot, "packages", slot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func seedTauriNodeInstall(t *testing.T, dataRoot string) (model.SourceManifest, string, string) {
	t.Helper()
	manifest := testManifest("fixture", "https://example.invalid")
	manifest.Protocol.Majors = []uint32{1}
	manifest.Runtime = model.RuntimeRequirement{Kind: "node", Major: 24}
	manifest.Entry = "worker.mjs"
	nodeSum := sha256.Sum256([]byte("node fixture archive"))
	slot := hex.EncodeToString(nodeSum[:])
	owner := "org.openkara/org.openkara.fixture"
	writeState(t, dataRoot, map[string]any{
		"generation": 3,
		"sources": map[string]any{
			"fixture": map[string]any{
				"owner_binding":  owner,
				"enabled":        true,
				"pinned_version": "1.0.0",
				"active":         legacyReleaseFixture(manifest, slot, false),
			},
		},
	})
	writeNodePackage(t, dataRoot, slot, manifest)
	if err := os.MkdirAll(filepath.Join(dataRoot, "runtimes", "node", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataRoot, "verified-index.json"), []byte(`{"key_id":"retired"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return manifest, slot, owner
}

func TestTauriNodeInstallRetiresWithPersistentNoticeAndCredentialCleanup(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "streaming-sources")
	manifest, slot, owner := seedTauriNodeInstall(t, dataRoot)
	nodePackage := filepath.Join(dataRoot, "packages", slot)
	unregistered := filepath.Join(dataRoot, "packages", "unregistered-work")
	unknown := filepath.Join(dataRoot, "packages", "unknown-manifest-work")
	for _, dir := range []string{unregistered, unknown} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "precious.txt"), []byte("user data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(unknown, "manifest.json"), []byte(`{"runtime":{"kind":"quantum"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store := credentials.NewMemoryStore()
	for _, account := range []string{owner, "fixture"} {
		if err := store.Set(tauriCredentialService, tauriCredentialAccount(account), `{"credentials":{"token":"secret"}}`); err != nil {
			t.Fatal(err)
		}
	}
	h, err := New(Options{DataRoot: dataRoot, Credentials: store})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := h.StoredSource("fixture")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Active != nil || stored.Staged != nil || stored.Enabled || stored.PinnedVersion != nil || stored.Retired == nil {
		t.Fatalf("node install was not retired: %+v", stored)
	}
	if stored.Retired.Name != manifest.Name || stored.Retired.Version != manifest.Version {
		t.Fatalf("retired metadata mismatch: %+v", stored.Retired)
	}
	for path, gone := range map[string]bool{nodePackage: true, filepath.Join(dataRoot, "runtimes"): true, filepath.Join(dataRoot, "verified-index.json"): true, filepath.Join(unregistered, "precious.txt"): false, filepath.Join(unknown, "precious.txt"): false, filepath.Join(unknown, "manifest.json"): false} {
		_, err := os.Stat(path)
		if gone && !os.IsNotExist(err) {
			t.Fatalf("%s should be deleted", path)
		}
		if !gone && err != nil {
			t.Fatalf("%s should be preserved: %v", path, err)
		}
	}
	notice := h.ReplacementNotice()
	if len(notice) != 1 || notice[0].SourceID != "fixture" || notice[0].Name != manifest.Name || notice[0].Version != manifest.Version {
		t.Fatalf("replacement notice mismatch: %+v", notice)
	}
	sources, err := h.ListSources(context.Background())
	if err != nil || len(sources) != 1 || sources[0].State != model.SourceUpdateRequired || sources[0].LastError == nil || sources[0].LastError.Code != "replacement_required" {
		t.Fatalf("retired source snapshot mismatch: %+v %v", sources, err)
	}
	if err := h.RemoveRetiredCredentials(); err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{owner, "fixture"} {
		if _, err := store.Get(tauriCredentialService, tauriCredentialAccount(account)); !errors.Is(err, credentials.ErrNotFound) {
			t.Fatalf("retired credential %s remains: %v", account, err)
		}
	}
	stored, _ = h.StoredSource("fixture")
	if !stored.Retired.CredentialsRemoved {
		t.Fatal("credential cleanup was not recorded")
	}
	if err := h.DismissReplacementNotice(); err != nil {
		t.Fatal(err)
	}
	if len(h.ReplacementNotice()) != 0 {
		t.Fatal("notice remained after dismissal")
	}
	reopened, err := New(Options{DataRoot: dataRoot, Credentials: store})
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.ReplacementNotice()) != 0 {
		t.Fatal("dismissal was not persisted")
	}
}

func TestRetiredSourceCanBeReplacedAndCleanupOwnerIsPreserved(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "streaming-sources")
	_, _, owner := seedTauriNodeInstall(t, dataRoot)
	store := credentials.NewMemoryStore()
	h, err := New(Options{DataRoot: dataRoot, Credentials: store, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	fixture := startRegistry(t, pluginSource, nil)
	ctx := context.Background()
	if _, err := h.AddRegistry(ctx, fixture.server.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	if err := h.InstallSource(ctx, fixture.registryID, fixture.manifest.PackageID, "", nil); err != nil {
		t.Fatal(err)
	}
	if len(h.ReplacementNotice()) != 0 {
		t.Fatal("installing the replacement should dismiss the notice")
	}
	stored, err := h.StoredSource("fixture")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Active == nil || stored.Retired == nil || stored.Retired.PreviousOwnerBinding == nil || *stored.Retired.PreviousOwnerBinding != owner || !stored.Retired.NoticeDismissed {
		t.Fatalf("replacement did not preserve pending old-owner cleanup: %+v", stored)
	}
	if stored.OwnerBinding != "registry:org.test.registry/org.test.fixture" {
		t.Fatalf("replacement owner mismatch: %+v", stored)
	}
	if err := store.Set(tauriCredentialService, tauriCredentialAccount(owner), `{"credentials":{"token":"old"}}`); err != nil {
		t.Fatal(err)
	}
	if err := h.RemoveRetiredCredentials(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(tauriCredentialService, tauriCredentialAccount(owner)); !errors.Is(err, credentials.ErrNotFound) {
		t.Fatalf("previous owner credential remains: %v", err)
	}
	stored, _ = h.StoredSource("fixture")
	if stored.Retired == nil || !stored.Retired.CredentialsRemoved {
		t.Fatalf("replacement cleanup was not recorded: %+v", stored.Retired)
	}
}

type failingDeleteStore struct {
	inner   *credentials.MemoryStore
	failing bool
	deletes []string
}

func (s *failingDeleteStore) Get(service, account string) (string, error) {
	return s.inner.Get(service, account)
}

func (s *failingDeleteStore) Set(service, account, secret string) error {
	return s.inner.Set(service, account, secret)
}

func (s *failingDeleteStore) Delete(service, account string) error {
	if s.failing {
		return errors.New("keychain locked")
	}
	s.deletes = append(s.deletes, service+"/"+account)
	return s.inner.Delete(service, account)
}

func TestRetiredCredentialRemovalRetriesUntilSuccessful(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "streaming-sources")
	_, _, owner := seedTauriNodeInstall(t, dataRoot)
	store := &failingDeleteStore{inner: credentials.NewMemoryStore(), failing: true}
	h, err := New(Options{DataRoot: dataRoot, Credentials: store})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.RemoveRetiredCredentials(); err == nil {
		t.Fatal("credential removal failure was swallowed")
	}
	stored, err := h.StoredSource("fixture")
	if err != nil || stored.Retired == nil || stored.Retired.CredentialsRemoved {
		t.Fatalf("failed cleanup was recorded as complete: %+v %v", stored.Retired, err)
	}
	store.failing = false
	if err := h.RemoveRetiredCredentials(); err != nil {
		t.Fatal(err)
	}
	ownerAccount := tauriCredentialService + "/" + tauriCredentialAccount(owner)
	legacyAccount := tauriCredentialService + "/" + tauriCredentialAccount("fixture")
	if !slices.Contains(store.deletes, ownerAccount) || !slices.Contains(store.deletes, legacyAccount) {
		t.Fatalf("credential accounts were not both cleared: %+v", store.deletes)
	}
	stored, _ = h.StoredSource("fixture")
	if !stored.Retired.CredentialsRemoved {
		t.Fatal("successful cleanup was not recorded")
	}
	deletions := len(store.deletes)
	if err := h.RemoveRetiredCredentials(); err != nil {
		t.Fatal(err)
	}
	if len(store.deletes) != deletions {
		t.Fatal("credential cleanup was not idempotent")
	}
}
