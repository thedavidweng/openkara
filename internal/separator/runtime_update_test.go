package separator

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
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

	if err := svc.applyRuntimeUpdatePolicy(context.Background(), config.UpdateNotify, runtimeUpdateCatalog(rt)); err != nil {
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
	if err := svc.applyRuntimeUpdatePolicy(context.Background(), config.UpdateNotify, runtimeUpdateCatalog(rt)); err != nil {
		t.Fatal(err)
	}

	writeActiveRuntimeFixture(t, app, rt.ArtifactID, rt.Runtime.Version, rt.ArchiveDigest)
	if err := svc.applyRuntimeUpdatePolicy(context.Background(), config.UpdateAutoDownload, runtimeUpdateCatalog(rt)); err != nil {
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

	if err := svc.applyRuntimeUpdatePolicy(context.Background(), config.UpdateAutoDownload, runtimeUpdateCatalog(rt)); err != nil {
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

// setCommittedRuntime marks path as the engine this process loaded.
func setCommittedRuntime(t *testing.T, path string) {
	t.Helper()
	ortProcessState.Lock()
	defer ortProcessState.Unlock()
	old := ortProcessState.committedPath
	ortProcessState.committedPath = path
	t.Cleanup(func() {
		ortProcessState.Lock()
		defer ortProcessState.Unlock()
		ortProcessState.committedPath = old
	})
}

func TestDeleteLoadedEngineThenReinstall(t *testing.T) {
	app := t.TempDir()
	var client *http.Client
	rt := runtimeArtifactFixture(t, "runtime-new", "2.0", &client)
	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: client, CommitRuntime: func(string, model.ExecutionProvider, string) error { return nil }})
	if err := svc.installRuntimeWithStatus(context.Background(), rt, nil); err != nil {
		t.Fatal(err)
	}
	setCommittedRuntime(t, readActiveRuntime(app).libraryPath(app))
	if err := svc.DeleteRuntime(context.Background()); err != nil {
		t.Fatalf("deleting the loaded engine: %v", err)
	}
	if status, _ := svc.RuntimeBootstrapStatus(context.Background()); status.State != model.RuntimeMissing {
		t.Fatalf("status after deletion %#v", status)
	}
	if err := svc.installRuntimeWithStatus(context.Background(), rt, nil); err != nil {
		t.Fatal(err)
	}
	if status, _ := svc.RuntimeBootstrapStatus(context.Background()); status.State != model.RuntimeReady {
		t.Fatalf("status after reinstall %#v", status)
	}
}

func TestInstallReplacesEngineThatFailedToLoad(t *testing.T) {
	app := t.TempDir()
	var client *http.Client
	rt := runtimeArtifactFixture(t, "runtime-new", "2.0", &client)
	// The record matches the catalog, but the library is damaged.
	writeActiveRuntimeFixture(t, app, rt.ArtifactID, rt.Runtime.Version, rt.ArchiveDigest)
	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: client, CommitRuntime: func(path string, _ model.ExecutionProvider, _ string) error {
		if data, err := os.ReadFile(path); err != nil || string(data) != "new runtime" {
			return errors.New("damaged")
		}
		return nil
	}})
	if err := svc.probeActiveRuntime(); err == nil {
		t.Fatal("damaged engine loaded")
	}
	if err := svc.installRuntimeWithStatus(context.Background(), rt, nil); err != nil {
		t.Fatal(err)
	}
	if status, _ := svc.RuntimeBootstrapStatus(context.Background()); status.State != model.RuntimeReady {
		t.Fatalf("status %#v", status)
	}
}

func TestStartupRemovesInstallLeftovers(t *testing.T) {
	app := t.TempDir()
	partial := filepath.Join(app, "models", "download-1")
	orphan := filepath.Join(runtimeDir(app, "runtime-old"), "lib")
	for _, dir := range []string{filepath.Dir(partial), orphan} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(partial, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	removeInstallLeftovers(app)
	for _, name := range []string{partial, orphan} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Errorf("%s remains: %v", name, err)
		}
	}
	writeActiveRuntimeFixture(t, app, "runtime-old", "1.0", digestBytes([]byte("old")))
	removeInstallLeftovers(app)
	if readActiveRuntime(app) == nil {
		t.Error("startup cleanup removed the installed engine")
	}
}

func TestDownloadStopsWhenDataStalls(t *testing.T) {
	old := downloadStallTimeout
	downloadStallTimeout = 50 * time.Millisecond
	defer func() { downloadStallTimeout = old }()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	_, err := downloadVerified(context.Background(), server.Client(), server.URL, 2, digestBytes([]byte("xx")), t.TempDir(), nil)
	if !errors.Is(err, errDownloadStalled) {
		t.Fatalf("error = %v, want a stall", err)
	}
}

func TestSeparationUsesInstalledPartsOffline(t *testing.T) {
	app := t.TempDir()
	writeActiveRuntimeFixture(t, app, "runtime-old", "1.0", digestBytes([]byte("old")))
	contents := []byte("installed model")
	path := managedModelPath(app, model.ModelVariantHtdemucs)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONAtomic(modelMetaPath(path), &modelMeta{ArtifactID: "old", SHA256: digestBytes(contents), Size: uint64(len(contents)), Version: "v0"}); err != nil {
		t.Fatal(err)
	}
	reachedAudio := false
	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: errorHTTPClient{}, LoadPCM: func(context.Context, string) (PCM, error) {
		reachedAudio = true
		return PCM{}, errors.New("stop here")
	}})
	svc.runSeparation(context.Background(), "song", model.StemModeTwo)
	if !reachedAudio {
		t.Fatalf("offline separation did not start: %#v", svc.statuses["song"].Error)
	}
}

func TestBatchStopsWhenTheEngineCannotBeInstalled(t *testing.T) {
	svc := NewService(ServiceOptions{AppDataDir: t.TempDir(), HTTPClient: errorHTTPClient{}})
	installs := 0
	svc.SetHooks(Hooks{Runtime: func(status model.RuntimeStatus) {
		if status.State == model.RuntimeFailed {
			installs++
		}
	}})
	svc.batch = model.BatchSeparationStatus{Total: 3}
	svc.runBatch(context.Background(), []string{"a", "b", "c"}, model.StemModeTwo)
	if installs != 1 || svc.batch.Failed != 3 {
		t.Fatalf("install attempts = %d, batch = %+v", installs, svc.batch)
	}
}

func TestUpdateCheckOffersUpdateAfterFailedActivation(t *testing.T) {
	app := t.TempDir()
	writeActiveRuntimeFixture(t, app, "runtime-old", "1.0", digestBytes([]byte("old")))
	var client *http.Client
	rt := runtimeArtifactFixture(t, "runtime-new", "2.0", &client)
	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: client})
	svc.publishRuntimeStatus(model.RuntimeStatus{State: model.RuntimeActivationFailedPreviousRestored})
	if _, err := svc.runtimeUpdateReport(runtimeUpdateCatalog(rt)); err != nil {
		t.Fatal(err)
	}
	if status, _ := svc.RuntimeBootstrapStatus(context.Background()); status.State != model.RuntimeUpdateAvailable {
		t.Fatalf("status %#v", status)
	}
}
