package sourcehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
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
