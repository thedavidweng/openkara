package audio

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

type testNativeOpener struct {
	data []byte
	meta nativemedia.Meta
}

func (o testNativeOpener) OpenNativeMedia(ctx context.Context, _ nativemedia.OpenRequest) (nativemedia.Object, error) {
	return nativemedia.NewProgressiveReader(ctx, nativemedia.ProgressiveOptions{
		MemoryOnly: true,
		Meta:       o.meta,
	}, func(_ context.Context, write func([]byte) error) error {
		return write(o.data)
	})
}

func TestPlayStreamDecodesNativeMediaPreview(t *testing.T) {
	wavPath := filepath.Join(t.TempDir(), "tone.wav")
	samples := make([]float32, 4410*2)
	for i := range samples {
		samples[i] = 0.25
	}
	writeTestWAV(t, wavPath, PCM{SampleRate: 44100, Channels: 2, Samples: samples})
	wavBytes, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}

	opener := testNativeOpener{
		data: wavBytes,
		meta: nativemedia.Meta{ContentType: "audio/wav", FileExtension: "wav", Codec: "wav", SizeBytes: int64(len(wavBytes))},
	}
	engine := NewEngine(MapSongResolver{}, WithNativeMediaOpener(opener))
	defer engine.Close()

	preview := model.StreamingPreview{
		SourceID:      "itunes",
		RemoteTrackID: "local:1",
		Title:         "Local Tone",
		Artist:        "Test Artist",
		Native: &model.NativeMediaDescriptor{
			Backend:       "itunes",
			Ref:           "local:1",
			FileExtension: "wav",
			Codec:         "wav",
		},
	}
	if err := engine.PlayStream(context.Background(), preview); err != nil {
		t.Fatalf("PlayStream native media failed: %v", err)
	}
	snap, err := engine.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.SongID == nil || *snap.SongID != model.StreamingQueueID("itunes", "local:1") {
		t.Fatalf("unexpected playing song ID: %+v", snap.SongID)
	}
}
