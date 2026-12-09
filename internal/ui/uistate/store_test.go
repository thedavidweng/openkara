package uistate

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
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

func TestEventBridgePlaybackQueueAndLyrics(t *testing.T) {
	bus := events.NewBus()
	poster := &queuedPoster{}
	store := NewAppStore(&contracts.RuntimeServices{Events: bus}, poster.post)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store.SubscribeEvents(ctx)

	songID := "song-1"
	snapshot := model.PlaybackSnapshot{
		SongID:         &songID,
		State:          model.PlaybackPlaying,
		IsPlaying:      true,
		PositionMS:     1234,
		StemVolumes:    model.StemLevels{Vocals: 0.4, Accompaniment: 1, Master: 0.8},
		PitchSemitones: 2,
		TempoRate:      1.1,
	}
	events.Publish(bus, events.PlaybackStateChanged, snapshot)
	waitForQueued(t, poster)
	poster.drain()
	if got := store.Playback.Get(); !got.IsPlaying || got.PositionMS != 1234 {
		t.Fatalf("playback snapshot not bridged: %+v", got)
	}
	if got := store.StemLevels.Get(); got.Vocals != 0.4 || got.Master != 0.8 {
		t.Fatalf("stem mirror not updated: %+v", got)
	}
	if got := store.PitchSemitones.Get(); got != 2 {
		t.Fatalf("pitch mirror = %d", got)
	}
	if got := store.TempoRatio.Get(); got != 1.1 {
		t.Fatalf("tempo mirror = %v", got)
	}

	events.Publish(bus, events.QueueUpdated, events.QueueUpdatedEvent{Queue: []model.QueueItem{{ID: "entry-1", SongID: songID}}})
	waitForQueued(t, poster)
	poster.drain()
	if got := store.Queue.Get(); len(got) != 1 || got[0].ID != "entry-1" {
		t.Fatalf("queue not bridged: %+v", got)
	}

	doc := &model.LyricsDocument{SongID: songID, OffsetMS: 120}
	events.Publish(bus, events.LyricsUpdated, events.LyricsUpdatedEvent{SongID: songID, Lyrics: doc})
	waitForQueued(t, poster)
	poster.drain()
	if store.Lyrics.Get() != doc || store.LyricsOffsetMs.Get() != 120 {
		t.Fatalf("lyrics not bridged")
	}
}

func TestPlaybackPositionTicksDoNotRewriteStructuralPlayback(t *testing.T) {
	bus := events.NewBus()
	poster := &queuedPoster{}
	store := NewAppStore(&contracts.RuntimeServices{Events: bus}, poster.post)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store.SubscribeEvents(ctx)

	songID := "song-position"
	duration := uint64(10000)
	snapshot := model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true, PositionMS: 1000, DurationMS: &duration, Volume: 0.8, TempoRate: 1}
	events.Publish(bus, events.PlaybackStateChanged, snapshot)
	waitForQueued(t, poster)
	poster.drain()

	tick := snapshot
	tick.PositionMS = 2000
	events.Publish(bus, events.PlaybackPosition, model.PlaybackPositionEvent{MS: 2000, TransportGeneration: tick.TransportGeneration, Snapshot: tick})
	waitForQueued(t, poster)
	poster.drain()
	if got := store.PlaybackPositionMS.Get(); got != 2000 {
		t.Fatalf("position signal = %d", got)
	}
	if got := store.Playback.Get().PositionMS; got != 1000 {
		t.Fatalf("position tick rewrote structural playback signal to %d", got)
	}

	tick.Volume = 0.5
	events.Publish(bus, events.PlaybackPosition, model.PlaybackPositionEvent{MS: 2100, TransportGeneration: tick.TransportGeneration, Snapshot: tick})
	waitForQueued(t, poster)
	poster.drain()
	if got := store.Playback.Get(); got.Volume != 0.5 || got.PositionMS != 2000 {
		t.Fatalf("structural position snapshot not bridged: %+v", got)
	}
	if got := store.PlaybackPositionMS.Get(); got != 2100 {
		t.Fatalf("structural event position signal = %d", got)
	}
}

