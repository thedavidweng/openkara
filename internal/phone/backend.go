package phone

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songlang"
)

type libraryBackend interface {
	ListSongs(context.Context) ([]model.Song, error)
	SearchLibrary(context.Context, string) ([]model.Song, error)
	GetSong(context.Context, string) (*model.Song, error)
	CoverArt(context.Context, string, model.CoverArtSize) ([]byte, error)
	RotationState(context.Context) (model.RotationState, error)
}

type lyricsBackend interface {
	Lyrics(context.Context, string, *uint64) (model.LyricsDocument, error)
	SetOffset(context.Context, string, int64) error
}

// Backend is the small surface the phone server may use. Tests replace it
// with a fake app; production adapts the wired services once here.
type Backend interface {
	SearchLibrary(context.Context, string) ([]model.Song, error)
	Song(context.Context, string) (*model.Song, error)
	CoverArt(context.Context, string) ([]byte, error)
	PlayerSnapshot(context.Context) (model.PlaybackSnapshot, error)
	QueueSnapshot(context.Context) ([]model.QueueItem, error)
	Rotation(context.Context) (model.RotationState, error)
	RequestSong(context.Context, string, string, bool) error
	RequestEntry(context.Context, model.QueueItem, string, bool) error
	PlayQueueEntry(context.Context, string) error
	RemoveQueueEntry(context.Context, string) error
	MoveQueueEntry(context.Context, string, int) error
	TogglePlayback(context.Context) error
	Next(context.Context) error
	Seek(context.Context, uint64) error
	SetVolume(context.Context, float32) error
	SetPitch(context.Context, int8) error
	SetTempo(context.Context, float32) error
	SetStemLevels(context.Context, model.StemLevels) error
	SetPreviewStemLevel(context.Context, string, float32) error
	Lyrics(context.Context, string) (model.LyricsDocument, error)
	AdjustLyricsOffset(context.Context, string, int64, bool) error
	MicrophoneState(context.Context) model.MicrophoneState
	MicrophoneLevel(context.Context) float32
	SetMicrophoneLevels(context.Context, float32, float32) error
	SetMicrophonePopFilter(context.Context, bool) error
	OpenMicrophone(session, name string, sampleRate uint32) (microphoneVoice, error)
}

type appBackend struct {
	library libraryBackend
	player  *audio.Engine
	lyrics  lyricsBackend
	mic     *audio.MicMonitor
	romans  pronunciations
}

func (b *appBackend) SearchLibrary(ctx context.Context, query string) ([]model.Song, error) {
	if strings.TrimSpace(query) == "" {
		return b.library.ListSongs(ctx)
	}
	return b.library.SearchLibrary(ctx, query)
}

func (b *appBackend) Song(ctx context.Context, songID string) (*model.Song, error) {
	return b.library.GetSong(ctx, songID)
}

func (b *appBackend) CoverArt(ctx context.Context, songID string) ([]byte, error) {
	return b.library.CoverArt(ctx, songID, model.CoverArtPreview)
}

func (b *appBackend) PlayerSnapshot(ctx context.Context) (model.PlaybackSnapshot, error) {
	return b.player.Snapshot(ctx)
}

func (b *appBackend) QueueSnapshot(context.Context) ([]model.QueueItem, error) {
	items, _ := b.player.QueueCoordinator.Snapshot()
	return items, nil
}

func (b *appBackend) Rotation(ctx context.Context) (model.RotationState, error) {
	return b.library.RotationState(ctx)
}

func (b *appBackend) RequestSong(ctx context.Context, songID, singer string, playNext bool) error {
	var err error
	if playNext {
		_, err = b.player.PlayNext(ctx, []string{songID}, singer)
	} else {
		_, err = b.player.Enqueue(ctx, []string{songID}, singer)
	}
	return err
}

// RequestEntry queues a song that is not in the library, as the desktop does.
func (b *appBackend) RequestEntry(ctx context.Context, item model.QueueItem, singer string, playNext bool) error {
	var err error
	if playNext {
		_, err = b.player.PlayNextItems(ctx, []model.QueueItem{item}, singer)
	} else {
		_, err = b.player.EnqueueItems(ctx, []model.QueueItem{item}, singer)
	}
	return err
}

func (b *appBackend) queueEntry(entryID string) (model.QueueItem, int, error) {
	items, _ := b.player.QueueCoordinator.Snapshot()
	for index, item := range items {
		if item.ID == entryID {
			return item, index, nil
		}
	}
	return model.QueueItem{}, -1, errors.New("queue entry not found")
}

func (b *appBackend) PlayQueueEntry(ctx context.Context, entryID string) error {
	item, _, err := b.queueEntry(entryID)
	if err != nil {
		return err
	}
	if model.IsYouTubeQueueID(item.SongID) {
		_, err = b.player.LoadVideo(ctx, item)
	} else {
		_, err = b.player.Load(ctx, item.SongID, 0, true)
	}
	if err != nil {
		return err
	}
	b.player.QueueCoordinator.Remove(entryID)
	return nil
}

func (b *appBackend) RemoveQueueEntry(_ context.Context, entryID string) error {
	if !b.player.QueueCoordinator.Remove(entryID) {
		return errors.New("queue entry not found")
	}
	return nil
}

