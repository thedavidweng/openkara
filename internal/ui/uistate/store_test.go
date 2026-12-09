package uistate

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/cdg"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

type queuedPoster struct {
	mu    sync.Mutex
	queue []func()
}

func (p *queuedPoster) post(fn func()) {
	p.mu.Lock()
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
}

func (p *queuedPoster) pending() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.queue) != 0
}

func (p *queuedPoster) drain() {
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.mu.Unlock()
			return
		}
		fn := p.queue[0]
		p.queue = p.queue[1:]
		p.mu.Unlock()
		fn()
	}
}

func waitForQueued(t *testing.T, poster *queuedPoster) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if poster.pending() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for a posted UI update")
}

func writeStoreTestWAV(t *testing.T, path string) {
	t.Helper()
	const sampleRate, channels, frames = 8000, 2, 800
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	dataSize := uint32(frames * channels * 2)
	write := func(v any) {
		if err := binary.Write(file, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = file.WriteString("RIFF")
	write(36 + dataSize)
	_, _ = file.WriteString("WAVEfmt ")
	write(uint32(16))
	write(uint16(1))
	write(uint16(channels))
	write(uint32(sampleRate))
	write(uint32(sampleRate * channels * 2))
	write(uint16(channels * 2))
	write(uint16(16))
	_, _ = file.WriteString("data")
	write(dataSize)
	for range frames * channels {
		write(int16(math.Round(0.1 * 32767)))
	}
}

func testConfig(t *testing.T, libraryRoot string) *config.Manager {
	t.Helper()
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := config.LibraryIDForPath(libraryRoot)
	if err := manager.Update(func(cfg *config.AppConfig) {
		cfg.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: id, DisplayName: "Test", RootPath: libraryRoot}}
		cfg.ActiveLibraryID = &id
	}); err != nil {
		t.Fatal(err)
	}
	return manager
}

func TestHooksBridgePlaybackQueueAndLyrics(t *testing.T) {
	libraryRoot := t.TempDir()
	wavPath := filepath.Join(libraryRoot, "song-1.wav")
	writeStoreTestWAV(t, wavPath)

	factory, _ := audio.NewHeadlessPlayerFactory()
	engine := audio.NewEngine(audio.MapSongResolver{"song-1": {Hash: "song-1", FilePath: &wavPath, AudioSourceKind: model.AudioSourceOriginal}}, audio.WithPlayerFactory(factory))
	defer engine.Close()
	manager := testConfig(t, libraryRoot)
	lyricsService := app.NewLyricsService(manager)
	defer lyricsService.Close()

	poster := &queuedPoster{}
	store := NewAppStore(&app.Services{Audio: engine, Lyrics: lyricsService, Config: manager}, poster.post)
	store.SubscribeEvents(context.Background())

	snapshot, err := engine.Load(context.Background(), "song-1", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	waitForQueued(t, poster)
	poster.drain()
	if got := store.Playback.Get(); !got.IsPlaying || got.SongID == nil || *got.SongID != "song-1" {
		t.Fatalf("playback snapshot not bridged: %+v", got)
	}
	if got := store.Playback.Get(); got.PositionMS != snapshot.PositionMS {
		t.Fatalf("playback position = %d, want %d", got.PositionMS, snapshot.PositionMS)
	}

	if _, err := engine.Enqueue(context.Background(), []string{"song-1"}, "singer"); err != nil {
		t.Fatal(err)
	}
	waitForQueued(t, poster)
	poster.drain()
	if got := store.Queue.Get(); len(got) != 1 || got[0].SongID != "song-1" {
		t.Fatalf("queue not bridged: %+v", got)
	}

	if err := lyricsService.Save(context.Background(), "song-1", "[00:01.00]hello"); err != nil {
		t.Fatal(err)
	}
	waitForQueued(t, poster)
	poster.drain()
	if got := store.Lyrics.Get(); got == nil || got.SongID != "song-1" {
		t.Fatalf("lyrics not bridged: %+v", got)
	}
}

func TestPlaybackStructureComparisonIgnoresPosition(t *testing.T) {
	songID := "song-position"
	duration := uint64(10000)
	a := model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true, PositionMS: 1000, DurationMS: &duration, Volume: 0.8, TempoRate: 1}
	b := a
	b.PositionMS = 2000
	if !samePlaybackStructure(a, b) {
		t.Fatal("position-only tick must not count as a structural playback change")
	}
	b.Volume = 0.5
	if samePlaybackStructure(a, b) {
		t.Fatal("volume change must count as a structural playback change")
	}
}