func TestEventBridgeSeparationStreamingAndRemote(t *testing.T) {
	bus := events.NewBus()
	poster := &queuedPoster{}
	store := NewAppStore(&contracts.RuntimeServices{Events: bus}, poster.post)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store.SubscribeEvents(ctx)

	events.Publish(bus, events.SeparationProgress, model.SeparationProgress{SongID: "song", Percent: 42})
	waitForQueued(t, poster)
	poster.drain()
	status := store.SeparationProgress.Get()["song"]
	if status.State != model.SeparationRunning || status.Percent != 42 {
		t.Fatalf("separation progress not merged: %+v", status)
	}

	events.Publish(bus, events.StreamingImportProgress, model.StreamingImportEvent{SourceID: "source", JobID: "job", Completed: 2, Total: 5})
	waitForQueued(t, poster)
	poster.drain()
	events.Publish(bus, events.StreamingImportComplete, model.StreamingImportProgress{SourceID: "source", Status: model.StreamingImportCompleted})
	waitForQueued(t, poster)
	poster.drain()
	importState := store.StreamingImport.Get()
	if importState == nil || importState.Active || importState.JobID != "job" || importState.Result == nil {
		t.Fatalf("streaming import not bridged: %+v", importState)
	}

	conflict := model.RemoteConflict{OperationID: "op", RemoteGeneration: 1}
	events.Publish(bus, events.RemoteConflict, conflict)
	waitForQueued(t, poster)
	poster.drain()
	conflict.RemoteGeneration = 2
	events.Publish(bus, events.RemoteConflict, conflict)
	waitForQueued(t, poster)
	poster.drain()
	conflicts := store.RemoteConflicts.Get()
	if len(conflicts) != 1 || conflicts[0].RemoteGeneration != 2 {
		t.Fatalf("remote conflict was not upserted: %+v", conflicts)
	}

	events.Publish(bus, events.SourceRegistryLink, events.SourceRegistryLinkEvent{RegistryID: "official", DeepLinkURL: "openkara://registry"})
	waitForQueued(t, poster)
	poster.drain()
	if got := store.PendingRegistryURL.Get(); got != "openkara://registry" {
		t.Fatalf("registry URL = %q", got)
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
	dir := t.TempDir()
	manager, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	theme := config.ThemeSystem
	if err := manager.Update(func(c *config.AppConfig) { c.ThemePreference = &theme }); err != nil {
		t.Fatal(err)
	}
	services := &contracts.RuntimeServices{Config: manager}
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

type autoLyricsFake struct {
	mu        sync.Mutex
	calls     []string
	entered   chan string
	cancelled chan string
	completed chan string
}

func (f *autoLyricsFake) Lyrics(ctx context.Context, songID string, _ *uint64) (model.LyricsDocument, error) {
	f.mu.Lock()
	f.calls = append(f.calls, songID)
	f.mu.Unlock()
	if songID == "first" {
		f.entered <- songID
		<-ctx.Done()
		f.cancelled <- songID
		// A stale success must still be ignored after cancellation.
		return model.LyricsDocument{SongID: songID, OffsetMS: 1}, nil
	}
	f.completed <- songID
	return model.LyricsDocument{SongID: songID, OffsetMS: 2}, nil
}
func (f *autoLyricsFake) FetchOnline(context.Context, string) (model.LyricsFetchResult, error) {
	return model.LyricsFetchResult{}, nil
}
func (f *autoLyricsFake) RetryWordTimed(context.Context, string) (model.LyricsFetchResult, error) {
	return model.LyricsFetchResult{}, nil
}
func (f *autoLyricsFake) Save(context.Context, string, string) error             { return nil }
func (f *autoLyricsFake) Import(context.Context, string, string) error           { return nil }
func (f *autoLyricsFake) Delete(context.Context, string) error                   { return nil }
func (f *autoLyricsFake) SetOffset(context.Context, string, int64) error         { return nil }
func (f *autoLyricsFake) InvalidateDeletedSongs(context.Context, []string) error { return nil }

func TestAutoLyricsLoadCancelsStaleSong(t *testing.T) {
	lyrics := &autoLyricsFake{entered: make(chan string, 2), cancelled: make(chan string, 2), completed: make(chan string, 2)}
	poster := &queuedPoster{}
	store := NewAppStore(&contracts.RuntimeServices{Lyrics: lyrics}, poster.post)

	first := "first"
	store.Playback.Set(model.PlaybackSnapshot{SongID: &first, State: model.PlaybackPlaying, IsPlaying: true, TransportGeneration: 1})
	select {
	case <-lyrics.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first lyrics load did not start")
	}

	second := "second"
	store.Playback.Set(model.PlaybackSnapshot{SongID: &second, State: model.PlaybackPlaying, IsPlaying: true, TransportGeneration: 2})
	select {
	case <-lyrics.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("stale lyrics load was not cancelled")
	}
	select {
	case <-lyrics.completed:
	case <-time.After(2 * time.Second):
		t.Fatal("second lyrics load did not complete")
	}
	waitForQueued(t, poster)
	poster.drain()
	if got := store.Lyrics.Get(); got == nil || got.SongID != second || got.OffsetMS != 2 {
		t.Fatalf("stale lyrics response won: %+v", got)
	}

	store.Playback.Set(model.PlaybackSnapshot{State: model.PlaybackIdle, TransportGeneration: 3})
	waitForQueued(t, poster)
	poster.drain()
	if got := store.Lyrics.Get(); got != nil {
		t.Fatalf("lyrics not cleared when playback emptied: %+v", got)
	}
}

type fakeCdgBridgeService struct {
	mu    sync.Mutex
	calls int
	frame model.CdgFrame
}

func (f *fakeCdgBridgeService) Status(context.Context) (model.CdgStatus, error) {
	return model.CdgStatus{}, nil
}
func (f *fakeCdgBridgeService) Frame(context.Context) (model.CdgFrame, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.frame, nil
}
func (f *fakeCdgBridgeService) InvalidateDeletedSongs(context.Context, []string) error { return nil }

func TestCdgFramePumpAndClear(t *testing.T) {
	rgba := make([]byte, 288*192*4)
	service := &fakeCdgBridgeService{frame: model.CdgFrame{TransportGeneration: 7, FrameVersion: 3, Width: 288, Height: 192, RGBA: rgba}}
	poster := &queuedPoster{}
	store := NewAppStore(&contracts.RuntimeServices{CDG: service}, poster.post)

	songID := "cdg-song"
	store.Playback.Set(model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true, PositionMS: 100, TransportGeneration: 7})
	waitForQueued(t, poster)
	poster.drain()
	if got := store.CdgFrame.Get(); got == nil || got.FrameVersion != 3 || got.TransportGeneration != 7 {
		t.Fatalf("cdg frame not pumped: %+v", got)
	}
	service.mu.Lock()
	calls := service.calls
	service.mu.Unlock()
	if calls == 0 {
		t.Fatal("cdg service frame was never requested")
	}

	store.Playback.Set(model.PlaybackSnapshot{State: model.PlaybackIdle, TransportGeneration: 8})
	waitForQueued(t, poster)
	poster.drain()
	if got := store.CdgFrame.Get(); got != nil {
		t.Fatalf("cdg frame not cleared at playback end: %+v", got)
	}
}
