package audio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"strings"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

var (
	ErrWaveformZeroChannels   = errors.New("audio has zero channels")
	ErrWaveformZeroSampleRate = errors.New("audio has zero sample rate")
)

func validateWaveformShape(channels, sampleRate, buckets int) error {
	if channels == 0 {
		return ErrWaveformZeroChannels
	}
	if sampleRate == 0 {
		return ErrWaveformZeroSampleRate
	}
	if buckets < 24 || buckets > 1000 {
		return fmt.Errorf("bucket count %d is outside the valid range 24..1000", buckets)
	}
	return nil
}

func clampWaveformPeak(peak float32) float32 { return min(max(peak, 0), 1) }

func waveformBucketRange(samples []float32, peaks []float32, frames, channels, buckets, first, last int, wg *sync.WaitGroup) {
	defer wg.Done()
	for bucket := first; bucket < last; bucket++ {
		start, end := bucket*frames/buckets, (bucket+1)*frames/buckets
		if end <= start {
			start, end = min(start, frames-1), min(start, frames-1)+1
		}
		bucketSamples := samples[start*channels : end*channels]
		var bits0, bits1, bits2, bits3 uint32
		for len(bucketSamples) >= 4 {
			sampleBits0 := math.Float32bits(bucketSamples[0]) & 0x7fffffff
			sampleBits1 := math.Float32bits(bucketSamples[1]) & 0x7fffffff
			sampleBits2 := math.Float32bits(bucketSamples[2]) & 0x7fffffff
			sampleBits3 := math.Float32bits(bucketSamples[3]) & 0x7fffffff
			if sampleBits0 < 0x7f800000 && sampleBits0 > bits0 {
				bits0 = sampleBits0
			}
			if sampleBits1 < 0x7f800000 && sampleBits1 > bits1 {
				bits1 = sampleBits1
			}
			if sampleBits2 < 0x7f800000 && sampleBits2 > bits2 {
				bits2 = sampleBits2
			}
			if sampleBits3 < 0x7f800000 && sampleBits3 > bits3 {
				bits3 = sampleBits3
			}
			bucketSamples = bucketSamples[4:]
		}
		bits := max(max(bits0, bits1), max(bits2, bits3))
		for _, sample := range bucketSamples {
			if sampleBits := math.Float32bits(sample) & 0x7fffffff; sampleBits < 0x7f800000 && sampleBits > bits {
				bits = sampleBits
			}
		}
		peaks[bucket] = clampWaveformPeak(math.Float32frombits(bits))
	}
}

// ComputeWaveformPeaks computes exact-count, non-normalized peak buckets.
func ComputeWaveformPeaks(pcm PCM, buckets int) ([]float32, error) {
	if err := validateWaveformShape(pcm.Channels, pcm.SampleRate, buckets); err != nil {
		return nil, err
	}
	if len(pcm.Samples)%pcm.Channels != 0 {
		return nil, fmt.Errorf("samples length %d is not a multiple of channels %d", len(pcm.Samples), pcm.Channels)
	}
	peaks := make([]float32, buckets)
	frames := len(pcm.Samples) / pcm.Channels
	if frames == 0 {
		return peaks, nil
	}
	workers := min(runtime.GOMAXPROCS(0), buckets)
	if frames < 1<<16 {
		workers = 1
	}
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go waveformBucketRange(pcm.Samples, peaks, frames, pcm.Channels, buckets, worker*buckets/workers, (worker+1)*buckets/workers, &wg)
	}
	wg.Wait()
	return peaks, nil
}

func validWaveformData(data model.WaveformData, buckets int) bool {
	if data.Buckets != buckets || len(data.Peaks) != buckets {
		return false
	}
	for _, peak := range data.Peaks {
		if math.IsNaN(float64(peak)) || math.IsInf(float64(peak), 0) || peak < 0 || peak > 1 {
			return false
		}
	}
	return true
}

type backgroundRangeResolver interface {
	OpenBackgroundRangeReader(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error)
}

type waveformKey struct {
	songID  string
	buckets int
}

type waveformFlight struct {
	done chan struct{}
	data model.WaveformData
	err  error
}

