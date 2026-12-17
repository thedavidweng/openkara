package phone

import (
	"context"

	lyricsengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
)

func playbackStemMode(snapshot model.PlaybackSnapshot) model.StemMode {
	if snapshot.StemMode != nil {
		return *snapshot.StemMode
	}
	return model.StemModeTwo
}

func accompanimentValue(levels model.StemLevels, mode model.StemMode) float32 {
	if mode == model.StemModeTwo {
		return levels.Accompaniment
	}
	return max(levels.Drums, max(levels.Bass, levels.Other))
}

func setAccompanimentValue(levels *model.StemLevels, mode model.StemMode, value float32) {
	if mode == model.StemModeTwo {
		levels.Accompaniment = value
		return
	}
	base := accompanimentValue(*levels, mode)
	if base <= 0.001 {
		levels.Drums, levels.Bass, levels.Other = value, value, value
		return
	}
	factor := value / base
	levels.Drums = clampUnit(levels.Drums * factor)
	levels.Bass = clampUnit(levels.Bass * factor)
	levels.Other = clampUnit(levels.Other * factor)
}

type stateSnapshot struct {
	Guest            bool             `json:"guest"`
	GuestFullControl bool             `json:"guestFullControl"`
	Version          int              `json:"version"`
	Language         string           `json:"language"`
	Now              *nowState        `json:"now"`
	Lyrics           *lyricsState     `json:"lyrics"`
	Queue            []queueState     `json:"queue"`
	Rotation         rotationState    `json:"rotation"`
	Microphone       *microphoneState `json:"microphone,omitempty"`
	MicActive        bool             `json:"micActive"`
}

type nowState struct {
	SongID        string  `json:"songId"`
	Title         string  `json:"title"`
	Artist        string  `json:"artist"`
	Playing       bool    `json:"playing"`
	PositionMS    uint64  `json:"positionMs"`
	DurationMS    uint64  `json:"durationMs"`
	Volume        float32 `json:"volume"`
	Stems         bool    `json:"stems"`
	Vocals        float32 `json:"vocals"`
	Accompaniment float32 `json:"accompaniment"`
	Pitch         int8    `json:"pitch"`
	Tempo         float32 `json:"tempo"`
}

type lyricsState struct {
	SongID   string      `json:"songId"`
	OffsetMS int64       `json:"offsetMs"`
	Timing   string      `json:"timing"`
	Lines    []lyricLine `json:"lines"`
}

type lyricLine struct {
	TimeMS uint64 `json:"timeMs"`
	Text   string `json:"text"`
	// Roman is display pronunciation, trimmed and omitted when it only repeats
	// Text. It is derived for the payload and never stored.
	Roman string `json:"roman,omitempty"`
}

type queueState struct {
	ID     string `json:"id"`
	SongID string `json:"songId"`
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Singer string `json:"singer,omitempty"`
}

type rotationState struct {
	Active  bool     `json:"active"`
	Singers []string `json:"singers"`
}

type microphoneState struct {
	Enabled   bool    `json:"enabled"`
	Running   bool    `json:"running"`
	Gain      float32 `json:"gain"`
	Reverb    float32 `json:"reverb"`
	PopFilter bool    `json:"popFilter"`
	Level     float32 `json:"level"`
	Error     string  `json:"error,omitempty"`
}

func optionalString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func buildState(ctx context.Context, backend Backend, language string, micActive bool) stateSnapshot {
	playback, _ := backend.PlayerSnapshot(ctx)
	queue, _ := backend.QueueSnapshot(ctx)
	rotation, _ := backend.Rotation(ctx)
	mic := backend.MicrophoneState(ctx)
	rotationActive := rotation.Active || len(rotation.SingerNames) != 0
	for _, item := range queue {
		if item.Singer != nil && *item.Singer != "" {
			rotationActive = true
			break
		}
	}

	state := stateSnapshot{
		Version:  1,
		Language: language,
		Queue:    make([]queueState, 0, len(queue)),
		Rotation: rotationState{Active: rotationActive, Singers: append([]string(nil), rotation.SingerNames...)},
		Microphone: &microphoneState{
			Enabled: mic.Enabled, Running: mic.Running, Gain: mic.Gain, Reverb: mic.Reverb,
			PopFilter: mic.PopFilter, Level: backend.MicrophoneLevel(ctx), Error: string(mic.Error),
		},
		MicActive: micActive,
	}
	for _, item := range queue {
		state.Queue = append(state.Queue, queueState{
			ID: item.ID, SongID: item.SongID, Title: optionalString(item.Title), Artist: optionalString(item.Artist), Singer: optionalString(item.Singer),
		})
	}
	if playback.SongID == nil {
		return state
	}
	songID := *playback.SongID
	var duration uint64
	if playback.DurationMS != nil {
		duration = *playback.DurationMS
	}
	state.Now = &nowState{
		SongID: songID, Title: optionalString(playback.Title), Artist: optionalString(playback.Artist),
		Playing: playback.IsPlaying, PositionMS: playback.PositionMS, DurationMS: duration,
		Volume: playback.Volume, Stems: playback.HasStems, Vocals: playback.StemVolumes.Vocals,
		Accompaniment: accompanimentValue(playback.StemVolumes, playbackStemMode(playback)),
		Pitch:         playback.PitchSemitones, Tempo: playback.TempoRate,
	}
	if document, err := backend.Lyrics(ctx, songID); err == nil && document.SongID != "" {
		lines := make([]lyricLine, 0, len(document.Lines))
		for _, line := range document.Lines {
			lines = append(lines, lyricLine{TimeMS: line.TimeMS, Text: line.Text, Roman: optionalString(lyricsengine.VisibleRomanization(line.Text, line.Roman))})
		}
		state.Lyrics = &lyricsState{SongID: document.SongID, OffsetMS: document.OffsetMS, Timing: string(document.Timing), Lines: lines}
	}
	return state
}
