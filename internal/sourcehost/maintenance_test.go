package sourcehost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

// updatableSource is installed at 1.0.0 from a registry marked official, with
// 1.1.0 listed. addOrigin makes that update ask for new access.
func updatableSource(t *testing.T, addOrigin bool) *Host {
	t.Helper()
	var version atomic.Value
	version.Store("1.0.0")
	manifest := func() model.SourceManifest {
		m := testManifest("fixture", "http://127.0.0.1")
		m.Version = version.Load().(string)
		if addOrigin && m.Version != "1.0.0" {
			m.MediaOrigins = append(m.MediaOrigins, "https://media.example.com")
		}
		return m
	}
	source := func() string {
		return strings.Replace(pluginSource, "package_version:'1.0.0'", "package_version:'"+version.Load().(string)+"'", 1)
	}
	server := startCustomRegistry(t, func() string { return "org.test.registry" }, manifest, source)
	h := newTestHost(t)
	ctx := context.Background()
	h.mu.Lock()
	h.state.Registries = nil
	h.mu.Unlock()
	if _, err := h.AddRegistry(ctx, server.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	if err := h.InstallSource(ctx, "org.test.registry", "org.test.fixture", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SetSourceEnabled(ctx, "fixture", true); err != nil {
		t.Fatal(err)
	}
	version.Store("1.1.0")
	if _, err := h.RefreshRegistries(ctx); err != nil {
		t.Fatal(err)
	}
	if got := installedVersion(t, h); got != "1.0.0" {
		t.Fatalf("an added registry updated its source to %s", got)
	}
	h.mu.Lock()
	h.state.Registries[0].Official = true
	h.mu.Unlock()
	return h
}

func installedVersion(t *testing.T, h *Host) string {
	t.Helper()
	stored, err := h.StoredSource("fixture")
	if err != nil {
		t.Fatal(err)
	}
	return stored.Active.Manifest.Version
}

func TestOfficialUpdateInstallsOnItsOwn(t *testing.T) {
	h := updatableSource(t, false)
	h.installOfficialUpdates(context.Background())
	if got := installedVersion(t, h); got != "1.1.0" {
		t.Fatalf("installed version = %s", got)
	}
}

func TestUpdateWithNewAccessNeedsConsent(t *testing.T) {
	h := updatableSource(t, true)
	ctx := context.Background()
	var refused *ProtocolError
	if err := h.UpdateSource(ctx, "fixture", "1.1.0", false); !errors.As(err, &refused) || refused.Code != "consent_required" || !strings.Contains(refused.Message, "https://media.example.com") {
		t.Fatalf("err = %v", err)
	}
	if err := h.UpdateSource(ctx, "fixture", "1.1.0", true); err != nil {
		t.Fatal(err)
	}
	if got := installedVersion(t, h); got != "1.1.0" {
		t.Fatalf("installed version = %s", got)
	}
}

func TestInstallRefusesAccessTheRegistryDoesNotList(t *testing.T) {
	h := updatableSource(t, true)
	h.mu.Lock()
	pkg := &h.state.Registries[0].Document.Packages[0]
	for i := range pkg.Versions {
		pkg.Versions[i].MediaOrigins = nil
	}
	h.mu.Unlock()
	if err := h.UpdateSource(context.Background(), "fixture", "1.1.0", false); err == nil {
		t.Fatal("installed a package with undeclared origins")
	}
}

func TestSourceWithAListedUpdateStaysReady(t *testing.T) {
	h := updatableSource(t, true)
	sources, err := h.ListSources(context.Background())
	if err != nil || sources[0].State != model.SourceReady || *sources[0].AvailableVersion != "1.1.0" {
		t.Fatalf("sources = %+v, err = %v", sources, err)
	}
}

func TestOfficialUpdateWaits(t *testing.T) {
	pin := "1.0.0"
	for name, test := range map[string]struct {
		addOrigin bool
		prepare   func(*Host)
	}{
		"for consent to new origins": {addOrigin: true, prepare: func(*Host) {}},
		"while pinned": {prepare: func(h *Host) {
			stored := h.state.Sources["fixture"]
			stored.PinnedVersion = &pin
			h.state.Sources["fixture"] = stored
		}},
		"while disabled": {prepare: func(h *Host) {
			stored := h.state.Sources["fixture"]
			stored.Enabled = false
			h.state.Sources["fixture"] = stored
		}},
		"after a failed install": {prepare: func(h *Host) { h.failedInstalls["fixture"] = "1.1.0" }},
		"during a sign-in": {prepare: func(h *Host) {
			h.signInChallenges[signInChallengeKey{"fixture", "c1"}] = signInChallengeRecord{expiresAt: time.Now().Add(time.Minute), hasExpiry: true}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			h := updatableSource(t, test.addOrigin)
			h.mu.Lock()
			test.prepare(h)
			h.mu.Unlock()
			h.installOfficialUpdates(context.Background())
			if got := installedVersion(t, h); got != "1.0.0" {
				t.Fatalf("installed version = %s", got)
			}
		})
	}
}

func TestLoadRestoresMissingRegistryIdentity(t *testing.T) {
	h := newTestHost(t)
	installFixture(t, h, startRegistry(t, pluginSource, nil))
	path := filepath.Join(h.dataRoot, "state.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state hostState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	stored := state.Sources["fixture"]
	stored.RegistryID, stored.PackageID = "", ""
	state.Sources["fixture"] = stored
	if data, err = json.Marshal(state); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.load(); err != nil {
		t.Fatal(err)
	}
	stored, _ = h.StoredSource("fixture")
	if stored.RegistryID != "org.test.registry" || stored.PackageID != "org.test.fixture" {
		t.Fatalf("registry identity = %q/%q", stored.RegistryID, stored.PackageID)
	}
}

func TestCancelledRefreshDoesNotWaitForAnother(t *testing.T) {
	h := newTestHost(t)
	h.refreshing <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.RefreshRegistries(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("refresh during another = %v", err)
	}
}
