package sourcehost

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegistryURLOfGitHubRepository(t *testing.T) {
	const want = "https://github.com/ada/my.source/releases/latest/download/registry.json"
	for _, address := range []string{"ada/my.source", "https://github.com/ada/my.source", "https://github.com/ada/my.source/", "https://github.com/ada/my.source.git"} {
		if got := registryURL(address); got != want {
			t.Errorf("registryURL(%q) = %q", address, got)
		}
	}
	for _, address := range []string{want, "https://example.org/registry.json", "https://example.org/ada/source", "http://127.0.0.1:43110/registry.json"} {
		if got := registryURL(address); got != address {
			t.Errorf("registryURL(%q) = %q", address, got)
		}
	}
}

// A source author serves a registry on their own computer. That opens this
// computer to the registry and its archives only, not to the source.
func TestLocalRegistryInstallsWithoutOpeningLoopbackToSources(t *testing.T) {
	ctx := context.Background()
	h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources")})
	if err != nil {
		t.Fatal(err)
	}
	local := startRegistry(t, pluginSource, nil)
	local.origin = "https://api.example.org"
	installFixture(t, h, local)

	reaching := startRegistry(t, pluginSource, nil)
	reaching.registryID = "org.test.reaching"
	registries, err := h.AddRegistry(ctx, reaching.server.URL+"/registry.json")
	if err != nil {
		t.Fatal(err)
	}
	if last := registries[len(registries)-1]; last.LastError == nil || !strings.Contains(last.LastError.Message, "invalid registry origin") {
		t.Fatalf("a source with an origin on this computer: %+v", last.LastError)
	}

	entry, _ := h.findPackageLocked(local.registryID, local.manifest.PackageID)
	if err := h.validateRegistryDocument(entry.Document, "https://example.org/registry.json"); err == nil {
		t.Fatal("a remote registry listed an archive on this computer")
	}
	for _, address := range []string{"http://example.org/registry.json", "http://192.168.1.2/registry.json", "https://127.0.0.1/registry.json"} {
		if _, err := h.AddRegistry(ctx, address); err == nil {
			t.Errorf("AddRegistry(%q) was accepted", address)
		}
	}
}

func TestSourceBuildsOfOneVersionUpdateInOrder(t *testing.T) {
	ascending := []string{"1.0.0", "1.0.1-dev.9", "1.0.1-dev.10", "1.0.1", "1.0.10"}
	for i := 1; i < len(ascending); i++ {
		if compareVersions(ascending[i], ascending[i-1]) <= 0 {
			t.Errorf("%s must update %s", ascending[i], ascending[i-1])
		}
	}
}

func TestVersionsThatCannotBeOrderedAreInvalid(t *testing.T) {
	for version, want := range map[string]bool{"1.0.1-dev.10": true, "0.29.0": true, "00.30.0": false, "1.0": false, "1.0.0-": false} {
		if validSemver(version) != want {
			t.Errorf("validSemver(%q) = %v", version, !want)
		}
	}
}

func TestManifestNeedsAMinimumHostVersionThatCanBeOrdered(t *testing.T) {
	dir := t.TempDir()
	manifest := `{"manifest_version":1,"source_id":"s","package_id":"p","entry":"main.mjs","version":"1.0.0","minimum_host_version":"00.30.0"}`
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readManifest(dir, false); err == nil || err.Error() != "invalid source manifest" {
		t.Fatalf("readManifest: %v", err)
	}
}
