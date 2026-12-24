package phone

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"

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

// previewStemGroupLevel is the loudest audible vocal or accompaniment stem of
// a multitrack preview. The phone shows each group as one slider.
func previewStemGroupLevel(stems []model.PreviewStemChannel, vocals bool) float32 {
	var level float32
	for _, stem := range stems {
		if (stem.Role != model.PreviewStemRoleAccompaniment) == vocals && !stem.Muted {
			level = max(level, stem.Volume)
		}
	}
	return level
}

// previewStemTargets moves every stem with its group's slider and keeps the
// balance inside the group. A silent group has no balance, so its stems all
// take the slider's level.
func previewStemTargets(stems []model.PreviewStemChannel, vocals, accompaniment float32) []float32 {
	targets := make([]float32, len(stems))
	for i, stem := range stems {
		vocal, target := stem.Role != model.PreviewStemRoleAccompaniment, accompaniment
		if vocal {
			target = vocals
		}
		group := previewStemGroupLevel(stems, vocal)
		switch {
		case group <= 0.001:
			targets[i] = target
		case !stem.Muted:
			targets[i] = clampUnit(stem.Volume * target / group)
		}
	}
	return targets
}

type stateSnapshot struct {
	Guest            bool                  `json:"guest"`
	GuestFullControl bool                  `json:"guestFullControl"`
	GuestSources     []string              `json:"guestSources,omitempty"`
	GuestMic         model.GuestMicrophone `json:"guestMic,omitempty"`
	MicRevision      int                   `json:"micRevision,omitempty"`
	Version          int                   `json:"version"`
	Language         string                `json:"language"`
	Now              *nowState             `json:"now"`
	Lyrics           *lyricsState          `json:"lyrics"`
	Queue            []queueState          `json:"queue"`
	Rotation         rotationState         `json:"rotation"`
	Microphone       *microphoneState      `json:"microphone,omitempty"`
	MicActive        bool                  `json:"micActive"`
	Requests         []requestState        `json:"requests"`
}

type nowState struct {
	SongID        string  `json:"songId"`
	Title         string  `json:"title"`
	Artist        string  `json:"artist"`
	Cover         string  `json:"cover,omitempty"` // online songs only; library covers go by song ID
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
	// Words is the line's word timing, omitted when the source has none.
	Words []lyricWord `json:"words,omitempty"`
}

type lyricWord struct {
	TimeMS uint64 `json:"timeMs"`
	EndMS  uint64 `json:"endMs"`
	Text   string `json:"text"`
	Roman  string `json:"roman,omitempty"`
	// Space means a space separates this word from the next one.
	Space bool `json:"space,omitempty"`
	// JoinsNext means the next word is a further syllable of this one.
	JoinsNext bool `json:"joinsNext,omitempty"`
}

