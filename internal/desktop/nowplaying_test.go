package desktop

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

// transportPoster queues dispatched UI updates so tests drain them on the
// test goroutine: playback commands complete on background goroutines and a
// signal written there races the test's reads when the poster runs inline.
type transportPoster struct {
	mu    sync.Mutex
	queue []func()
}

func (p *transportPoster) post(fn func()) {
	p.mu.Lock()
	p.queue = append(p.queue, fn)
	p.mu.Unlock()
}

func (p *transportPoster) drain() {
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

func TestNowPlayingPublisherMetadataAndPlayback(t *testing.T) {
	defer mygo.NowPlaying.Clear()
	store := appstate.NewStore(nil, func(fn func()) { fn() })
	publisher := newNowPlayingPublisher(store)

	songID := "song-1"
	title, artist, album := "Spring", "Vivaldi", "The Four Seasons"
	duration := uint64(180_000)
	artwork := []byte("\x89PNG-test")
	artworkPath := filepath.Join(t.TempDir(), "preview.jpg")
	if err := os.WriteFile(artworkPath, artwork, 0o644); err != nil {
		t.Fatal(err)
	}
	song := &model.Song{Hash: songID, Title: &title, Artist: &artist, Album: &album, DurationMS: int64(duration), HasCoverArt: true, ArtworkPreviewPath: artworkPath}
	snapshot := model.PlaybackSnapshot{SongID: &songID, Title: &title, Artist: &artist, TransportGeneration: 7, State: model.PlaybackPlaying, IsPlaying: true, PositionMS: 42_000, DurationMS: &duration, TempoRate: 1.25}
	publisher.Publish(nowPlayingSource{snapshot: snapshot, song: song})

	info, ok := mygo.NowPlaying.Info()
	if !ok {
		t.Fatal("Now Playing shows nothing for a loaded song")
	}
	if info.Title != title || info.Artist != artist || info.Album != album {
		t.Errorf("metadata = %q / %q / %q", info.Title, info.Artist, info.Album)
	}
	if string(info.Artwork) != string(artwork) {
		t.Errorf("artwork bytes = %q", info.Artwork)
	}
	if info.Duration != 180*time.Second || info.Rate != 1.25 || info.State != mygo.PlaybackPlaying {
		t.Errorf("duration %v, rate %v, state %v", info.Duration, info.Rate, info.State)
	}
	if info.Position < 42*time.Second || info.Position > 43*time.Second {
		t.Errorf("position = %v, want about 42s", info.Position)
	}
	wantCommands := mygo.MediaPlay | mygo.MediaPause | mygo.MediaStop | mygo.MediaNext | mygo.MediaPrevious | mygo.MediaSeek
	if info.Commands != wantCommands {
		t.Errorf("commands = %b, want %b", info.Commands, wantCommands)
	}

	snapshot.IsPlaying = false
	snapshot.PositionMS = 50_000
	publisher.Publish(nowPlayingSource{snapshot: snapshot, song: song})
	info, _ = mygo.NowPlaying.Info()
	if info.State != mygo.PlaybackPaused || info.Position != 50*time.Second {
		t.Errorf("paused playback = state %v position %v", info.State, info.Position)
	}

	snapshot.PositionMS = 65_000
	publisher.Publish(nowPlayingSource{snapshot: snapshot, song: song})
	info, _ = mygo.NowPlaying.Info()
	if info.Position != 65*time.Second {
		t.Errorf("seek position = %v, want 65s", info.Position)
	}

	publisher.Publish(nowPlayingSource{snapshot: model.PlaybackSnapshot{State: model.PlaybackIdle}})
	if _, ok := mygo.NowPlaying.Info(); ok {
		t.Error("Now Playing still shows media after playback becomes idle")
	}
}

func TestWireNowPlayingFollowsPlaybackStore(t *testing.T) {
	defer mygo.NowPlaying.Clear()
	store := appstate.NewStore(nil, func(fn func()) { fn() })
	off := wireNowPlaying(store)
	defer off()

	songID := "wired-song"
	title, artist := "Wired", "Artist"
	duration := uint64(90_000)
	store.Songs.Set([]model.Song{{Hash: songID, Title: &title, Artist: &artist, DurationMS: int64(duration)}})
	store.SetCurrentSong(songID)
	store.ApplyPlaybackSnapshot(model.PlaybackSnapshot{SongID: &songID, Title: &title, Artist: &artist, TransportGeneration: 1, State: model.PlaybackPlaying, IsPlaying: true, PositionMS: 1000, DurationMS: &duration, TempoRate: 1})

	info, ok := mygo.NowPlaying.Info()
	if !ok || info.Title != title || info.Artist != artist || info.State != mygo.PlaybackPlaying {
		t.Fatalf("wired Now Playing = %+v, ok %v", info, ok)
	}

	store.ApplyPlaybackSnapshot(model.PlaybackSnapshot{State: model.PlaybackIdle})
	if _, ok := mygo.NowPlaying.Info(); ok {
		t.Fatal("wired Now Playing was not cleared at idle")
	}
}

func TestNowPlayingCommandsDriveTransport(t *testing.T) {
	mediaPath := t.TempDir() + "/song.wav"
	writeWAV(t, mediaPath)
	factory, _ := audio.NewHeadlessPlayerFactory()
	title := "Song"
	engine := audio.NewEngine(audio.MapSongResolver{
		"song": {Hash: "song", FilePath: &mediaPath, Title: &title, AudioSourceKind: model.AudioSourceOriginal},
	}, audio.WithPlayerFactory(factory))
	defer engine.Close()
	poster := &transportPoster{}
	store := appstate.NewStore(&app.Services{Audio: engine}, poster.post)
	snapshot, err := engine.Load(context.Background(), "song", 0, true)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	store.ApplyPlaybackSnapshot(snapshot)
	waitForTransport(t, store, poster, func(snapshot model.PlaybackSnapshot) bool { return snapshot.IsPlaying })

	handleNowPlayingCommand(store, mygo.MediaPause, 0)
	waitForTransport(t, store, poster, func(snapshot model.PlaybackSnapshot) bool { return !snapshot.IsPlaying })

	handleNowPlayingCommand(store, mygo.MediaSeek, 150*time.Millisecond)
	waitForTransport(t, store, poster, func(snapshot model.PlaybackSnapshot) bool {
		return snapshot.PositionMS >= 140 && snapshot.PositionMS <= 170
	})

	handleNowPlayingCommand(store, mygo.MediaPlay, 0)
	waitForTransport(t, store, poster, func(snapshot model.PlaybackSnapshot) bool { return snapshot.IsPlaying })

	handleNowPlayingCommand(store, mygo.MediaStop, 0)
	waitForTransport(t, store, poster, func(snapshot model.PlaybackSnapshot) bool { return !snapshot.IsPlaying && snapshot.PositionMS == 0 })
}

func TestNowPlayingCommandsChangeTracks(t *testing.T) {
	dir := t.TempDir()
	firstPath, secondPath := dir+"/first.wav", dir+"/second.wav"
	writeWAV(t, firstPath)
	writeWAV(t, secondPath)
	factory, _ := audio.NewHeadlessPlayerFactory()
	engine := audio.NewEngine(audio.MapSongResolver{
		"first":  {Hash: "first", FilePath: &firstPath, AudioSourceKind: model.AudioSourceOriginal},
		"second": {Hash: "second", FilePath: &secondPath, AudioSourceKind: model.AudioSourceOriginal},
	}, audio.WithPlayerFactory(factory))
	defer engine.Close()
	poster := &transportPoster{}
	store := appstate.NewStore(&app.Services{Audio: engine}, poster.post)
	snapshot, err := engine.Load(context.Background(), "first", 0, true)
	if err != nil {
		t.Fatalf("load first: %v", err)
	}
	store.ApplyPlaybackSnapshot(snapshot)
	if _, err := engine.Enqueue(context.Background(), []string{"second"}, ""); err != nil {
		t.Fatalf("enqueue second: %v", err)
	}

	handleNowPlayingCommand(store, mygo.MediaNext, 0)
	waitForTransport(t, store, poster, func(snapshot model.PlaybackSnapshot) bool {
		return snapshot.SongID != nil && *snapshot.SongID == "second"
	})

	handleNowPlayingCommand(store, mygo.MediaPrevious, 0)
	waitForTransport(t, store, poster, func(snapshot model.PlaybackSnapshot) bool {
		return snapshot.SongID != nil && *snapshot.SongID == "first"
	})
}

func waitForTransport(t *testing.T, store *appstate.Store, poster *transportPoster, condition func(model.PlaybackSnapshot) bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		poster.drain()
		if condition(store.Playback.Peek()) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for transport")
}
