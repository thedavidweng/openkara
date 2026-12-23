package phone

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
)

type benchBackend struct {
	lib       *library.Service
	lyricsSvc *lyrics.Service
	queue     []model.QueueItem
	pos       atomic.Uint64
	micLevel  atomic.Uint32
	lyricsHit atomic.Int64
	rotHit    atomic.Int64
}

func newBenchBackend(tb testing.TB) *benchBackend {
	tb.Helper()
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(tb.TempDir(), "config"))
	if err != nil {
		tb.Fatal(err)
	}
	libSvc, err := library.NewService(cfg)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = libSvc.Close() })
	libRoot := filepath.Join(tb.TempDir(), "Library")
	if _, err := libSvc.AddLocalLibrary(ctx, libRoot); err != nil {
		tb.Fatal(err)
	}
	if err := libSvc.SetRotationState(ctx, model.RotationState{
		SingerNames: []string{"Aiko", "Ben", "Chen"}, CurrentIndex: 1, Mode: model.RotationRoundRobin, Active: true,
	}); err != nil {
		tb.Fatal(err)
	}

	dbPath := filepath.Join(libRoot, "openkara.db")
	db, err := cache.Open(dbPath)
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT OR REPLACE INTO songs(hash,file_path,title,artist,duration_ms,imported_at) VALUES(?,?,?,?,?,?)`, "song-bench", "media/song.mp3", "Benchmark Song", "Benchmark Artist", 240000, 1); err != nil {
		_ = db.Close()
		tb.Fatal(err)
	}
	_ = db.Close()

	lyricsSvc, err := lyrics.New(lyrics.Options{DBPath: dbPath, LibraryRoot: libRoot})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = lyricsSvc.Close() })
	var lrc strings.Builder
	for i := range 120 {
		min := (i * 2) / 60
		sec := (i * 2) % 60
		fmt.Fprintf(&lrc, "[%02d:%02d.00]Lyric line %03d with Japanese 歌詞 and melody\n", min, sec, i)
	}
	if err := lyricsSvc.Save(ctx, "song-bench", lrc.String()); err != nil {
		tb.Fatal(err)
	}

	queue := make([]model.QueueItem, 20)
	for i := range queue {
		title := fmt.Sprintf("Queued Song %02d", i+1)
		artist := fmt.Sprintf("Queued Artist %02d", i+1)
		singer := fmt.Sprintf("Singer %d", (i%3)+1)
		queue[i] = model.QueueItem{
			ID:     fmt.Sprintf("q-%02d", i+1),
			SongID: fmt.Sprintf("song-%02d", i+1),
			Title:  &title,
			Artist: &artist,
			Singer: &singer,
		}
	}

	b := &benchBackend{lib: libSvc, lyricsSvc: lyricsSvc, queue: queue}
	b.pos.Store(1000)
	return b
}

func (b *benchBackend) SearchLibrary(context.Context, string) ([]model.Song, error) { return nil, nil }
func (b *benchBackend) CoverArt(context.Context, string) ([]byte, error)            { return nil, nil }
func (b *benchBackend) Song(context.Context, string) (*model.Song, error)           { return &model.Song{}, nil }
func (b *benchBackend) RequestEntry(context.Context, model.QueueItem, string, bool) error {
	return nil
}
func (b *benchBackend) PlayerSnapshot(context.Context) (model.PlaybackSnapshot, error) {
	songID := "song-bench"
	title := "Benchmark Song"
	artist := "Benchmark Artist"
	dur := uint64(240000)
	return model.PlaybackSnapshot{
		SongID: &songID, Title: &title, Artist: &artist, IsPlaying: true,
		PositionMS: b.pos.Load(), DurationMS: &dur, Volume: 0.8, HasStems: true,
		StemVolumes: model.StemLevels{Vocals: 0.7, Accompaniment: 0.9}, PitchSemitones: 0, TempoRate: 1,
	}, nil
}
func (b *benchBackend) QueueSnapshot(context.Context) ([]model.QueueItem, error) {
	return b.queue, nil
}
func (b *benchBackend) Rotation(ctx context.Context) (model.RotationState, error) {
	b.rotHit.Add(1)
	return b.lib.RotationState(ctx)
}
func (b *benchBackend) RequestSong(context.Context, string, string, bool) error    { return nil }
func (b *benchBackend) PlayQueueEntry(context.Context, string) error               { return nil }
func (b *benchBackend) RemoveQueueEntry(context.Context, string) error             { return nil }
func (b *benchBackend) MoveQueueEntry(context.Context, string, int) error          { return nil }
func (b *benchBackend) TogglePlayback(context.Context) error                       { return nil }
func (b *benchBackend) Next(context.Context) error                                 { return nil }
func (b *benchBackend) Seek(context.Context, uint64) error                         { return nil }
func (b *benchBackend) SetVolume(context.Context, float32) error                   { return nil }
func (b *benchBackend) SetPitch(context.Context, int8) error                       { return nil }
func (b *benchBackend) SetTempo(context.Context, float32) error                    { return nil }
func (b *benchBackend) SetStemLevels(context.Context, model.StemLevels) error      { return nil }
func (b *benchBackend) SetPreviewStemLevel(context.Context, string, float32) error { return nil }
func (b *benchBackend) LyricsVersion() (uint64, bool)                              { return b.lyricsSvc.Version(), true }
func (b *benchBackend) Lyrics(ctx context.Context, songID string) (model.LyricsDocument, error) {
	b.lyricsHit.Add(1)
	return b.lyricsSvc.Lyrics(ctx, songID, nil)
}
func (b *benchBackend) AdjustLyricsOffset(ctx context.Context, songID string, deltaMS int64, reset bool) error {
	if reset {
		return b.lyricsSvc.SetOffset(ctx, songID, 0)
	}
	doc, err := b.lyricsSvc.Lyrics(ctx, songID, nil)
	if err != nil {
		return err
	}
	return b.lyricsSvc.SetOffset(ctx, songID, doc.OffsetMS+deltaMS)
}
func (b *benchBackend) MicrophoneState(context.Context) model.MicrophoneState {
	return model.MicrophoneState{Enabled: true, Running: true, Gain: 1, Reverb: 0.25, PopFilter: true}
}
func (b *benchBackend) MicrophoneLevel(context.Context) float32 {
	return float32(b.micLevel.Load()%100) / 100.0
}
func (b *benchBackend) SetMicrophoneEnabled(context.Context, bool) error            { return nil }
func (b *benchBackend) SetMicrophoneLevels(context.Context, float32, float32) error { return nil }
func (b *benchBackend) SetMicrophonePopFilter(context.Context, bool) error          { return nil }
func (b *benchBackend) FeedMicrophonePCM(uint32, []float32)                         {}

func TestSSESteadyStateZeroQueriesAcross20Clients(t *testing.T) {
	backend := newBenchBackend(t)
	ps := newPhoneServer(backend, testToken, func() string { return "en" }, nil)
	defer ps.close()

	ctx := context.Background()
	initial := ps.buildSnapshot(ctx)
	clients := make([]*sseClient, 20)
	for i := range clients {
		c := newSSEClient()
		ps.mu.Lock()
		ps.trusted.clients[c] = struct{}{}
		ps.mu.Unlock()
		clients[i] = c
	}

	broadcaster := sseBroadcasterState{
		lastState: initial,
		lastTick:  tickFromState(initial),
		hasLast:   true,
	}

	// Warmed caches: reset counters and run 10 steady-state playback ticks.
	lyricsBefore := backend.lyricsHit.Load()
	for i := range 10 {
		backend.pos.Store(uint64(2000 + i*500))
		backend.micLevel.Add(7)
		next := ps.buildSnapshot(ctx)
		frame, isState, ok := broadcaster.step(next)
		if !ok || isState {
			t.Fatalf("tick %d: expected lightweight tick frame, got ok=%v isState=%v", i, ok, isState)
		}
		if len(frame) > 256 {
			t.Fatalf("tick %d frame too large: %d bytes (%s)", i, len(frame), frame)
		}
		ps.broadcastFrame(&ps.trusted, frame, isState)
		for _, c := range clients {
			sf, tf := c.takePending()
			if sf != nil || len(tf) == 0 {
				t.Fatalf("client did not receive tick frame: state=%v tick=%v", sf, tf)
			}
		}
	}
	if got := backend.lyricsHit.Load() - lyricsBefore; got != 0 {
		t.Fatalf("steady-state ticks called backend.Lyrics %d times, want 0", got)
	}
}

func BenchmarkPhoneSSE_SingleTick(b *testing.B) {
	benchmarkPhoneSSETicks(b, 1)
}

func BenchmarkPhoneSSE_ConcurrentClientsTick(b *testing.B) {
	for _, n := range []int{1, 5, 10, 20} {
		b.Run(fmt.Sprintf("clients=%d", n), func(b *testing.B) {
			benchmarkPhoneSSETicks(b, n)
		})
	}
}

func benchmarkPhoneSSETicks(b *testing.B, clientCount int) {
	backend := newBenchBackend(b)
	ps := newPhoneServer(backend, testToken, func() string { return "en" }, nil)
	defer ps.close()

	ctx := context.Background()
	initial := ps.buildSnapshot(ctx)
	clients := make([]*sseClient, clientCount)
	for i := range clients {
		c := newSSEClient()
		ps.mu.Lock()
		ps.trusted.clients[c] = struct{}{}
		ps.mu.Unlock()
		clients[i] = c
	}

	broadcaster := sseBroadcasterState{
		lastState: initial,
		lastTick:  tickFromState(initial),
		hasLast:   true,
	}

	b.ReportAllocs()
	b.ResetTimer()
	var totalBytes int64
	for i := 0; i < b.N; i++ {
		backend.pos.Add(500)
		backend.micLevel.Add(3)
		next := ps.buildSnapshot(ctx)
		if frame, isState, ok := broadcaster.step(next); ok {
			ps.broadcastFrame(&ps.trusted, frame, isState)
			totalBytes += int64(len(frame)) * int64(clientCount)
			for _, c := range clients {
				_, _ = c.takePending()
			}
		}
	}
	b.StopTimer()
	if b.N > 0 {
		b.ReportMetric(float64(totalBytes)/float64(b.N), "bytes/tick")
		b.ReportMetric(float64(totalBytes)/float64(b.N)/float64(clientCount), "bytes/client")
	}
}
