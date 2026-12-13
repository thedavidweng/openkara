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

type contextCheckingSeekCloser struct {
	ctx context.Context
	*bytes.Reader
}

func (r contextCheckingSeekCloser) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}
func (r contextCheckingSeekCloser) Close() error { return nil }

func TestDecodePlaybackStemTracksSurvivesRequestCancellation(t *testing.T) {
	wav := wavBytesForTest(t, PCM{SampleRate: 8000, Channels: 2, Samples: make([]float32, 1600)})
	open := func(ctx context.Context, path string) (io.ReadSeekCloser, error) {
		return contextCheckingSeekCloser{ctx: ctx, Reader: bytes.NewReader(wav)}, nil
	}
	vocals, accomp := "stems/h/vocals.wav", "stems/h/accompaniment.wav"
	ctx, cancel := context.WithCancel(context.Background())
	tracks, mode, err := decodePlaybackStemTracks(ctx, open, model.StemPaths{Vocals: &vocals, Accomp: &accomp})
	if err != nil || mode != model.StemModeTwo || len(tracks) != 2 {
		t.Fatalf("decode: %v %s %d", err, mode, len(tracks))
	}
	cancel()
	if tracks[0].Stream == nil {
		t.Fatal("test decoder did not remain streaming")
	}
	buf := make([]float32, 8)
	if _, err := tracks[0].Stream.Read(buf); err != nil {
		t.Fatalf("installed stem stopped with the request: %v", err)
	}
	closeStemTracks(tracks)
}

type songResolverFunc func(ctx context.Context, songID string) (model.Song, error)

func (f songResolverFunc) ResolveSong(ctx context.Context, songID string) (model.Song, error) {
	return f(ctx, songID)
}

type remoteRangeResolverFunc func(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error)

func (f remoteRangeResolverFunc) OpenRangeReader(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error) {
	return f(ctx, songID)
}

func TestDecodeSongRemoteReaderSurvivesRequestCancellation(t *testing.T) {
	wav := wavBytesForTest(t, PCM{SampleRate: 8000, Channels: 2, Samples: make([]float32, 1600)})
	resolver := songResolverFunc(func(context.Context, string) (model.Song, error) {
		path := "remote-song"
		return model.Song{Hash: "remote-song", FilePath: &path, AudioSourceKind: model.AudioSourceOriginalRemote}, nil
	})
	remote := remoteRangeResolverFunc(func(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error) {
		return contextCheckingSeekCloser{ctx: ctx, Reader: bytes.NewReader(wav)}, int64(len(wav)), nil
	})
	engine := NewEngine(resolver, WithRemoteRangeResolver(remote))
	ctx, cancel := context.WithCancel(context.Background())
	media, err := engine.decodeSong(ctx, "remote-song")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if media.originalTrack.Stream == nil {
		t.Fatal("test decoder did not remain streaming")
	}
	buf := make([]float32, 8)
	if _, err := media.originalTrack.Stream.Read(buf); err != nil {
		t.Fatalf("installed original stopped with the request: %v", err)
	}
	media.Close()
}
