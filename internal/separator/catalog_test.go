package separator

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestParseStablePointerReportsUnsupportedSchema(t *testing.T) {
	_, err := ParseStablePointer([]byte(`{"schema_version":"openkara.catalog/channel-v3"}`))
	var unsupported *UnsupportedCatalogFormatError
	if !errors.As(err, &unsupported) || unsupported.Schema != "openkara.catalog/channel-v3" {
		t.Fatalf("error %v %#v", err, unsupported)
	}
}

func TestStableCatalogNotifiesUnsupportedSchema(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(strings.NewReader(`{"schema_version":"openkara.catalog/channel-v3"}`)), Header: make(http.Header)}, nil
	})}
	svc := NewService(ServiceOptions{AppDataDir: t.TempDir(), HTTPClient: client})
	notified := make(chan string, 1)
	svc.SetHooks(Hooks{CatalogUnsupported: func(schema string) { notified <- schema }})
	catalog, err := svc.stableCatalog()
	if err != nil || catalog == nil {
		t.Fatalf("embedded fallback catalog=%#v err=%v", catalog, err)
	}
	select {
	case schema := <-notified:
		if schema != "openkara.catalog/channel-v3" {
			t.Fatalf("schema %q", schema)
		}
	default:
		t.Fatal("unsupported catalog schema was not reported")
	}
}

func catalogRuntimeFixture(artifactID, target string, providers []string, deprecated bool) CatalogRuntime {
	rt := CatalogRuntime{ArtifactID: artifactID, TargetTriple: target}
	rt.Runtime.ExecutionProviders = providers
	rt.Deprecation.Deprecated = deprecated
	return rt
}

func runtimeManifest(runtimes ...CatalogRuntime) *ReleaseManifest {
	var m ReleaseManifest
	m.Artifacts.Runtimes = runtimes
	return &m
}

func TestResolveRuntimeSkipsDeprecatedAndUnsupportedProviders(t *testing.T) {
	manifest := runtimeManifest(
		catalogRuntimeFixture("rt-legacy", "x86_64-pc-windows-msvc", []string{"cpu", "legacy-gpu"}, false),
		catalogRuntimeFixture("rt-deprecated", "x86_64-pc-windows-msvc", []string{"cpu"}, true),
		catalogRuntimeFixture("rt-cpu", "x86_64-pc-windows-msvc", []string{"cpu"}, false),
	)
	rt, err := ResolveRuntime(manifest, "x86_64-pc-windows-msvc")
	if err != nil {
		t.Fatal(err)
	}
	if rt.ArtifactID != "rt-cpu" {
		t.Fatalf("runtime %#v", rt)
	}
	if _, err := ResolveRuntime(runtimeManifest(catalogRuntimeFixture("rt-legacy", "target", []string{"legacy-gpu"}, false)), "target"); err == nil {
		t.Fatal("unsupported legacy provider runtime resolved")
	}
}

func catalogModelFixture(artifactID, variant, tensor string, size uint64, deprecated bool) CatalogModel {
	m := CatalogModel{Variant: variant}
	m.ArtifactID = artifactID
	m.ByteSize = size
	m.Model.TensorInterface = tensor
	m.Deprecation.Deprecated = deprecated
	return m
}

func TestResolveModelSelectsSmallestActiveLoadableDelivery(t *testing.T) {
	var manifest ReleaseManifest
	manifest.Artifacts.Models = []CatalogModel{
		catalogModelFixture("waveform-smaller", "htdemucs", "waveform", 10, false),
		catalogModelFixture("spectral-deprecated", "htdemucs", "spectral-core", 20, true),
		catalogModelFixture("spectral-large", "htdemucs", "spectral-core", 40, false),
		catalogModelFixture("spectral-small", "htdemucs", "spectral-core", 30, false),
	}
	m, err := ResolveModel(&manifest, model.ModelVariantHtdemucs)
	if err != nil {
		t.Fatal(err)
	}
	if m.ArtifactID != "spectral-small" {
		t.Fatalf("model %#v", m)
	}
}

func TestParseStablePointerAcceptsV1AndV2Schemas(t *testing.T) {
	for _, schema := range []string{"openkara.catalog/channel-v1", "openkara.catalog/channel-v2"} {
		if _, err := ParseStablePointer([]byte(`{"schema_version":"` + schema + `","channel":"stable","generation":1,"release_id":"r","release_manifest_url":"https://example.com/m.json","release_manifest_sha256":"` + digestBytes([]byte("m")) + `","release_manifest_size":1}`)); err != nil {
			t.Fatalf("%s: %v", schema, err)
		}
	}
}