// lyricWords aligns pronunciation and spacing the way the stage does.
func lyricWords(words []model.LyricWord, lineRoman string) []lyricWord {
	romans := lyricsengine.ResolveWordRomans(words, lineRoman)
	var out []lyricWord
	for i, word := range words {
		text := strings.TrimSpace(word.Text)
		if text == "" {
			continue
		}
		next := lyricWord{TimeMS: word.TimeMS, EndMS: word.EndMS, Text: text, JoinsNext: word.JoinsNext}
		if romans != nil {
			next.Roman = optionalString(lyricsengine.VisibleRomanization(word.Text, romans[i]))
		}
		if i+1 < len(words) {
			next.Space = lyricsengine.WordTokenGap(word, words[i+1]) != ""
		}
		out = append(out, next)
	}
	return out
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

type tickPayload struct {
	HasNow     bool    `json:"hasNow"`
	Playing    bool    `json:"playing"`
	PositionMS uint64  `json:"positionMs"`
	Tempo      float32 `json:"tempo"`
	MicLevel   float32 `json:"micLevel"`
	MicActive  bool    `json:"micActive"`
	// Requests carries download and separation progress, which changes too
	// often to resend the lyrics with it.
	Requests []requestProgress `json:"requests,omitempty"`
}

type requestProgress struct {
	ID      string `json:"id"`
	Percent uint8  `json:"percent"`
}

func (t tickPayload) equal(other tickPayload) bool {
	return t.HasNow == other.HasNow && t.Playing == other.Playing && t.PositionMS == other.PositionMS && t.Tempo == other.Tempo &&
		t.MicLevel == other.MicLevel && t.MicActive == other.MicActive && slices.Equal(t.Requests, other.Requests)
}

// requestStructureEqual ignores progress, which tick frames carry.
func requestStructureEqual(a, b requestState) bool {
	a.Percent, b.Percent = 0, 0
	return a == b
}

func tickFromState(state stateSnapshot) tickPayload {
	tick := tickPayload{MicActive: state.MicActive}
	if state.Microphone != nil {
		tick.MicLevel = state.Microphone.Level
	}
	if state.Now != nil {
		tick.HasNow = true
		tick.Playing = state.Now.Playing
		tick.PositionMS = state.Now.PositionMS
		tick.Tempo = state.Now.Tempo
	}
	for _, request := range state.Requests {
		if request.Percent > 0 {
			tick.Requests = append(tick.Requests, requestProgress{ID: request.ID, Percent: request.Percent})
		}
	}
	return tick
}

func formatSSEFrame(prefix string, payload any) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(prefix)
	if err := json.NewEncoder(&buf).Encode(payload); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

func formatStateFrame(state stateSnapshot) ([]byte, error) {
	return formatSSEFrame("data: ", state)
}

func formatTickFrame(tick tickPayload) ([]byte, error) {
	return formatSSEFrame("event: tick\ndata: ", tick)
}

func structuralEqual(a, b stateSnapshot) bool {
	if a.Version != b.Version || a.Language != b.Language {
		return false
	}
	if !nowStructuralEqual(a.Now, b.Now) {
		return false
	}
	if !lyricsStateEqual(a.Lyrics, b.Lyrics) {
		return false
	}
	if !slices.EqualFunc(a.Requests, b.Requests, requestStructureEqual) {
		return false
	}
	if !slices.Equal(a.Queue, b.Queue) {
		return false
	}
	if a.Rotation.Active != b.Rotation.Active || !slices.Equal(a.Rotation.Singers, b.Rotation.Singers) {
		return false
	}
	if a.Guest != b.Guest || a.GuestFullControl != b.GuestFullControl || a.GuestMic != b.GuestMic || a.MicRevision != b.MicRevision || !slices.Equal(a.GuestSources, b.GuestSources) {
		return false
	}
	return microphoneStructuralEqual(a.Microphone, b.Microphone)
}

func microphoneStructuralEqual(a, b *microphoneState) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Enabled == b.Enabled &&
		a.Running == b.Running &&
		a.Gain == b.Gain &&
		a.Reverb == b.Reverb &&
		a.PopFilter == b.PopFilter &&
		a.Error == b.Error
}

func nowStructuralEqual(a, b *nowState) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.SongID == b.SongID &&
		a.Title == b.Title &&
		a.Artist == b.Artist &&
		a.Cover == b.Cover &&
		a.DurationMS == b.DurationMS &&
		a.Volume == b.Volume &&
		a.Stems == b.Stems &&
		a.Vocals == b.Vocals &&
		a.Accompaniment == b.Accompaniment &&
		a.Pitch == b.Pitch
}

func lyricsStateEqual(a, b *lyricsState) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.SongID == b.SongID &&
		a.OffsetMS == b.OffsetMS &&
		a.Timing == b.Timing &&
		slices.EqualFunc(a.Lines, b.Lines, lyricLineEqual)
}

func lyricLineEqual(a, b lyricLine) bool {
	return a.TimeMS == b.TimeMS && a.Text == b.Text && a.Roman == b.Roman && slices.Equal(a.Words, b.Words)
}

type lyricsVersioner interface {
	LyricsVersion() (uint64, bool)
}