func TestDialogsToastsAndRunValue(t *testing.T) {
	poster := &queuedPoster{}
	store := NewAppStore(nil, poster.post)

	store.ShowDialog(ActiveDialogState{Kind: DialogConfirmation, Confirmation: &ConfirmationDialog{Title: "Delete?"}})
	poster.drain()
	if got := store.ActiveDialog.Get(); got.Kind != DialogConfirmation || got.Confirmation == nil {
		t.Fatalf("dialog not shown: %+v", got)
	}
	store.CloseDialog()
	poster.drain()
	if got := store.ActiveDialog.Get(); got.Kind != DialogNone {
		t.Fatalf("dialog not closed: %+v", got)
	}

	store.ReportError("Save song", errors.New("disk full"))
	poster.drain()
	toasts := store.Toasts.Get()
	if len(toasts) != 1 || toasts[0].Kind != ToastError || toasts[0].Message != "disk full" {
		t.Fatalf("error toast not recorded: %+v", toasts)
	}
	store.DismissToast(toasts[0].ID)
	poster.drain()
	if got := store.Toasts.Get(); len(got) != 0 {
		t.Fatalf("toast not dismissed: %+v", got)
	}

	store.RunValue("load value", func(context.Context) (any, error) {
		return "done", nil
	}, func(value any) {
		store.SearchQuery.Set(value.(string))
	})
	waitForQueued(t, poster)
	poster.drain()
	if got := store.SearchQuery.Get(); got != "done" {
		t.Fatalf("RunValue result = %q", got)
	}
}

func TestToastCapAndSidebarClamp(t *testing.T) {
	poster := &queuedPoster{}
	store := NewAppStore(nil, poster.post)
	for range 7 {
		store.Notify(ToastInfo, "title", "message")
	}
	poster.drain()
	if got := store.Toasts.Get(); len(got) != 5 || got[0].ID != "toast-3" || got[4].ID != "toast-7" {
		t.Fatalf("toast cap mismatch: %+v", got)
	}
	store.SetSidebarWidth(1000)
	poster.drain()
	if got := store.SidebarWidth.Get(); got != SidebarMaxWidth {
		t.Fatalf("sidebar width = %v", got)
	}
	store.SetSidebarWidth(10)
	poster.drain()
	if got := store.SidebarWidth.Get(); got != SidebarMinWidth {
		t.Fatalf("sidebar width = %v", got)
	}
}

func TestThemePreferenceInitializesDarkMode(t *testing.T) {
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	theme := config.ThemeSystem
	if err := manager.Update(func(c *config.AppConfig) { c.ThemePreference = &theme }); err != nil {
		t.Fatal(err)
	}
	services := &app.Services{Config: manager}
	poster := func(fn func()) { fn() }
	if got := NewAppStore(services, poster, func() bool { return true }).DarkMode.Peek(); !got {
		t.Fatal("system dark should initialize dark mode")
	}
	if got := NewAppStore(services, poster, func() bool { return false }).DarkMode.Peek(); got {
		t.Fatal("system light should initialize light mode")
	}
	light := config.ThemeLight
	if err := manager.Update(func(c *config.AppConfig) { c.ThemePreference = &light }); err != nil {
		t.Fatal(err)
	}
	if got := NewAppStore(services, poster, func() bool { return true }).DarkMode.Peek(); got {
		t.Fatal("explicit light should initialize light mode")
	}
}

func TestCdgFramePumpAndClear(t *testing.T) {
	service := cdg.NewService()
	packets := make([]cdg.Packet, 100)
	var preset [16]byte
	preset[0] = 3
	packets[0] = cdg.Packet{Command: cdg.CommandCDG, Instruction: 1, Data: preset}
	service.LoadPackets("cdg-song", packets, 7)
	poster := &queuedPoster{}
	store := NewAppStore(&app.Services{CDG: service}, poster.post)

	songID := "cdg-song"
	snapshot := model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true, PositionMS: 100, TransportGeneration: 7}
	service.ObservePlayback(model.PlaybackPositionEvent{MS: 100, TransportGeneration: 7, Snapshot: snapshot})
	store.Playback.Set(snapshot)
	store.handlePlaybackMediaKey(playbackMediaKeyFor(snapshot, 100), playbackMediaKey{})
	waitForQueued(t, poster)
	poster.drain()
	if got := store.CdgFrame.Get(); got == nil || got.TransportGeneration != 7 || len(got.RGBA) == 0 {
		t.Fatalf("cdg frame not pumped: %+v", got)
	}

	idle := model.PlaybackSnapshot{State: model.PlaybackIdle, TransportGeneration: 8}
	store.Playback.Set(idle)
	store.handlePlaybackMediaKey(playbackMediaKeyFor(idle, 0), playbackMediaKeyFor(snapshot, 100))
	waitForQueued(t, poster)
	poster.drain()
	if got := store.CdgFrame.Get(); got != nil {
		t.Fatalf("cdg frame not cleared at playback end: %+v", got)
	}
}
