package separator

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func writeActiveRuntimeFixture(t *testing.T, appDataDir, artifactID, version, archiveSHA string) {
	t.Helper()
	library := filepath.Join("lib", ORTRuntimeFilename())
	path := filepath.Join(runtimeDir(appDataDir, artifactID), filepath.FromSlash(library))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("old runtime"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONAtomic(activeRuntimePath(appDataDir), &activeRuntime{ArtifactID: artifactID, Version: version, Library: filepath.ToSlash(library), ArchiveSHA256: archiveSHA}); err != nil {
		t.Fatal(err)
	}
}

func runtimeUpdateCatalog(rt *CatalogRuntime) *VerifiedCatalog {
	manifest := ReleaseManifest{SchemaVersion: releaseSchemaV2, Generation: 2, ReleaseID: "release-test"}
	manifest.Artifacts.Runtimes = []CatalogRuntime{*rt}
	return verifiedCatalog(&manifest)
}

func runtimeArtifactFixture(t *testing.T, artifactID, version string, client **http.Client) *CatalogRuntime {
	t.Helper()
	libraryName := ORTRuntimeFilename()
	if libraryName == "libonnxruntime.dylib" {
		libraryName = "libonnxruntime.1.32.0.dylib"
	} else if libraryName == "libonnxruntime.so" {
		libraryName = "libonnxruntime.so.1.32.0"
	}
	libraryPath := "root/lib/" + libraryName
	archive := tgzArchive(t, map[string][]byte{libraryPath: []byte("new runtime")})
	server, archiveSHA := serveBytes(t, archive)
	*client = server.Client()
	rt := &CatalogRuntime{TargetTriple: CurrentTargetTriple(), ArtifactID: artifactID, Filename: "runtime.tar.gz", ByteSize: uint64(len(archive)), ArchiveDigest: archiveSHA, DownloadURL: server.URL, ExtractedFileDigests: map[string]struct{}{libraryPath: {}}}
	rt.Runtime.Version = version
	return rt
}

func TestRuntimeUpdateCheckNotifyMarksReadyRuntime(t *testing.T) {
	app := t.TempDir()
	writeActiveRuntimeFixture(t, app, "runtime-old", "1.0", digestBytes([]byte("old")))
	var client *http.Client
	rt := runtimeArtifactFixture(t, "runtime-new", "2.0", &client)
	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: client, CommitRuntime: func(string, model.ExecutionProvider, string) error { return nil }})
	var events []model.RuntimeStatus
	svc.SetHooks(Hooks{Runtime: func(status model.RuntimeStatus) { events = append(events, status) }})

	if err := svc.runRuntimeUpdateCheck(context.Background(), runtimeUpdateCatalog(rt), false); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("events %#v", events)
	}
	if events[0].State != model.RuntimeUpdateAvailable || events[0].Version != "1.0" {
		t.Fatalf("status %#v", events[0])
	}
	if active := readActiveRuntime(app); active == nil || active.ArtifactID != "runtime-old" {
		t.Fatalf("notify changed active runtime: %#v", active)
	}
}

func TestRuntimeUpdateCheckSkipsMissingAndCurrentRuntime(t *testing.T) {
	app := t.TempDir()
	var client *http.Client
	rt := runtimeArtifactFixture(t, "runtime-new", "2.0", &client)
	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: client, CommitRuntime: func(string, model.ExecutionProvider, string) error { return nil }})
	called := false
	svc.SetHooks(Hooks{Runtime: func(model.RuntimeStatus) { called = true }})
	if err := svc.runRuntimeUpdateCheck(context.Background(), runtimeUpdateCatalog(rt), false); err != nil {
		t.Fatal(err)
	}

	writeActiveRuntimeFixture(t, app, rt.ArtifactID, rt.Runtime.Version, rt.ArchiveDigest)
	if err := svc.runRuntimeUpdateCheck(context.Background(), runtimeUpdateCatalog(rt), true); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("runtime update check published or downloaded without an update")
	}
}

func TestRuntimeUpdateCheckAutoDownloadStagesCandidate(t *testing.T) {
	app := t.TempDir()
	writeActiveRuntimeFixture(t, app, "runtime-old", "1.0", digestBytes([]byte("old")))
	var client *http.Client
	rt := runtimeArtifactFixture(t, "runtime-new", "2.0", &client)
	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: client, CommitRuntime: func(string, model.ExecutionProvider, string) error { return nil }})
	var events []model.RuntimeStatus
	svc.SetHooks(Hooks{Runtime: func(status model.RuntimeStatus) { events = append(events, status) }})

	if err := svc.runRuntimeUpdateCheck(context.Background(), runtimeUpdateCatalog(rt), true); err != nil {
		t.Fatal(err)
	}
	if active := readActiveRuntime(app); active == nil || active.ArtifactID != "runtime-new" {
		t.Fatalf("active %#v", active)
	}
	if len(events) < 2 {
		t.Fatalf("events %#v", events)
	}
	if events[0].State != model.RuntimeDownloadingCandidate {
		t.Fatalf("initial state %#v", events[0])
	}
	final := events[len(events)-1]
	// No runtime is loaded in this process, so the new one activates without a restart.
	if final.State != model.RuntimeReady || final.Version != "2.0" {
		t.Fatalf("final state %#v", final)
	}
}