type derivedLyricsCache struct {
	mu        sync.Mutex
	valid     bool
	songID    string
	version   uint64
	state     *lyricsState
	expiresAt time.Time
}

func (c *derivedLyricsCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.valid = false
	c.songID = ""
	c.state = nil
	c.expiresAt = time.Time{}
	c.mu.Unlock()
}

const (
	derivedLyricsPositiveTTL = 30 * time.Second
	derivedLyricsEmptyTTL    = 2 * time.Second
)

func (c *derivedLyricsCache) get(ctx context.Context, backend Backend, songID string) *lyricsState {
	if c == nil {
		state, _ := deriveLyricsStateResult(ctx, backend, songID)
		return state
	}
	if vp, ok := backend.(lyricsVersioner); ok {
		if version, versioned := vp.LyricsVersion(); versioned {
			now := time.Now()
			c.mu.Lock()
			if c.valid && c.songID == songID && c.version == version && now.Before(c.expiresAt) {
				cached := c.state
				c.mu.Unlock()
				return cached
			}
			c.mu.Unlock()

			derived, lookupOK := deriveLyricsStateResult(ctx, backend, songID)
			if !lookupOK {
				return nil
			}
			c.mu.Lock()
			if curVer, curOK := vp.LyricsVersion(); curOK && curVer == version {
				c.valid = true
				c.songID = songID
				c.version = version
				c.state = derived
				ttl := derivedLyricsPositiveTTL
				if len(derived.Lines) == 0 {
					ttl = derivedLyricsEmptyTTL
				}
				c.expiresAt = time.Now().Add(ttl)
			}
			c.mu.Unlock()
			return derived
		}
	}
	state, _ := deriveLyricsStateResult(ctx, backend, songID)
	return state
}

func deriveLyricsState(ctx context.Context, backend Backend, songID string) *lyricsState {
	state, _ := deriveLyricsStateResult(ctx, backend, songID)
	return state
}

func deriveLyricsStateResult(ctx context.Context, backend Backend, songID string) (*lyricsState, bool) {
	document, err := backend.Lyrics(ctx, songID)
	if err != nil || document.SongID == "" {
		return nil, false
	}
	lines := make([]lyricLine, 0, len(document.Lines))
	for _, line := range document.Lines {
		roman := optionalString(lyricsengine.VisibleRomanization(line.Text, line.Roman))
		lines = append(lines, lyricLine{
			TimeMS: line.TimeMS,
			Text:   line.Text,
			Roman:  roman,
			Words:  lyricWords(line.Words, roman),
		})
	}
	return &lyricsState{
		SongID:   document.SongID,
		OffsetMS: document.OffsetMS,
		Timing:   string(document.Timing),
		Lines:    lines,
	}, true
}

func buildState(ctx context.Context, backend Backend, language string, micActive bool) stateSnapshot {
	return buildStateWithCache(ctx, backend, language, micActive, nil)
}

func buildStateWithCache(ctx context.Context, backend Backend, language string, micActive bool, lyricsCache *derivedLyricsCache) stateSnapshot {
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
		SongID: songID, Title: optionalString(playback.Title), Artist: optionalString(playback.Artist), Cover: trackCover(playback.ArtworkURL),
		Playing: playback.IsPlaying, PositionMS: playback.PositionMS, DurationMS: duration,
		Volume: playback.Volume, Stems: playback.HasStems, Vocals: playback.StemVolumes.Vocals,
		Accompaniment: accompanimentValue(playback.StemVolumes, playbackStemMode(playback)),
		Pitch:         playback.PitchSemitones, Tempo: playback.TempoRate,
	}
	if stems := playback.PreviewStems; len(stems) > 0 {
		state.Now.Stems = true
		state.Now.Vocals, state.Now.Accompaniment = previewStemGroupLevel(stems, true), previewStemGroupLevel(stems, false)
	}
	state.Lyrics = lyricsCache.get(ctx, backend, songID)
	return state
}
