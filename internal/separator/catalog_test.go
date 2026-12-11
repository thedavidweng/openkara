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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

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
	active, err := installRuntime(context.Background(), server.Client(), app, rt, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if active.ArtifactID != "runtime-test" || readActiveRuntime(app) == nil {
		t.Fatalf("active %#v", active)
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
