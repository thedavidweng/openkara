package stage

import (
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestLyricLinesAreOneTabStopTheArrowsMoveIn(t *testing.T) {
	store, tt, settle := timedLyricsStage(t, config.LyricsAlignmentCenter, numberedLyrics(40), 1000)
	defer tt.Close()
	tt.Key(0, ui.KeyTab)
	settle()
	focused := func() (name string) {
		for _, a := range tt.AccessAll() {
			if a.Focused {
				name = a.Name
			}
		}
		return name
	}
	first := focused()
	if a, _ := tt.AccessNamed(first); a.Current != ui.CurrentItem {
		t.Fatalf("Tab went to %q, not the line being sung", first)
	}
	tt.Key(0, ui.KeyDown)
	settle()
	second := focused()
	if first != "numbered lyric 01" || second != "numbered lyric 02" {
		t.Fatalf("focus went to %q, then %q", first, second)
	}
	// The next line being sung leaves the focused one in view.
	store.PlaybackPositionMS.Set(5000)
	settle()
	if a, _ := tt.AccessNamed(second); a.Bounds.H == 0 {
		t.Fatal("following playback scrolled the focused line away")
	}
	tt.Key(0, ui.KeyTab)
	settle()
	if name := focused(); name == "numbered lyric 03" {
		t.Fatal("Tab stops at every line")
	}
	// With the keyboard gone, the lyrics follow the song again.
	store.PlaybackPositionMS.Set(30_000)
	settle()
	if a, _ := tt.AccessNamed("numbered lyric 30"); a.Bounds.H == 0 {
		t.Fatal("the line being sung is out of view")
	}
}

func TestQueueReordersFromTheMenu(t *testing.T) {
	store, _ := newStageTestStore(nil)
	store.Queue.Set([]model.QueueItem{{ID: "1", SongID: "a", Title: ptrString("Alpha")}, {ID: "2", SongID: "b", Title: ptrString("Beta")}})
	store.QueueOpen.Set(true)
	tt := ui.NewTester(func() { QueuePanel(store) }, 320, 500)
	defer tt.Close()
	tt.Frame()
	if err := tt.RightClick("Queue item Beta"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	choose := tt.Click
	if runtime.GOOS != "darwin" {
		choose = func(item string) error { return tt.ChooseMenuItem(item) }
	}
	if err := choose("Move Up"); err != nil {
		t.Fatal(err)
	}
	if got := store.Queue.Peek()[0].ID; got != "2" {
		t.Fatalf("the first in the queue is %s", got)
	}
}