func TestRuntimeUpdateReportMarksLifecycleUpdateAvailable(t *testing.T) {
	app := t.TempDir()
	writeActiveRuntimeFixture(t, app, "runtime-old", "1.0", digestBytes([]byte("old")))
	var client *http.Client
	rt := runtimeArtifactFixture(t, "runtime-new", "2.0", &client)
	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: client, CommitRuntime: func(string, model.ExecutionProvider, string) error { return nil }})
	var events []model.RuntimeStatus
	svc.SetHooks(Hooks{Runtime: func(status model.RuntimeStatus) { events = append(events, status) }})

	report, err := svc.runtimeUpdateReport(runtimeUpdateCatalog(rt))
	if err != nil {
		t.Fatal(err)
	}
	if report.State != model.ModelUpdateAvailable || !report.RestartRequired {
		t.Fatalf("report %#v", report)
	}
	if len(events) != 1 || events[0].State != model.RuntimeUpdateAvailable {
		t.Fatalf("events %#v", events)
	}
	status, err := svc.RuntimeBootstrapStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.State != model.RuntimeUpdateAvailable {
		t.Fatalf("cached status %#v", status)
	}
}

func TestBootstrapModelIfMissingOnlyDownloadsPendingActiveModel(t *testing.T) {
	for _, tc := range []struct {
		state model.ModelBootstrapState
		want  bool
	}{{model.ModelBootstrapPending, true}, {model.ModelBootstrapReady, false}, {model.ModelBootstrapOutdated, false}} {
		t.Run(string(tc.state), func(t *testing.T) {
			svc := NewService(ServiceOptions{AppDataDir: t.TempDir(), ModelVariant: model.ModelVariantHtdemucsFT})
			svc.publishModelBootstrap(model.ModelBootstrapStatus{State: tc.state})
			calls := 0
			err := svc.bootstrapModelIfMissing(context.Background(), func(variant model.ModelVariant) error {
				calls++
				if variant != model.ModelVariantHtdemucsFT {
					t.Fatalf("variant %s", variant)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if (calls == 1) != tc.want {
				t.Fatalf("calls %d, want download %v", calls, tc.want)
			}
		})
	}
}

// offlineCatalogClient serves artifacts while the published catalog is unreachable.
type offlineCatalogClient struct{ client *http.Client }

func (c offlineCatalogClient) Do(req *http.Request) (*http.Response, error) {
	if req.URL.String() == StablePointerURL {
		return nil, errors.New("offline")
	}
	return c.client.Do(req)
}

func TestEnsureModelInstallsMissingEngine(t *testing.T) {
	var client *http.Client
	rt := runtimeArtifactFixture(t, "runtime-new", "2.0", &client)
	catalog := runtimeUpdateCatalog(rt)
	catalog.Generation = 1 << 40
	contents := []byte("fake onnx model")
	server, sha := serveBytes(t, contents)
	mm := CatalogModel{Variant: string(model.ModelVariantHtdemucs)}
	mm.ArtifactID, mm.Filename, mm.ByteSize, mm.ArchiveDigest, mm.DownloadURL = "model-test", "model.onnx", uint64(len(contents)), sha, server.URL
	mm.Model.TensorInterface = "spectral-core"
	catalog.Manifest.Artifacts.Models = []CatalogModel{mm}

	for _, loadErr := range []error{nil, errors.New("incompatible")} {
		app := t.TempDir()
		svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: offlineCatalogClient{client}, CommitRuntime: func(string, model.ExecutionProvider, string) error { return loadErr }})
		svc.catalog = catalog
		if err := svc.EnsureModel(context.Background(), model.ModelVariantHtdemucs); err != nil {
			t.Fatalf("engine load error %v failed the model install: %v", loadErr, err)
		}
		if status := svc.CurrentModelBootstrapStatus(); status.State != model.ModelBootstrapReady {
			t.Fatalf("model status %#v", status)
		}
		want := model.RuntimeReady
		if loadErr != nil {
			want = model.RuntimeFailed
		}
		if status, _ := svc.RuntimeBootstrapStatus(context.Background()); status.State != want {
			t.Fatalf("engine status = %q, want %q", status.State, want)
		}
	}
}

func TestUpdateChecksReportUnreachableCatalog(t *testing.T) {
	svc := NewService(ServiceOptions{AppDataDir: t.TempDir(), HTTPClient: offlineCatalogClient{}})
	if _, err := svc.RuntimeUpdateReport(context.Background()); err == nil {
		t.Error("engine update check passed offline")
	}
	if _, err := svc.ModelUpdateReport(context.Background()); err == nil {
		t.Error("model update check passed offline")
	}
}