func (b *appBackend) MoveQueueEntry(ctx context.Context, entryID string, delta int) error {
	items, _ := b.player.QueueCoordinator.Snapshot()
	from := -1
	for index, item := range items {
		if item.ID == entryID {
			from = index
			break
		}
	}
	if from < 0 {
		return errors.New("queue entry not found")
	}
	to := min(len(items)-1, max(0, from+delta))
	if to == from {
		return nil
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	id := ids[from]
	ids = append(ids[:from], ids[from+1:]...)
	ids = append(ids[:to], append([]string{id}, ids[to:]...)...)
	return b.player.SetQueueOrder(ctx, ids)
}

func (b *appBackend) TogglePlayback(ctx context.Context) error {
	snapshot, err := b.player.Snapshot(ctx)
	if err != nil {
		return err
	}
	if snapshot.IsPlaying {
		_, err = b.player.Pause(ctx)
	} else {
		_, err = b.player.Play(ctx)
	}
	return err
}

func (b *appBackend) Next(ctx context.Context) error { return b.player.Next(ctx) }

func (b *appBackend) Seek(ctx context.Context, positionMS uint64) error {
	_, err := b.player.Seek(ctx, positionMS)
	return err
}

func (b *appBackend) SetVolume(ctx context.Context, volume float32) error {
	_, err := b.player.SetVolume(ctx, volume)
	return err
}

func (b *appBackend) SetPitch(ctx context.Context, semitones int8) error {
	_, err := b.player.SetPitchSemitones(ctx, semitones)
	return err
}

func (b *appBackend) SetTempo(ctx context.Context, rate float32) error {
	_, err := b.player.SetTempoRate(ctx, rate)
	return err
}

func (b *appBackend) SetStemLevels(ctx context.Context, levels model.StemLevels) error {
	_, err := b.player.SetStemLevels(ctx, levels)
	return err
}

func (b *appBackend) SetPreviewStemLevel(ctx context.Context, stemID string, level float32) error {
	muted := false
	_, err := b.player.SetPreviewStemState(ctx, stemID, &level, &muted)
	return err
}

type lyricsVersionProvider interface {
	Version() uint64
}

func (b *appBackend) LyricsVersion() (uint64, bool) {
	if vp, ok := b.lyrics.(lyricsVersionProvider); ok {
		return vp.Version() + b.romans.version.Load(), true
	}
	return 0, false
}

func (b *appBackend) Lyrics(ctx context.Context, songID string) (model.LyricsDocument, error) {
	document, err := b.lyrics.Lyrics(ctx, songID, nil)
	if err != nil {
		return document, err
	}
	language := ""
	if song, err := b.library.GetSong(ctx, songID); err == nil && song != nil {
		language = songlang.Romanizer(song.Languages)
	}
	document.Lines = b.romans.fill(document.Lines, language)
	return document, nil
}

func (b *appBackend) AdjustLyricsOffset(ctx context.Context, songID string, deltaMS int64, reset bool) error {
	if reset {
		return b.lyrics.SetOffset(ctx, songID, 0)
	}
	document, err := b.lyrics.Lyrics(ctx, songID, nil)
	if err != nil {
		return err
	}
	return b.lyrics.SetOffset(ctx, songID, document.OffsetMS+deltaMS)
}

func (b *appBackend) MicrophoneState(context.Context) model.MicrophoneState { return b.mic.State() }
func (b *appBackend) MicrophoneLevel(context.Context) float32               { return b.mic.Level() }

func (b *appBackend) SetMicrophoneLevels(_ context.Context, gain, reverb float32) error {
	b.mic.SetGain(gain)
	b.mic.SetReverb(reverb)
	b.mic.PhoneChanged()
	return nil
}

func (b *appBackend) SetMicrophonePopFilter(_ context.Context, enabled bool) error {
	b.mic.SetPopFilter(enabled)
	b.mic.PhoneChanged()
	return nil
}

// phoneMicMakeup is +14 dB. Browsers hand over a phone's voice unprocessed,
// far quieter than the music it is sung over.
const phoneMicMakeup = 5

// microphoneVoice is one singing phone. Feed reports false once the host turned
// the microphones off.
type microphoneVoice interface {
	Feed(samples []float32) bool
	Close()
}

type phoneVoice struct {
	*audio.PhoneVoice
	mic *audio.MicMonitor
}

func (b *appBackend) OpenMicrophone(session, name string, sampleRate uint32) (microphoneVoice, error) {
	voice, err := b.mic.OpenPhone(session, name, sampleRate)
	if err != nil {
		return nil, err
	}
	b.mic.PhoneChanged()
	return phoneVoice{PhoneVoice: voice, mic: b.mic}, nil
}

func (v phoneVoice) Feed(samples []float32) bool {
	for i := range samples {
		samples[i] *= phoneMicMakeup
	}
	return v.PhoneVoice.Feed(samples)
}

func (v phoneVoice) Close() {
	v.PhoneVoice.Close()
	v.mic.PhoneChanged()
}

func validID(id string, maximum int) bool {
	if id == "" || len(id) > maximum {
		return false
	}
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == ':' {
			continue
		}
		return false
	}
	return true
}

func errMissing(name string) error { return fmt.Errorf("missing %s", name) }
