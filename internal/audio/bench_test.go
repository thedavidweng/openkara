package audio

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func makeSineStereoPCM(rate, seconds int) PCM {
	frames := rate * seconds
	s := make([]float32, frames*2)
	for i := 0; i < frames; i++ {
		v := float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
		s[i*2] = v
		s[i*2+1] = v * 0.9
	}
	return PCM{SampleRate: rate, Channels: 2, Samples: s}
}

func writeBenchWAV(tb testing.TB, path string, rate, seconds int) {
	tb.Helper()
	frames := rate * seconds
	dataBytes := uint32(frames * 2 * 2)
	buf := make([]byte, 44+dataBytes)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 36+dataBytes)
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 2)
	binary.LittleEndian.PutUint32(buf[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(rate*4))
	binary.LittleEndian.PutUint16(buf[32:34], 4)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], dataBytes)
	off := 44
	for i := 0; i < frames; i++ {
		v := int16(16000 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
		binary.LittleEndian.PutUint16(buf[off:off+2], uint16(v))
		binary.LittleEndian.PutUint16(buf[off+2:off+4], uint16(v))
		off += 4
	}
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		tb.Fatal(err)
	}
}

func BenchmarkMixerRead_4Stems_1024(b *testing.B) {
	pcm := makeSineStereoPCM(44100, 10)
	tracks := []StemTrack{
		{Role: StemRoleVocals, PCM: pcm, Volume: 0.8},
		{Role: StemRoleDrums, PCM: pcm, Volume: 1.0},
		{Role: StemRoleBass, PCM: pcm, Volume: 1.0},
		{Role: StemRoleOther, PCM: pcm, Volume: 0.9},
	}
	mixer, err := NewMixer(tracks)
	if err != nil {
		b.Fatal(err)
	}
	mixer.SetEQEnabled(true)
	_ = mixer.SetEQGains([5]float32{2, -1, 0, 1.5, 3})
	buf := make([]float32, 1024*2)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := mixer.Read(buf); err != nil {
			_ = mixer.SetPosition(0)
		}
	}
}

func BenchmarkMixerRead_PitchTempo_1024(b *testing.B) {
	pcm := makeSineStereoPCM(44100, 10)
	mixer, err := NewMixer([]StemTrack{{Role: StemRoleOriginal, PCM: pcm, Volume: 1}})
	if err != nil {
		b.Fatal(err)
	}
	mixer.SetPitchSemitones(2)
	mixer.SetTempoRate(1.15)
	buf := make([]float32, 1024*2)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := mixer.Read(buf); err != nil {
			_ = mixer.SetPosition(0)
		}
	}
}

func BenchmarkResampleSinc_1s_48kTo44k(b *testing.B) {
	pcm := makeSineStereoPCM(48000, 1)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ResampleSinc(pcm.Samples, 2, 48000, 44100); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWaveform_3Min(b *testing.B) {
	pcm := makeSineStereoPCM(44100, 180)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ComputeWaveformPeaks(pcm, 180); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEngineLoad_4Stems_60s(b *testing.B) {
	dir := b.TempDir()
	orig := filepath.Join(dir, "orig.wav")
	voc := filepath.Join(dir, "vocals.wav")
	drm := filepath.Join(dir, "drums.wav")
	bas := filepath.Join(dir, "bass.wav")
	oth := filepath.Join(dir, "other.wav")
	writeBenchWAV(b, orig, 44100, 60)
	for _, p := range []string{voc, drm, bas, oth} {
		data, err := os.ReadFile(orig)
		if err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	factory, _ := NewHeadlessPlayerFactory()
	resolver := MapSongResolver{
		"s1": {Hash: "s1", FilePath: &orig, AudioSourceKind: model.AudioSourceOriginal},
	}
	engine := NewEngine(resolver,
		WithPlayerFactory(factory),
		WithStemResolver(StemResolverFunc(func(context.Context, string) (model.StemPaths, bool, error) {
			return model.StemPaths{Vocals: &voc, Drums: &drm, Bass: &bas, Other: &oth}, true, nil
		})),
	)
	defer engine.Close()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := engine.Load(ctx, "s1", 0, true); err != nil {
			b.Fatal(err)
		}
	}
}

var micReverbBenchmarkSink float32

func BenchmarkMicReverb_1024(b *testing.B) {
	reverb := newMicReverb(44100)
	input := make([]float32, 1024)
	for i := range input {
		input[i] = float32(0.2 * math.Sin(2*math.Pi*440*float64(i)/44100))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		wet := float32(0)
		for _, sample := range input {
			wet += reverb.process(sample)
		}
		micReverbBenchmarkSink = wet
	}
}
