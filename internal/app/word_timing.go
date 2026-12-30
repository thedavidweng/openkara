package app

import (
	"context"
	"path/filepath"

	"github.com/thedavidweng/openkara/internal/align"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/separator"
)

// alignmentEngine runs the alignment models on the separation engine.
type alignmentEngine struct{ *separator.Service }

func (e alignmentEngine) OpenSequence(ctx context.Context, path string) (align.Session, error) {
	return e.OpenSequenceModel(ctx, path)
}

func (e alignmentEngine) Vocals(ctx context.Context, songID string) (audio.PCM, error) {
	pcm, err := e.Service.Vocals(ctx, songID)
	return audio.PCM{SampleRate: pcm.SampleRateHz, Channels: pcm.Channels, Samples: pcm.Samples}, err
}

type alignmentLyrics struct{ *LyricsService }

func (l alignmentLyrics) Lyrics(ctx context.Context, songID string) (model.LyricsDocument, error) {
	return l.LyricsService.Lyrics(ctx, songID, nil)
}

func (l alignmentLyrics) StoreAligned(ctx context.Context, base model.LyricsDocument, lines []model.LyricLine) error {
	return l.withErr(func(svc *lyrics.Service) error { return svc.StoreAligned(ctx, base, lines) })
}

func newWordTiming(appDataDir string, separatorSvc *separator.Service, lyricsSvc *LyricsService, romanizer align.Romanizer, resolver audio.SongResolver) *align.Service {
	return align.NewService(align.Options{
		ModelsDir: filepath.Join(appDataDir, "models", "word-timing"),
		Engine:    alignmentEngine{separatorSvc},
		Lyrics:    alignmentLyrics{lyricsSvc},
		Romanizer: romanizer,
		Languages: func(ctx context.Context, songID string) ([]string, error) {
			song, err := resolver.ResolveSong(ctx, songID)
			return song.Languages, err
		},
	})
}