func (e *Engine) startWaveformFlight(key waveformKey) (*waveformFlight, bool) {
	e.waveformFlightMu.Lock()
	defer e.waveformFlightMu.Unlock()
	if e.waveformFlights == nil {
		e.waveformFlights = make(map[waveformKey]*waveformFlight)
	}
	if flight, ok := e.waveformFlights[key]; ok {
		return flight, false
	}
	flight := &waveformFlight{done: make(chan struct{})}
	e.waveformFlights[key] = flight
	return flight, true
}

func (e *Engine) finishWaveformFlight(key waveformKey, flight *waveformFlight, data model.WaveformData, err error) {
	flight.data, flight.err = data, err
	e.waveformFlightMu.Lock()
	delete(e.waveformFlights, key)
	e.waveformFlightMu.Unlock()
	close(flight.done)
}

// remoteWaveformSong reports a song streamed over HTTP, which would have to be
// downloaded whole. Cloud library media reads through the media cache.
func remoteWaveformSong(song model.Song) bool {
	return song.FilePath != nil && (strings.HasPrefix(*song.FilePath, "http://") || strings.HasPrefix(*song.FilePath, "https://"))
}

func (e *Engine) computeWaveform(ctx context.Context, songID string, buckets int) (model.WaveformData, error) {
	song, err := e.resolveSong(ctx, songID)
	if err != nil {
		return model.WaveformData{}, err
	}
	if remoteWaveformSong(song) {
		return model.WaveformData{}, errors.New("audio: waveform is unavailable for remote streaming songs")
	}
	if e.waveformCacheLoad != nil {
		if data, hit, cacheErr := e.waveformCacheLoad(ctx, songID, buckets); cacheErr == nil && hit && validWaveformData(data, buckets) {
			return data, nil
		}
	}

	var source PCM
	e.mu.Lock()
	if e.media != nil && e.songID != nil && *e.songID == songID {
		source = e.media.original
	}
	e.mu.Unlock()
	var peaks []float32
	if len(source.Samples) > 0 {
		peaks, err = ComputeWaveformPeaks(source, buckets)
	} else {
		var reader io.ReadSeeker
		var closer io.Closer
		var openErr error
		if song.IsRemote() && e.remoteRangeResolver != nil {
			if background, ok := e.remoteRangeResolver.(backgroundRangeResolver); ok {
				var remoteReader io.ReadSeekCloser
				remoteReader, _, openErr = background.OpenBackgroundRangeReader(ctx, song.Hash)
				reader, closer = remoteReader, remoteReader
			} else {
				reader, closer, openErr = e.openSongReader(ctx, song)
			}
		} else {
			reader, closer, openErr = e.openSongReader(ctx, song)
		}
		if openErr != nil {
			return model.WaveformData{}, openErr
		}
		if closer != nil {
			defer closer.Close()
		}
		if song.IsMediaGZip() {
			if reader, err = extractMediaGZipAudio(reader); err != nil {
				return model.WaveformData{}, err
			}
		}
		decoder, _, decodeErr := openAudioDecoder(reader, isRemoteReader(reader), uint64(max(song.DurationMS, 0)))
		if decodeErr != nil {
			return model.WaveformData{}, decodeErr
		}
		var pcm PCM
		pcm, err = decodeMyGoDecoder(decoder)
		if err == nil {
			peaks, err = ComputeWaveformPeaks(pcm, buckets)
		}
	}
	if err != nil {
		return model.WaveformData{}, err
	}
	data := model.WaveformData{Peaks: peaks, Buckets: buckets}
	if e.waveformCacheSave != nil {
		_ = e.waveformCacheSave(ctx, songID, buckets, data)
	}
	return data, nil
}

func (e *Engine) waveformSingleflight(ctx context.Context, songID string, buckets int) (data model.WaveformData, err error) {
	key := waveformKey{songID: songID, buckets: buckets}
	flight, owner := e.startWaveformFlight(key)
	if !owner {
		select {
		case <-ctx.Done():
			return model.WaveformData{}, ctx.Err()
		case <-flight.done:
			return flight.data, flight.err
		}
	}
	defer func() {
		if recover() != nil {
			data, err = model.WaveformData{}, fmt.Errorf("audio: waveform computation failed")
		}
		e.finishWaveformFlight(key, flight, data, err)
	}()
	return e.computeWaveform(ctx, songID, buckets)
}
