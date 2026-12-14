package audio

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestWaveformFileCache(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	load, save := WaveformFileCache(dir)
	peaks := make([]float32, 24)
	for i := range peaks {
		peaks[i] = float32(i) / 23
	}
	if err := save(ctx, "a/b", 24, model.WaveformData{Peaks: peaks, Buckets: 24}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := load(ctx, "a/b", 24)
	if err != nil || !ok || len(got.Peaks) != 24 || got.Peaks[23] != 1 {
		t.Fatalf("load: %v %v %#v", ok, err, got)
	}
	if err := save(ctx, "a/b", 24, model.WaveformData{Peaks: peaks[:23]}); err == nil {
		t.Fatal("mismatched peaks accepted")
	}
	peaks[0] = 2
	if err := save(ctx, "c", 24, model.WaveformData{Peaks: peaks}); err == nil {
		t.Fatal("out-of-range peak accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "d-24.f32"), []byte{1, 2, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := load(ctx, "d", 24); ok || err != nil {
		t.Fatalf("truncated file must miss: %v %v", ok, err)
	}
}