func TestEmbeddedCatalogResolvesLoadableModels(t *testing.T) {
	c, err := EmbeddedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if c.Generation == 0 || c.ReleaseID == "" {
		t.Fatal("empty release identity")
	}
	for _, v := range []model.ModelVariant{model.ModelVariantHtdemucs, model.ModelVariantHtdemucsFT} {
		m, err := ResolveModel(&c.Manifest, v)
		if err != nil {
			t.Fatal(err)
		}
		if !m.IsDirectModel() || m.ByteSize == 0 || !validSHA256(m.ArchiveDigest) {
			t.Fatalf("invalid direct model artifact %#v", m.catalogArtifact)
		}
	}
	if rt, err := ResolveRuntime(&c.Manifest, CurrentTargetTriple()); err != nil || rt.ArtifactID == "" {
		t.Fatalf("runtime %v %#v", err, rt)
	}
}

func digestBytes(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

func tgzArchive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func serveBytes(t *testing.T, body []byte) (*httptest.Server, string) {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(server.Close)
	return server, digestBytes(body)
}

func TestRuntimeDownloadVerifyExtractAndActivate(t *testing.T) {
	library := []byte("fake ort")
	libraryName := ORTRuntimeFilename()
	if libraryName == "libonnxruntime.dylib" {
		libraryName = "libonnxruntime.1.32.0.dylib"
	} else if libraryName == "libonnxruntime.so" {
		libraryName = "libonnxruntime.so.1.32.0"
	}
	libraryPath := "root/lib/" + libraryName
	archive := tgzArchive(t, map[string][]byte{libraryPath: library})
	server, archiveSHA := serveBytes(t, archive)
	rt := &CatalogRuntime{ArtifactID: "runtime-test", Filename: "runtime.tar.gz", ByteSize: uint64(len(archive)), ArchiveDigest: archiveSHA, DownloadURL: server.URL, ExtractedFileDigests: map[string]struct{}{libraryPath: {}}}
	rt.Runtime.Version = "test"
	app := t.TempDir()
	candidate, err := installRuntime(context.Background(), server.Client(), app, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if candidate.ArtifactID != "runtime-test" || readCandidateRuntime(app) == nil || readActiveRuntime(app) != nil {
		t.Fatalf("candidate %#v", candidate)
	}
	active, err := activateCandidateRuntime(app)
	if err != nil || active.ArtifactID != "runtime-test" || readActiveRuntime(app) == nil {
		t.Fatalf("active %#v err %v", active, err)
	}
	if got, err := os.ReadFile(active.libraryPath(app)); err != nil || !bytes.Equal(got, library) {
		t.Fatalf("library %q %v", got, err)
	}
	if err := deleteRuntimeFiles(app); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(app, "runtimes")); !os.IsNotExist(err) {
		t.Fatal("runtime directory remained")
	}
}

func TestModelInstallWritesCanonicalPathAndMeta(t *testing.T) {
	modelBytes := []byte("fake onnx model")
	server, sha := serveBytes(t, modelBytes)
	d := &modelDownload{Variant: model.ModelVariantHtdemucs, ArtifactID: "model-test", Tag: "v1", DownloadURL: server.URL, SHA256: sha, Size: uint64(len(modelBytes))}
	app := t.TempDir()
	if err := installModel(context.Background(), server.Client(), app, d, 9, nil); err != nil {
		t.Fatal(err)
	}
	path := managedModelPath(app, d.Variant)
	if filepath.Base(path) != "htdemucs.onnx" {
		t.Fatalf("path %s", path)
	}
	meta := readModelMeta(path)
	if meta == nil || meta.ArtifactID != "model-test" || meta.Generation != 9 || !modelFileValid(path, meta) {
		t.Fatalf("meta %#v", meta)
	}
	if err := installModel(context.Background(), server.Client(), app, d, 9, nil); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadRejectsDigestMismatch(t *testing.T) {
	server, _ := serveBytes(t, []byte("x"))
	bad := fmt.Sprintf("%064x", 0)
	if _, err := downloadVerified(context.Background(), server.Client(), server.URL, 1, bad, t.TempDir(), nil); err == nil {
		t.Fatal("digest mismatch accepted")
	}
}

func TestCatalogSchemaCompatibilityAndUnsupportedError(t *testing.T) {
	pointer := []byte(`{"schema_version":"openkara.catalog/channel-v1","channel":"stable","generation":1,"release_id":"r1","release_manifest_url":"https://example.test/manifest.json","release_manifest_sha256":"` + digestBytes([]byte("x")) + `","release_manifest_size":1}`)
	if _, err := ParseStablePointer(pointer); err != nil {
		t.Fatalf("v1 pointer rejected: %v", err)
	}

	future := []byte(`{"schema_version":"openkara.catalog/channel-v3"}`)
	_, err := ParseStablePointer(future)
	var unsupported *UnsupportedCatalogFormatError
	if !errors.As(err, &unsupported) || unsupported.Schema != "openkara.catalog/channel-v3" {
		t.Fatalf("unsupported pointer error = %#v (%v)", unsupported, err)
	}
}

func TestRuntimeUpdateDownloadStagesCandidateWithoutReplacingActive(t *testing.T) {
	app := t.TempDir()
	oldLibrary := filepath.Join(runtimeDir(app, "runtime-old"), "lib", ORTRuntimeFilename())
	if err := os.MkdirAll(filepath.Dir(oldLibrary), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldLibrary, []byte("old runtime"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := &activeRuntime{ArtifactID: "runtime-old", Version: "1.0", Library: filepath.ToSlash(filepath.Join("lib", ORTRuntimeFilename())), ArchiveSHA256: digestBytes([]byte("old archive"))}
	if err := writeJSONAtomic(activeRuntimePath(app), old); err != nil {
		t.Fatal(err)
	}
	ortProcessState.Lock()
	ortProcessState.committedPath = oldLibrary
	ortProcessState.Unlock()
	t.Cleanup(func() {
		ortProcessState.Lock()
		ortProcessState.committedPath = ""
		ortProcessState.Unlock()
	})

	newLibrary := "root/lib/" + ORTRuntimeFilename()
	archive := tgzArchive(t, map[string][]byte{newLibrary: []byte("new runtime")})
	server, archiveSHA := serveBytes(t, archive)
	rt := &CatalogRuntime{ArtifactID: "runtime-new", Filename: "runtime.tar.gz", ByteSize: uint64(len(archive)), ArchiveDigest: archiveSHA, DownloadURL: server.URL, ExtractedFileDigests: map[string]struct{}{newLibrary: {}}}
	rt.Runtime.Version = "2.0"
	if _, err := installRuntime(context.Background(), server.Client(), app, rt, nil, nil); err != nil {
		t.Fatal(err)
	}
	if active := readActiveRuntime(app); active == nil || active.ArtifactID != "runtime-old" {
		t.Fatalf("active runtime changed to %#v", active)
	}
	candidate := readCandidateRuntime(app)
	if candidate == nil || candidate.ArtifactID != "runtime-new" {
		t.Fatalf("candidate %#v", candidate)
	}
	if _, err := os.Stat(oldLibrary); err != nil {
		t.Fatalf("previous runtime was removed: %v", err)
	}
}

func TestActivateCandidateRuntimeRestartsIntoCandidateOnce(t *testing.T) {
	app := t.TempDir()
	for _, artifact := range []string{"runtime-old", "runtime-new"} {
		library := filepath.Join(runtimeDir(app, artifact), "lib", ORTRuntimeFilename())
		if err := os.MkdirAll(filepath.Dir(library), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(library, []byte(artifact), 0o644); err != nil {
			t.Fatal(err)
		}
		record := &activeRuntime{ArtifactID: artifact, Version: artifact, Library: filepath.ToSlash(filepath.Join("lib", ORTRuntimeFilename())), ArchiveSHA256: digestBytes([]byte(artifact))}
		path := activeRuntimePath(app)
		if artifact == "runtime-new" {
			path = candidateRuntimePath(app)
		}
		if err := writeJSONAtomic(path, record); err != nil {
			t.Fatal(err)
		}
	}
	activated, err := activateCandidateRuntime(app)
	if err != nil {
		t.Fatal(err)
	}
	if activated.ArtifactID != "runtime-new" || readActiveRuntime(app).ArtifactID != "runtime-new" {
		t.Fatalf("activated %#v active %#v", activated, readActiveRuntime(app))
	}
	if readCandidateRuntime(app) != nil {
		t.Fatal("candidate record remained")
	}
	if _, err := os.Stat(runtimeDir(app, "runtime-old")); !os.IsNotExist(err) {
		t.Fatalf("previous runtime remained: %v", err)
	}
}
