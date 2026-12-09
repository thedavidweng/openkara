package separator

import (
	"math"
	"testing"
)

func TestChunkScheduleMatchesContract(t *testing.T) {
	h, n := ChunkSchedule(1000, 343980)
	if h != 1000 || n != 1 {
		t.Fatalf("short: hop=%d chunks=%d", h, n)
	}
	h, n = ChunkSchedule(343980, 343980)
	if h != 343980 || n != 1 {
		t.Fatalf("exact: hop=%d chunks=%d", h, n)
	}
	h, n = ChunkSchedule(343981, 343980)
	if h != 171990 || n != 3 {
		t.Fatalf("long: hop=%d chunks=%d", h, n)
	}
}

func TestOLAHannCOLA(t *testing.T) {
	n := 4096
	w := OLAHannWindow(n)
	for i := 0; i < n/2; i++ {
		sum := w[i]*w[i] + w[i+n/2]*w[i+n/2]
		if math.Abs(float64(sum-1)) > 1e-5 {
			t.Fatalf("COLA at %d: %f", i, sum)
		}
	}
}

func TestOLAReconstructsOverlappedChunks(t *testing.T) {
	const chunk = 2048
	const total = chunk + chunk/2 + 100
	const channels = 2
	hop, chunks := ChunkSchedule(total, chunk)
	w := OLAHannWindow(chunk)
	src := make([]float32, total*channels)
	for f := 0; f < total; f++ {
		v := float32(math.Sin(float64(f) * .01))
		src[f*2] = v
		src[f*2+1] = v * .5
	}
	parts := make([][]float32, 0, chunks)
	for i := 0; i < chunks; i++ {
		start := i * hop
		frames := min(chunk, total-start)
		part := make([]float32, frames*channels)
		copy(part, src[start*channels:(start+frames)*channels])
		parts = append(parts, part)
	}
	got, err := ReconstructOverlapped(parts, chunk, hop, total, channels, w)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(src) {
		t.Fatalf("len %d want %d", len(got), len(src))
	}
	maxe := float64(0)
	for i := range src {
		d := math.Abs(float64(got[i] - src[i]))
		if d > maxe {
			maxe = d
		}
	}
	if maxe > 2e-6 {
		t.Fatalf("max reconstruction error %g", maxe)
	}
}

func TestOLARingSinkErrorDoesNotAdvance(t *testing.T) {
	r := NewOlaRing(2, 1024, 512, 1024)
	w := OLAHannWindow(1024)
	chunk := make([]float32, 1024*2)
	boom := errorString("boom")
	if err := r.AddChunk(0, 512, chunk, w, func([]float32) error { return boom }); err != nil {
		t.Fatal(err)
	}
	if err := r.FlushFinalized(128, func([]float32) error { return boom }); err == nil {
		t.Fatal("expected sink error")
	}
	if r.FlushedFrames() != 0 {
		t.Fatalf("advanced after sink error to %d", r.FlushedFrames())
	}
}

type errorString string

func (e errorString) Error() string { return string(e) }

func (r *OlaRing) FlushedFrames() int { return r.flushedFrame }

// ReconstructOverlapped is a small whole-buffer helper used by tests and by
// callers validating chunk geometry. Production output uses OlaRing directly.
func ReconstructOverlapped(chunks [][]float32, chunkSize, hopSize, totalFrames, channels int, window []float32) ([]float32, error) {
	ring := NewOlaRing(channels, chunkSize, hopSize, totalFrames)
	out := make([]float32, 0, totalFrames*channels)
	appendSink := func(pcm []float32) error {
		out = append(out, pcm...)
		return nil
	}
	for i, chunk := range chunks {
		start := i * hopSize
		frames := len(chunk) / channels
		if err := ring.AddChunk(start, frames, chunk, window, appendSink); err != nil {
			return nil, err
		}
		if err := ring.FlushFinalized(start, appendSink); err != nil {
			return nil, err
		}
	}
	if err := ring.FlushAll(appendSink); err != nil {
		return nil, err
	}
	return out, nil
}
