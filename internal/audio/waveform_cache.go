package audio

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"

	"github.com/thedavidweng/openkara/internal/model"
)

// WaveformFileCache keeps computed peaks in a local directory instead of the
// synced library database: they are derived from the audio and cheap to redo.
func WaveformFileCache(dir string) (WaveformCacheLoadFunc, WaveformCacheSaveFunc) {
	path := func(songID string, buckets int) string {
		return filepath.Join(dir, fmt.Sprintf("%s-%d.f32", url.PathEscape(songID), buckets))
	}
	load := func(_ context.Context, songID string, buckets int) (model.WaveformData, bool, error) {
		data, err := os.ReadFile(path(songID, buckets))
		if errors.Is(err, os.ErrNotExist) {
			return model.WaveformData{}, false, nil
		}
		if err != nil {
			return model.WaveformData{}, false, err
		}
		peaks, ok := decodePeaks(data, buckets)
		if !ok {
			return model.WaveformData{}, false, nil
		}
		return model.WaveformData{Peaks: peaks, Buckets: buckets}, true, nil
	}
	save := func(_ context.Context, songID string, buckets int, wf model.WaveformData) error {
		if len(wf.Peaks) != buckets {
			return errors.New("waveform peak count does not match buckets")
		}
		data := make([]byte, 4*len(wf.Peaks))
		for i, p := range wf.Peaks {
			binary.LittleEndian.PutUint32(data[i*4:], math.Float32bits(p))
		}
		if _, ok := decodePeaks(data, buckets); !ok {
			return errors.New("waveform peaks must be finite values in [0,1]")
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return os.WriteFile(path(songID, buckets), data, 0o644)
	}
	return load, save
}

func decodePeaks(data []byte, buckets int) ([]float32, bool) {
	if buckets <= 0 || len(data) != buckets*4 {
		return nil, false
	}
	out := make([]float32, buckets)
	for i := range out {
		v := math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < 0 || v > 1 {
			return nil, false
		}
		out[i] = v
	}
	return out, true
}
