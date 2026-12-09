package separator

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/ulikunitz/xz"
)

func TestWAVWriterProducesCanonicalPCM(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.wav")
	if err := WriteWAV(p, []float32{0, 0.5, -0.5, 1}, 44100, 2); err != nil {
		t.Fatal(err)
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	if len(b) != 44+8 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		t.Fatalf("invalid wav len=%d", len(b))
	}
}

func writeZip(t *testing.T, name string, files map[string]string) {
	t.Helper()
	f, e := os.Create(name)
	if e != nil {
		t.Fatal(e)
	}
	zw := zip.NewWriter(f)
	for path, contents := range files {
		w, e := zw.Create(path)
		if e != nil {
			t.Fatal(e)
		}
		_, _ = w.Write([]byte(contents))
	}
	if e = zw.Close(); e != nil {
		t.Fatal(e)
	}
	_ = f.Close()
}

func TestArchiveExtractionRejectsTraversal(t *testing.T) {
	zp := filepath.Join(t.TempDir(), "bad.zip")
	writeZip(t, zp, map[string]string{"../evil": "x"})
	err := extractArchive(zp, zp, filepath.Join(t.TempDir(), "out"))
	if err == nil {
		t.Fatal("expected traversal rejection")
	}
}

func TestArchiveExtractionExtractsNestedArchive(t *testing.T) {
	zp := filepath.Join(t.TempDir(), "good.zip")
	writeZip(t, zp, map[string]string{"root/a.txt": "ok"})
	dest := filepath.Join(t.TempDir(), "out")
	err := extractArchive(zp, zp, dest)
	if err != nil {
		t.Fatal(err)
	}
	b, e := os.ReadFile(filepath.Join(dest, "root", "a.txt"))
	if e != nil || string(b) != "ok" {
		t.Fatalf("content %q %v", b, e)
	}
}

func TestArchiveExtractionSupportsTarXZ(t *testing.T) {
	var buf bytes.Buffer
	xw, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(xw)
	if err := tw.WriteHeader(&tar.Header{Name: "root/model.bin", Mode: 0o644, Size: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("ok")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "x.tar.xz")
	if err := os.WriteFile(archive, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "out")
	if err := extractArchive(archive, "x.tar.xz", dest); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dest, "root", "model.bin"))
	if err != nil || string(b) != "ok" {
		t.Fatalf("content %q %v", b, err)
	}
}
