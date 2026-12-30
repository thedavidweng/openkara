package separator

import (
	"context"
	"errors"

	"github.com/thedavidweng/openkara/internal/model"
)

type SequenceModel interface {
	RunSequence(ctx context.Context, inputs map[string][]float32) (data []float32, dims []int64, err error)
	Close() error
}

// OpenSequenceModel loads a model that is not a separation model into the
// separation engine. It uses the CPU, where these small models are fast enough.
func (s *Service) OpenSequenceModel(ctx context.Context, path string) (SequenceModel, error) {
	backend, err := s.opts.BackendFactory(ctx, path, model.ExecutionProviderCPU)
	if err != nil {
		return nil, err
	}
	sequence, ok := backend.(SequenceModel)
	if !ok {
		_ = backend.Close()
		return nil, ErrORTUnavailable
	}
	return sequence, nil
}

func (s *Service) EnsureEngine(ctx context.Context) error {
	if !s.bootstrap || s.engineInstalled() {
		return nil
	}
	return s.PrepareRuntime(ctx)
}

// Download fetches a file into dir and returns its temporary path. It fails
// unless the size and the SHA-256 match.
func (s *Service) Download(ctx context.Context, url string, size uint64, sha256, dir string, progress func(done uint64, total *uint64)) (string, error) {
	return downloadVerified(ctx, s.opts.HTTPClient, url, size, sha256, dir, progress)
}

// Vocals returns the separated vocals of a song, or the whole song when it is
// not separated.
func (s *Service) Vocals(ctx context.Context, songID string) (PCM, error) {
	for _, mode := range []model.StemMode{model.StemModeFour, model.StemModeTwo} {
		paths, _, hit, err := s.cachedStemPaths(ctx, songID, mode)
		if err != nil {
			return PCM{}, err
		}
		if !hit || paths.Vocals == nil {
			continue
		}
		path, err := s.localStemPath(ctx, songID, *paths.Vocals)
		if err != nil {
			return PCM{}, err
		}
		return decodeStem(path)
	}
	if s.opts.LoadPCM == nil {
		return PCM{}, errors.New("no audio loader")
	}
	return s.opts.LoadPCM(ctx, songID)
}
