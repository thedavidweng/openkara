package separator

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func makeTestStereoSegment(frames int) []float32 {
	x := make([]float32, Channels*frames)
	for i := 0; i < frames; i++ {
		v := float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/SampleRate))
		x[i] = v
		x[frames+i] = v * 0.8
	}
	return x
}

func BenchmarkSTFT_Spec_Segment(b *testing.B) {
	plans := NewSpectralPlans()
	x := makeTestStereoSegment(SegmentFrames)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := plans.Spec(x, Channels, SegmentFrames); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSTFT_ISpec_Segment(b *testing.B) {
	plans := NewSpectralPlans()
	x := makeTestStereoSegment(SegmentFrames)
	spec, err := plans.Spec(x, Channels, SegmentFrames)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := plans.ISpec(spec, Channels, SegmentFrames); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOLA_AddChunk(b *testing.B) {
	hop, _ := ChunkSchedule(SegmentFrames*4, SegmentFrames)
	win := OLAHannWindow(SegmentFrames)
	chunk := make([]float32, SegmentFrames*Channels)
	for i := range chunk {
		chunk[i] = 0.25
	}
	sink := func([]float32) error { return nil }
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ring := NewOlaRing(Channels, SegmentFrames, hop, SegmentFrames*2)
		if err := ring.AddChunk(0, SegmentFrames, chunk, win, sink); err != nil {
			b.Fatal(err)
		}
		if err := ring.AddChunk(hop, SegmentFrames, chunk, win, sink); err != nil {
			b.Fatal(err)
		}
		if err := ring.FlushAll(sink); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEncodeStemOgg(b *testing.B) {
	dir := b.TempDir()
	wavPath := filepath.Join(dir, "stem.wav")
	outPath := filepath.Join(dir, "stem.ogg")
	frames := SampleRate * 2
	pcm := make([]byte, frames*Channels*2)
	for frame := 0; frame < frames; frame++ {
		v := int16(12000 * math.Sin(2*math.Pi*440*float64(frame)/SampleRate))
		for channel := 0; channel < Channels; channel++ {
			binary.LittleEndian.PutUint16(pcm[(frame*Channels+channel)*2:], uint16(v))
		}
	}
	f, err := os.Create(wavPath)
	if err != nil {
		b.Fatal(err)
	}
	if err := writeWAVHeader(f, uint32(len(pcm)), SampleRate, Channels); err != nil {
		b.Fatal(err)
	}
	if _, err := f.Write(pcm); err != nil {
		b.Fatal(err)
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := encodeOggFromWAV(wavPath, outPath); err != nil {
			b.Fatal(err)
		}
	}
}
