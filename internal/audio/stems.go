package audio

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/thedavidweng/openkara/internal/model"
)

// StemResolver finds complete cached stem artifacts for a song. ok is false
// when no usable stem set exists; an error means the lookup itself failed.
type StemResolver interface {
	ResolveStems(ctx context.Context, songID string) (stems model.StemPaths, ok bool, err error)
}

type StemResolverFunc func(ctx context.Context, songID string) (model.StemPaths, bool, error)

func (f StemResolverFunc) ResolveStems(ctx context.Context, songID string) (model.StemPaths, bool, error) {
	return f(ctx, songID)
}

func WithStemResolver(resolver StemResolver) EngineOption {
	return func(engine *Engine) { engine.stemResolver = resolver }
}

func decodeStemTracks(stems model.StemPaths) ([]StemTrack, model.StemMode, error) {
	if stems.Vocals != nil && stems.Accomp != nil && stems.Drums == nil && stems.Bass == nil && stems.Other == nil {
		vocals, err := decodeStemFile(*stems.Vocals, StemRoleVocals)
		if err != nil {
			return nil, "", err
		}
		accomp, err := decodeStemFile(*stems.Accomp, StemRoleAccompaniment)
		if err != nil {
			return nil, "", err
		}
		return []StemTrack{vocals, accomp}, model.StemModeTwo, nil
	}
	if stems.Vocals != nil && stems.Drums != nil && stems.Bass != nil && stems.Other != nil {
		vocals, err := decodeStemFile(*stems.Vocals, StemRoleVocals)
		if err != nil {
			return nil, "", err
		}
		drums, err := decodeStemFile(*stems.Drums, StemRoleDrums)
		if err != nil {
			return nil, "", err
		}
		bass, err := decodeStemFile(*stems.Bass, StemRoleBass)
		if err != nil {
			return nil, "", err
		}
		other, err := decodeStemFile(*stems.Other, StemRoleOther)
		if err != nil {
			return nil, "", err
		}
		return []StemTrack{vocals, drums, bass, other}, model.StemModeFour, nil
	}
	return nil, "", errors.New("audio: stems must be either vocals+accompaniment or vocals+drums+bass+other")
}

const stemTimelineToleranceMS = 75

func durationDeltaMS(a, b uint64) uint64 {
	if a > b {
		return a - b
	}
	return b - a
}

func alignStemTracksToOriginal(tracks []StemTrack, original PCM) ([]StemTrack, error) {
	if err := validateStemTracks(tracks); err != nil {
		return nil, err
	}
	if err := original.Validate(); err != nil {
		return nil, err
	}
	reference := normalizeStemTrack(tracks[0]).PCM
	if durationDeltaMS(reference.DurationMS(), original.DurationMS()) > stemTimelineToleranceMS {
		return nil, fmt.Errorf("stem timeline mismatch: stems duration %dms != original duration %dms", reference.DurationMS(), original.DurationMS())
	}

	targetRate := original.SampleRate
	targetFrames := original.Frames()
	frameTolerance := max(2, targetRate*stemTimelineToleranceMS/1000)
	aligned := make([]StemTrack, len(tracks))
	for i, track := range tracks {
		pcm := normalizeStemTrack(track).PCM
		if pcm.SampleRate != targetRate {
			samples, err := ResampleSinc(pcm.Samples, pcm.Channels, pcm.SampleRate, targetRate)
			if err != nil {
				return nil, fmt.Errorf("resample %s stem: %w", track.Role, err)
			}
			pcm = PCM{SampleRate: targetRate, Channels: pcm.Channels, Samples: samples}
		}
		frames := pcm.Frames()
		if math.Abs(float64(frames-targetFrames)) > float64(frameTolerance) {
			return nil, fmt.Errorf("stem timeline mismatch: %s frames %d != original frames %d", track.Role, frames, targetFrames)
		}
		if frames < targetFrames {
			pcm.Samples = append(pcm.Samples, make([]float32, (targetFrames-frames)*pcm.Channels)...)
		} else if frames > targetFrames {
			pcm.Samples = pcm.Samples[:targetFrames*pcm.Channels]
		}
		track.PCM = pcm
		aligned[i] = track
	}
	return aligned, nil
}

func loadStemTracksForOriginal(stems model.StemPaths, original PCM) ([]StemTrack, model.StemMode, error) {
	tracks, mode, err := decodeStemTracks(stems)
	if err != nil {
		return nil, "", err
	}
	tracks, err = alignStemTracksToOriginal(tracks, original)
	if err != nil {
		return nil, "", err
	}
	return tracks, mode, nil
}
