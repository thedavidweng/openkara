package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func TestEscapeClosesTheQueueBeforeLeavingLyrics(t *testing.T) {
	store := testStore()
	store.StreamingSources.Set([]model.StreamingSource{{SourceID: "source-1", Name: "Source One", Enabled: true}})
	store.ActiveStreamingSourceID.Set("source-1")
	store.ActiveView.Set(appstate.ViewLibrary)
	store.QueueOpen.Set(true)
	escape := ui.KeyEvent{Key: ui.KeyEscape}
	if !HandleKeyEvent(store, escape) || store.QueueOpen.Peek() || store.ActiveView.Peek() != appstate.ViewLibrary {
		t.Fatal("the first Escape should only close the queue")
	}
	if !HandleKeyEvent(store, escape) || store.ActiveView.Peek() != appstate.ViewStreaming {
		t.Fatal("the second Escape should return to the source")
	}
}
