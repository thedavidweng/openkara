package events

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

func waitFor(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for event")
}

func TestTypedPublishSubscribe(t *testing.T) {
	bus := NewBus()
	defer bus.Close()
	received := make(chan model.PlaybackEndedEvent, 1)
	unsub := Subscribe(bus, PlaybackEnded, func(event model.PlaybackEndedEvent) { received <- event })
	defer unsub()
	Publish(bus, PlaybackEnded, model.PlaybackEndedEvent{SongID: "song"})
	select {
	case event := <-received:
		if event.SongID != "song" {
			t.Fatal(event)
		}
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
}

func TestPublishDoesNotBlockOnSlowSubscriber(t *testing.T) {
	bus := NewBus()
	defer bus.Close()
	started := make(chan struct{})
	release := make(chan struct{})
	unsub := Subscribe(bus, PlaybackEnded, func(model.PlaybackEndedEvent) {
		close(started)
		<-release
	})
	defer unsub()
	Publish(bus, PlaybackEnded, model.PlaybackEndedEvent{SongID: "blocking"})
	<-started
	done := make(chan struct{})
	go func() {
		for i := 0; i < 500; i++ {
			Publish(bus, PlaybackEnded, model.PlaybackEndedEvent{SongID: fmt.Sprint(i)})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("publisher blocked behind subscriber")
	}
	close(release)
}

func TestConcurrentPublishSubscribeRaceFree(t *testing.T) {
	bus := NewBus()
	defer bus.Close()
	var count atomic.Int64
	unsub := Subscribe(bus, PlaybackEnded, func(model.PlaybackEndedEvent) { count.Add(1) })
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				Publish(bus, PlaybackEnded, model.PlaybackEndedEvent{SongID: fmt.Sprint(worker, i)})
			}
		}(worker)
	}
	wg.Wait()
	waitFor(t, func() bool { return count.Load() == 800 })
	unsub()
	Publish(bus, PlaybackEnded, model.PlaybackEndedEvent{SongID: "after"})
	before := count.Load()
	time.Sleep(20 * time.Millisecond)
	if count.Load() != before {
		t.Fatal("event delivered after unsubscribe")
	}
}

func TestAllRuntimeTopicsHaveStableNames(t *testing.T) {
	topics := map[string]string{
		PlaybackPosition.Name():         "playback-position",
		PlaybackEnded.Name():            "playback-ended",
		PlaybackError.Name():            "playback-error",
		SeparationProgress.Name():       "separation-progress",
		ModelBootstrapProgress.Name():   "model-bootstrap-progress",
		RuntimeBootstrapProgress.Name(): "runtime-bootstrap-progress",
		LibraryUpdated.Name():           "library-updated",
		QueueUpdated.Name():             "queue-updated",
		LyricsUpdated.Name():            "lyrics-updated",
		StreamingSignIn.Name():          "streaming-sign-in",
		StreamingImportProgress.Name():  "streaming-import-progress",
		RemoteUploadProgress.Name():     "remote-upload-progress",
		RemoteSyncStatusChanged.Name():  "remote-sync-status",
		RemoteConflict.Name():           "remote-conflict",
		SourceRegistryLink.Name():       "source-registry-link",
		UpdateAvailable.Name():          "update-available",
		AirPlayOutputState.Name():       "openkara://airplay-output-state",
		AudienceSync.Name():             "audience-sync",
	}
	for got, want := range topics {
		if got != want {
			t.Fatalf("topic: got %q want %q", got, want)
		}
	}
}
