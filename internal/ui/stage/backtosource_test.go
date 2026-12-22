package stage

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func TestStageReturnsToTheSourceItWasOpenedFrom(t *testing.T) {
	store, _ := newStageTestStore(nil)
	setPlaying(store, "song-1", 0, 10000)
	store.StreamingSources.Set([]model.StreamingSource{{SourceID: "source-1", Name: "Source One", Enabled: true}})
	store.ActiveView.Set(appstate.ViewLibrary)
	tt := ui.NewTester(func() { PlaybackStage(store, nil) }, 800, 600)
	defer tt.Close()
	if _, ok := tt.Find("Back to Source One"); ok {
		t.Fatal("a library song offers a way back to a source")
	}
	store.ActiveStreamingSourceID.Set("source-1")
	tt.Frame()
	if err := tt.Click("Back to Source One"); err != nil {
		t.Fatal(err)
	}
	if got := store.ActiveView.Peek(); got != appstate.ViewStreaming || store.ActiveStreamingSourceID.Peek() != "source-1" {
		t.Fatalf("view = %v, source = %q, want the source page", got, store.ActiveStreamingSourceID.Peek())
	}
	if store.Playback.Peek().SongID == nil {
		t.Fatal("going back stopped the song")
	}
}
