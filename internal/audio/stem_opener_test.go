package audio

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

type nopSeekCloser struct{ *bytes.Reader }

func (nopSeekCloser) Close() error { return nil }

func TestDecodeStemTracksOpensPortablePathsThroughTheOpener(t *testing.T) {
	wav := wavBytesForTest(t, PCM{SampleRate: 8000, Channels: 2, Samples: make([]float32, 1600)})
	var opened []string
	open := func(_ context.Context, path string) (io.ReadSeekCloser, error) {
		opened = append(opened, path)
		return nopSeekCloser{bytes.NewReader(wav)}, nil
	}
	vocals, accomp := "stems/h/vocals.wav", "stems/h/accompaniment.wav"
	tracks, mode, err := decodeStemTracks(context.Background(), open, model.StemPaths{Vocals: &vocals, Accomp: &accomp})
	if err != nil || mode != model.StemModeTwo || len(tracks) != 2 {
		t.Fatalf("decode: %v %s %d", err, mode, len(tracks))
	}
	closeStemTracks(tracks)
	if len(opened) != 2 || opened[0] != vocals || opened[1] != accomp {
		t.Fatalf("opened %v", opened)
	}
}
