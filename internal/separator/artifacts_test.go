package separator

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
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

func TestArchiveExtractionRejectsTraversal(t *testing.T) {
	zp := filepath.Join(t.TempDir(), "bad.zip")
	f, e := os.Create(zp)
	if e != nil {
		t.Fatal(e)
	}
	zw := zip.NewWriter(f)
	w, e := zw.Create("../evil")
	if e != nil {
		t.Fatal(e)
	}
	_, _ = w.Write([]byte("x"))
	if e = zw.Close(); e != nil {
		t.Fatal(e)
	}
	_ = f.Close()
	_, err := ExtractArchiveSafely(zp, ArchiveZip, filepath.Join(t.TempDir(), "out"))
	if err == nil {
		t.Fatal("expected traversal rejection")
	}
}

func TestArchiveExtractionStripsSharedRootAndExtracts(t *testing.T) {
	zp := filepath.Join(t.TempDir(), "good.zip")
	f, e := os.Create(zp)
	if e != nil {
		t.Fatal(e)
	}
	zw := zip.NewWriter(f)
	w, e := zw.Create("root/a.txt")
	if e != nil {
		t.Fatal(e)
	}
	_, _ = w.Write([]byte("ok"))
	if e = zw.Close(); e != nil {
		t.Fatal(e)
	}
	_ = f.Close()
	dest := filepath.Join(t.TempDir(), "out")
	files, err := ExtractArchiveSafely(zp, ArchiveZip, dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0] != "a.txt" {
		t.Fatalf("files %#v", files)
	}
	b, e := os.ReadFile(filepath.Join(dest, "a.txt"))
	if e != nil || string(b) != "ok" {
		t.Fatalf("content %q %v", b, e)
	}
}
