package audio

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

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
	flight.data = data
	flight.err = err
	e.waveformFlightMu.Lock()
	delete(e.waveformFlights, key)
	e.waveformFlightMu.Unlock()
	close(flight.done)
}

func remoteWaveformSong(song model.Song) bool {
	if song.IsRemote() {
		return true
	}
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
		data, hit, err := e.waveformCacheLoad(ctx, songID, buckets)
		if err == nil && hit && validWaveformData(data, buckets) {
			return data, nil
		}
	}

	var source PCM
	e.mu.Lock()
	if e.media != nil && e.songID != nil && *e.songID == songID {
		source = e.media.original
	}
	e.mu.Unlock()
	if len(source.Samples) == 0 {
		media, err := e.decodeSong(ctx, songID)
		if err != nil {
			return model.WaveformData{}, err
		}
		source = media.original
	}
	peaks, err := ComputeWaveformPeaks(source, buckets)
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
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("audio: waveform computation failed")
			data = model.WaveformData{}
		}
		e.finishWaveformFlight(key, flight, data, err)
	}()
	data, err = e.computeWaveform(ctx, songID, buckets)
	return data, err
}
