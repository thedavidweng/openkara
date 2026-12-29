package stage

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/accesstest"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func queued(id, title, singer string) model.QueueItem {
	item := model.QueueItem{ID: id, SongID: id, Title: &title}
	if singer != "" {
		item.Singer = &singer
	}
	return item
}

func setTimedLyrics(store *appstate.Store, lines int) {
	doc := &model.LyricsDocument{SongID: "song", Timing: model.LyricsTimingLine}
	for i := range lines {
		doc.Lines = append(doc.Lines, model.LyricLine{TimeMS: uint64(i * 2000), Text: fmt.Sprintf("Line number %d", i)})
	}
	store.Lyrics.Set(doc)
}

func audienceTester(t *testing.T, store *appstate.Store, width, height float32) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() { AudiencePlaybackStage(store, nil) }, width, height)
	t.Cleanup(tt.Close)
	tt.SetReduceMotion(true)
	tt.Advance(time.Second)
	return tt
}

func TestAudienceStageCentersTheSungLineOnEveryScreenSize(t *testing.T) {
	var share float32
	for _, size := range [][2]float32{{1280, 720}, {1920, 1080}, {3840, 2160}, {1920, 1200}} {
		store, _ := newStageTestStore(nil)
		setPlaying(store, "song", 0, 90000)
		setTimedLyrics(store, 20)
		store.Queue.Set([]model.QueueItem{queued("a", "Danny Boy", "Kai")})
		tt := audienceTester(t, store, size[0], size[1])
		store.PlaybackPositionMS.Set(16500)
		tt.Advance(2 * time.Second)
		line, ok := tt.Find("Line number 8")
		if !ok {
			t.Fatalf("%v: the sung line is not on stage", size)
		}
		center := (line.Y + line.H/2) / size[1]
		if center < 0.35 || center > 0.55 {
			t.Errorf("%v: the sung line sits at %.2f of the height", size, center)
		}
		if middle := (line.X + line.W/2) / size[0]; math.Abs(float64(middle-0.5)) > 0.01 {
			t.Errorf("%v: the sung line sits at %.2f of the width", size, middle)
		}
		if size[1]/size[0] != 0.5625 {
			continue // Lines keep their size by the narrower side.
		}
		if share == 0 {
			share = line.H / size[1]
		} else if math.Abs(float64(line.H/size[1]-share)) > 0.005 {
			t.Errorf("%v: the line takes %.3f of the height, %.3f at 720p", size, line.H/size[1], share)
		}
	}
}

func TestAudienceFooterNamesTheSongAndWhoIsNext(t *testing.T) {
	store, _ := newStageTestStore(nil)
	setPlaying(store, "song", 1000, 90000)
	store.CurrentSong.Set(testSong("song"))
	setTimedLyrics(store, 3)
	tt := audienceTester(t, store, 1280, 720)
	if !tt.HasExactText("Test Song") || !tt.HasExactText("Test Artist") || tt.HasExactText("Up Next") {
		t.Fatal("the footer does not name only the current song")
	}
	store.Queue.Set([]model.QueueItem{queued("a", "Danny Boy", "Kai"), queued("b", "Greensleeves", "")})
	tt.Advance(time.Second)
	if !tt.HasExactText("Up Next") || !tt.HasExactText("Danny Boy") || !tt.HasExactText("Kai") || tt.HasExactText("Greensleeves") {
		t.Fatal("the footer does not name the next song and its singer")
	}
	kai := "Kai"
	store.Queue.Set([]model.QueueItem{{ID: "c", SongID: "yt:untitled", Singer: &kai}})
	tt.Advance(time.Second)
	if !tt.HasExactText("Up Next") || !tt.HasExactText("yt:untitled") || !tt.HasExactText("Kai") {
		t.Error("the footer leaves out a next song without a title")
	}
}

func TestAudienceIdleStageFitsEveryScreen(t *testing.T) {
	long := "A Song Title That Is Long Enough To Need A Second Line On The Stage"
	for _, size := range [][2]float32{{640, 480}, {1024, 600}, {1280, 720}, {1920, 1080}} {
		store, _ := newStageTestStore(nil)
		store.PhoneRemote.Set(model.PhoneRemoteStatus{GuestURL: "https://192.0.2.10:38475/guest/#stage-test", GuestCode: "4821"})
		tt := audienceTester(t, store, size[0], size[1])
		inside := func(label string) ui.Rect {
			t.Helper()
			box, ok := tt.Find(label)
			if !ok || box.W <= 0 || box.X < 0 || box.Y < 0 || box.X+box.W > size[0] || box.Y+box.H > size[1] {
				t.Errorf("%v: %q is missing or clipped, bounds %+v", size, label, box)
			}
			return box
		}
		inside("4821") // Guests alone, with no queue.
		store.Queue.Set([]model.QueueItem{queued("a", long, "Kai"), queued("b", "Second", ""), queued("c", "Third", ""), queued("d", "Fourth", "")})
		tt.Advance(time.Second)
		for _, label := range []string{"Up Next", "Kai", long, "Fourth", "4821"} {
			inside(label)
		}
		store.Queue.Set([]model.QueueItem{queued("a", long, "Kai"), queued("b", "Second", strings.Repeat("Long name ", 6))})
		tt.Advance(time.Second)
		if second := inside("Second"); second.W < 20*min(size[0]/1280, size[1]/720) {
			t.Errorf("%v: a long singer name squeezed out the title, bounds %+v", size, second)
		}
		if title, code := inside(long), inside("4821"); title.X+title.W > code.X {
			t.Errorf("%v: the title runs into the guest code", size)
		}
		store.PhoneRemote.Set(model.PhoneRemoteStatus{})
		tt.Advance(time.Second)
		if tt.HasExactText("4821") {
			t.Errorf("%v: the code outlived the guest session", size)
		}
	}
}

func TestAudienceIdleStage(t *testing.T) {
	store, _ := newStageTestStore(nil)
	tt := audienceTester(t, store, 1920, 1080)
	if _, ok := tt.Find("Scan to request a song"); ok || tt.HasExactText("Up Next") {
		t.Fatal("the idle stage shows something without a queue or guests")
	}
	store.Queue.Set([]model.QueueItem{queued("a", "Danny Boy", "Kai"), queued("b", "Greensleeves", "")})
	store.PhoneRemote.Set(model.PhoneRemoteStatus{GuestURL: "https://192.0.2.10:38475/guest/#stage-test", GuestCode: "4821"})
	tt.Advance(time.Second)
	for _, text := range []string{"Up Next", "Kai", "Danny Boy", "Greensleeves", "4821"} {
		if !tt.HasExactText(text) {
			t.Errorf("the idle stage lacks %q", text)
		}
	}
	accesstest.Check(t, tt)

	setPlaying(store, "song", 1000, 90000)
	setTimedLyrics(store, 3)
	tt.Advance(time.Second)
	if !tt.HasExactText("Line number 0") || tt.HasExactText("Greensleeves") {
		t.Error("a song did not replace the idle stage")
	}
	paused := store.Playback.Peek()
	paused.IsPlaying = false
	store.Playback.Set(paused)
	tt.Advance(time.Second)
	if !tt.HasExactText("Line number 0") {
		t.Error("a pause sent the lyrics away")
	}
	store.PlaybackPositionMS.Set(90000)
	tt.Advance(time.Second)
	if !tt.HasExactText("Greensleeves") {
		t.Error("the idle stage did not come back after the last song")
	}
}
