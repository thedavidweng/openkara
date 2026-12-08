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
