package state

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/cdg"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/separator"
	"github.com/thedavidweng/openkara/internal/sourcehost"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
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

func (p *queuedPoster) runNext() bool {
	p.mu.Lock()
	if len(p.queue) == 0 {
		p.mu.Unlock()
		return false
	}
	fn := p.queue[0]
	p.queue = p.queue[1:]
	p.mu.Unlock()
	fn()
	return true
}

func (p *queuedPoster) drain() {
	for p.runNext() {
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
	samples := make([]int16, frames*channels)
	for i := range samples {
		samples[i] = 3277
	}
	write(samples)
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

func TestDialogsToastsAndRunValue(t *testing.T) {
	poster := &queuedPoster{}
	store := NewStore(nil, poster.post)

	store.ReportError("Save song", errors.New("disk full"))
	poster.drain()
	toasts := store.Toasts.Get()
	if len(toasts) != 1 || toasts[0].Kind != ToastError || toasts[0].Message != "disk full" {
		t.Fatalf("error toast not recorded: %+v", toasts)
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

func TestStreamingPlaybackSnapshotSetsCurrentSongMetadata(t *testing.T) {
	poster := &queuedPoster{}
	store := NewStore(nil, poster.post)
	songID := model.StreamingQueueID("source", "remote 1")
	title, artist := "Stream Song", "Stream Artist"
	duration := uint64(123000)
	store.ApplyPlaybackSnapshot(model.PlaybackSnapshot{SongID: &songID, Title: &title, Artist: &artist, DurationMS: &duration, State: model.PlaybackPlaying, IsPlaying: true})
	current := store.CurrentSong.Peek()
	if current == nil || current.Hash != songID || current.Title == nil || *current.Title != title || current.Artist == nil || *current.Artist != artist || current.DurationMS != int64(duration) {
		t.Fatalf("stream current song metadata wrong: %+v", current)
	}
	if len(store.Songs.Peek()) != 0 {
		t.Fatalf("stream playback created library songs: %+v", store.Songs.Peek())
	}
}

func TestReportErrorUsesLocalizedPlaybackAndSourceMessages(t *testing.T) {
	poster := &queuedPoster{}
	store := NewStore(&app.Services{I18n: i18n.Must("en")}, poster.post)

	cases := []struct {
		err  error
		want string
	}{
		{audio.ErrNoTrack, "Nothing is playing"},
		{audio.ErrQueueEmpty, "Queue is empty"},
		{&sourcehost.ProtocolError{Code: "internal", Message: "Source request failed (internal). Retry, sign in, or update the source as appropriate."}, "Something went wrong"},
		{&sourcehost.ProtocolError{Code: "session_expired", Message: "Source request failed (session_expired)."}, "The Streaming Source session expired. Sign in again."},
	}
	for _, tc := range cases {
		store.ReportError("Play", tc.err)
		poster.drain()
		toasts := store.Toasts.Get()
		if len(toasts) == 0 || toasts[len(toasts)-1].Message != tc.want {
			t.Fatalf("error %v toast = %+v, want %q", tc.err, toasts, tc.want)
		}
	}
}

func TestRemotePlaybackEventsProjectReconnectState(t *testing.T) {
	poster := &queuedPoster{}
	store := NewStore(nil, poster.post)
	songID := model.StreamingQueueID("source", "remote")

	store.ApplyRemotePlaybackReconnect(model.RemotePlaybackReconnectEvent{SongID: songID, Attempt: 2, MaxAttempts: 3, Reason: "network"})
	if got := store.RemotePlayback.Peek(); got.State != RemotePlaybackReconnecting || got.SongID != songID || got.Attempt != 2 || got.MaxAttempts != 3 || got.Reason != "network" {
		t.Fatalf("reconnect projection wrong: %+v", got)
	}
	store.ApplyRemotePlaybackResync(model.RemotePlaybackResyncEvent{SongID: songID, RequestedPositionMS: 5000, ActualPositionMS: 4800})
	if got := store.RemotePlayback.Peek(); got.State != RemotePlaybackResynced || got.ResyncDeltaMS == nil || *got.ResyncDeltaMS != 200 {
		t.Fatalf("resync projection wrong: %+v", got)
	}
	store.ApplyRemotePlaybackFailed(model.RemotePlaybackFailedEvent{SongID: songID, Reason: "permanent"})
	if got := store.RemotePlayback.Peek(); got.State != RemotePlaybackFailed || got.Reason != "permanent" {
		t.Fatalf("failure projection wrong: %+v", got)
	}

	store.handlePlaybackSongChange("", songID)
	if got := store.RemotePlayback.Peek(); got.State != RemotePlaybackIdle || got.SongID != "" {
		t.Fatalf("playback end did not reset remote state: %+v", got)
	}
}

func TestToastCapAndSidebarClamp(t *testing.T) {
	poster := &queuedPoster{}
	store := NewStore(nil, poster.post)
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

func TestToastAutoDismiss(t *testing.T) {
	oldDelay := toastAutoDismissDelay
	toastAutoDismissDelay = 25 * time.Millisecond
	defer func() { toastAutoDismissDelay = oldDelay }()

	poster := &queuedPoster{}
	store := NewStore(nil, poster.post)
	timerCount := func() int {
		store.toastTimersMu.Lock()
		defer store.toastTimersMu.Unlock()
		return len(store.toastTimers)
	}
	hasToast := func(id string) bool {
		return slices.ContainsFunc(store.Toasts.Peek(), func(toast ToastNotification) bool { return toast.ID == id })
	}
	waitFor := func(condition func() bool) bool {
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			poster.drain()
			if condition() {
				return true
			}
			time.Sleep(time.Millisecond)
		}
		poster.drain()
		return condition()
	}

	successID := store.Notify(ToastSuccess, "saved", "done")
	infoID := store.Notify(ToastInfo, "sync", "started")
	if !waitFor(func() bool { return !hasToast(successID) && !hasToast(infoID) && timerCount() == 0 }) {
		t.Fatalf("success/info toasts did not auto-dismiss: toasts=%+v timers=%d", store.Toasts.Peek(), timerCount())
	}

	persistent := []string{
		store.Notify(ToastError, "error", "keep"),
		store.Notify(ToastWarning, "warning", "keep"),
		store.Notify(ToastProgress, "progress", "keep"),
	}
	time.Sleep(2 * toastAutoDismissDelay)
	poster.drain()
	for _, id := range persistent {
		if !hasToast(id) {
			t.Fatalf("persistent toast %s auto-dismissed: %+v", id, store.Toasts.Peek())
		}
	}
	for _, id := range persistent {
		store.DismissToast(id)
	}
	poster.drain()

	manualID := store.Notify(ToastSuccess, "manual", "dismiss")
	store.DismissToast(manualID)
	poster.drain()
	if timerCount() != 0 {
		t.Fatalf("manual dismiss left %d toast timers", timerCount())
	}

	firstID := store.Notify(ToastInfo, "first", "evicted")
	for range 5 {
		store.Notify(ToastInfo, "next", "toast")
	}
	poster.drain()
	store.toastTimersMu.Lock()
	_, firstTimerLingering := store.toastTimers[firstID]
	store.toastTimersMu.Unlock()
	if firstTimerLingering || hasToast(firstID) {
		t.Fatalf("evicted toast still present or timed: present=%v timer=%v", hasToast(firstID), firstTimerLingering)
	}
	if !waitFor(func() bool { return len(store.Toasts.Peek()) == 0 && timerCount() == 0 }) {
		t.Fatalf("remaining timed toasts did not clean up: toasts=%+v timers=%d", store.Toasts.Peek(), timerCount())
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
	if got := NewStore(services, poster, func() bool { return true }).DarkMode.Peek(); !got {
		t.Fatal("system dark should initialize dark mode")
	}
	if got := NewStore(services, poster, func() bool { return false }).DarkMode.Peek(); got {
		t.Fatal("system light should initialize light mode")
	}
	light := config.ThemeLight
	if err := manager.Update(func(c *config.AppConfig) { c.ThemePreference = &light }); err != nil {
		t.Fatal(err)
	}
	if got := NewStore(services, poster, func() bool { return true }).DarkMode.Peek(); got {
		t.Fatal("explicit light should initialize light mode")
	}
}

func TestStreamingPreviewIsKnownWithoutCDG(t *testing.T) {
	store := NewStore(&app.Services{}, func(fn func()) { fn() })
	if !store.songKnownWithoutCDG(model.StreamingQueueID("source", "remote")) {
		t.Fatal("streaming preview unexpectedly treated as CDG-capable library media")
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
	store := NewStore(&app.Services{CDG: service}, poster.post)

	songID := "cdg-song"
	snapshot := model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true, PositionMS: 100, TransportGeneration: 7}
	service.ObservePlayback(model.PlaybackPositionEvent{MS: 100, TransportGeneration: 7, Snapshot: snapshot})
	store.Playback.Set(snapshot)
	store.handlePlaybackMediaKey(PlaybackMediaKeyFor(snapshot, 100), PlaybackMediaKey{})
	waitForQueued(t, poster)
	poster.drain()
	if got := store.CdgFrame.Get(); got == nil || got.TransportGeneration != 7 || len(got.RGBA) == 0 {
		t.Fatalf("cdg frame not pumped: %+v", got)
	}

	idle := model.PlaybackSnapshot{State: model.PlaybackIdle, TransportGeneration: 8}
	store.Playback.Set(idle)
	store.handlePlaybackMediaKey(PlaybackMediaKeyFor(idle, 0), PlaybackMediaKeyFor(snapshot, 100))
	waitForQueued(t, poster)
	poster.drain()
	if got := store.CdgFrame.Get(); got != nil {
		t.Fatalf("cdg frame not cleared at playback end: %+v", got)
	}
}

func TestInitialPlaybackUsesAudibleDefaultVolume(t *testing.T) {
	store := NewStore(nil, func(fn func()) { fn() })
	if got := store.Playback.Peek().Volume; got != 1 {
		t.Fatalf("initial playback volume = %v, want 1", got)
	}
}

func TestSeparateSongsWaitsForModelBootstrap(t *testing.T) {
	batches := make(chan model.BatchSeparationStatus, 4)
	svc := separator.NewService(separator.ServiceOptions{
		AppDataDir: t.TempDir(),
		BackendFactory: func(context.Context, string, model.ExecutionProvider) (separator.InferenceBackend, error) {
			return nil, errors.New("no backend")
		},
	})
	svc.SetHooks(separator.Hooks{Batch: func(status model.BatchSeparationStatus) { batches <- status }})
	poster := &queuedPoster{}
	store := NewStore(&app.Services{Separator: svc}, poster.post)

	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapDownloading})
	store.SeparateSongs([]string{"song"})
	poster.drain()
	select {
	case batch := <-batches:
		t.Fatalf("separation started while the model was downloading: %+v", batch)
	case <-time.After(30 * time.Millisecond):
	}

	store.ModelBootstrap.Set(model.ModelBootstrapStatus{State: model.ModelBootstrapReady})
	store.SeparateSongs([]string{"song"})
	poster.drain()
	select {
	case batch := <-batches:
		if batch.Total != 1 {
			t.Fatalf("batch total = %+v", batch)
		}
	case <-time.After(time.Second):
		t.Fatal("separation did not start after the model became ready")
	}
}

func TestRefreshLibraryLoadsStoredSeparations(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	librarySvc, err := library.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer librarySvc.Close()
	root := filepath.Join(t.TempDir(), "library")
	if _, err := librarySvc.AddLocalLibrary(ctx, root); err != nil {
		t.Fatal(err)
	}
	if _, err := librarySvc.ImportSongs(ctx, []string{"../../remote/testdata/old-manifest-library/media/fixture-song.mp3"}, model.ImportSongsOptions{}); err != nil {
		t.Fatal(err)
	}
	songs, err := librarySvc.ListSongs(ctx)
	if err != nil || len(songs) != 1 {
		t.Fatalf("imported songs %#v %v", songs, err)
	}
	song := songs[0].Hash
	vocals, accomp := filepath.Join(root, "stems", song, "vocals.ogg"), filepath.Join(root, "stems", song, "accompaniment.ogg")
	for _, path := range []string{vocals, accomp} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("stem"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := librarySvc.SeparatorStemStore().SaveStems(ctx, separator.StemCacheRecord{SongID: song, Mode: model.StemModeTwo, Paths: model.StemPaths{Vocals: &vocals, Accomp: &accomp}}); err != nil {
		t.Fatal(err)
	}
	sep := separator.NewService(separator.ServiceOptions{AppDataDir: t.TempDir(), StemStore: librarySvc.SeparatorStemStore()})
	poster := &queuedPoster{}
	store := NewStore(&app.Services{Library: librarySvc, Separator: sep}, poster.post)
	store.RefreshLibrary()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		poster.drain()
		if store.SeparationProgress.Peek()[song].State == model.SeparationCompleted {
			return
		}
	}
	t.Fatalf("stored separations were not loaded: %#v", store.SeparationProgress.Peek())
}

func TestSetSourceEnabledUpdatesOptimistically(t *testing.T) {
	dataRoot := t.TempDir()
	seed := `{"generation":4,"sources":{"demo":{"enabled":false,"active":{"manifest":{"source_id":"demo","name":"Demo","version":"1.0.0"},"package_dir":"missing"}}}}`
	if err := os.WriteFile(filepath.Join(dataRoot, "state.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	host, err := sourcehost.New(sourcehost.Options{
		DataRoot:    dataRoot,
		Credentials: credentials.NewMemoryStore(),
	})
	if err != nil {
		t.Fatal(err)
	}
	poster := &queuedPoster{}
	store := NewStore(&app.Services{SourceHost: host}, poster.post)
	store.StreamingSources.Set([]model.StreamingSource{
		{SourceID: "demo", Name: "Demo", Enabled: false, State: model.SourceDisabled},
	})
	synctest.Test(t, func(t *testing.T) {
		check := func(phase string, got []model.StreamingSource, enabled bool, state model.SourceStatus) {
			t.Helper()
			if len(got) != 1 || got[0].SourceID != "demo" || got[0].Enabled != enabled || got[0].State != state {
				t.Fatalf("%s: expected demo enabled=%v state=%s, got %+v", phase, enabled, state, got)
			}
		}
		toggle := func(enabled bool, optimistic, refreshed model.SourceStatus) {
			t.Helper()
			store.SetSourceEnabled("demo", enabled)
			// The host refresh may already be queued behind the optimistic update.
			if !poster.runNext() {
				t.Fatalf("no immediate UI update for enabled=%v", enabled)
			}
			check("optimistic UI", store.StreamingSources.Peek(), enabled, optimistic)
			if !enabled && store.StreamingSessions.Peek()["demo"].SignedIn {
				t.Fatal("expected session cleared immediately on disable")
			}

			synctest.Wait()
			poster.drain()
			sources, err := host.ListSources(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			check("host", sources, enabled, refreshed)
			check("refreshed UI", store.StreamingSources.Peek(), enabled, refreshed)
		}

		// The fixture lacks a compatible runtime and protocol.
		toggle(true, model.SourceReady, model.SourceUpdateRequired)
		store.StreamingSessions.Set(map[string]model.StreamingSession{
			"demo": {SourceID: "demo", SignedIn: true},
		})
		toggle(false, model.SourceDisabled, model.SourceDisabled)
	})
}

func TestTactileStyleInitializesFromConfig(t *testing.T) {
	defer uikit.Tactile.Set(false)
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tactile := config.UIStyleTactile
	if err := manager.Update(func(c *config.AppConfig) { c.UIStyle = &tactile }); err != nil {
		t.Fatal(err)
	}
	NewStore(&app.Services{Config: manager}, func(fn func()) { fn() })
	if !uikit.Tactile.Peek() {
		t.Fatal("tactile config should enable uikit.Tactile")
	}
	NewMirrorStore()
	if !uikit.Tactile.Peek() {
		t.Fatal("a mirror store must not reset the look")
	}
	defaults, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	NewStore(&app.Services{Config: defaults}, func(fn func()) { fn() })
	if uikit.Tactile.Peek() {
		t.Fatal("default config should be classic")
	}
}

func TestTactileIntroShowsOnceAndPersists(t *testing.T) {
	defer uikit.Tactile.Set(false)
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(&app.Services{Config: manager}, func(fn func()) { fn() })

	store.ShowTactileIntro()
	toasts := store.Toasts.Peek()
	if len(toasts) != 1 || !toasts[0].Sticky || toasts[0].Action == nil {
		t.Fatalf("intro toast = %+v", toasts)
	}
	toasts[0].Action()
	store.DismissToast(toasts[0].ID)
	cfg := manager.Config()
	if !uikit.Tactile.Peek() || cfg.EffectiveUIStyle() != config.UIStyleTactile || !cfg.EffectiveTactileIntroSeen() {
		t.Fatalf("action did not apply and persist: tactile=%v cfg=%+v", uikit.Tactile.Peek(), cfg)
	}
	store.ShowTactileIntro()
	if len(store.Toasts.Peek()) != 0 {
		t.Fatal("intro shown again in tactile style")
	}
}

func TestTactileIntroCloseMarksSeen(t *testing.T) {
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(&app.Services{Config: manager}, func(fn func()) { fn() })
	store.ShowTactileIntro()
	store.DismissToast(store.Toasts.Peek()[0].ID)
	if cfg := manager.Config(); !cfg.EffectiveTactileIntroSeen() || cfg.EffectiveUIStyle() != config.UIStyleClassic {
		t.Fatalf("close should only mark seen: %+v", cfg)
	}
	store.ShowTactileIntro()
	if len(store.Toasts.Peek()) != 0 {
		t.Fatal("intro came back after being closed")
	}
}
