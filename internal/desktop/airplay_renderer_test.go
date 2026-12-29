package desktop

import (
	"context"
	"image"
	"testing"

	"github.com/egoist/mygo/plugins/render"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func TestAirPlaySceneSnapshotCopiesCDGFrame(t *testing.T) {
	store := appstate.NewMirrorStore()
	frame := &model.CdgFrame{Width: 1, Height: 1, FrameVersion: 2, RGBA: []byte{1, 2, 3, 4}}
	store.CdgFrame.Set(frame)
	snapshot := snapshotAirPlayScene(store)
	frame.RGBA[0] = 9
	if snapshot.CdgFrame == frame || snapshot.CdgFrame.RGBA[0] != 1 {
		t.Fatalf("snapshot did not copy CDG pixels: %+v", snapshot.CdgFrame)
	}
}

func TestApplyAirPlaySceneUsesPresentationValues(t *testing.T) {
	mirror := appstate.NewMirrorStore()
	songID := "song"
	doc := &model.LyricsDocument{SongID: songID, Lines: []model.LyricLine{{TimeMS: 0, Text: "line"}}}
	applyAirPlayScene(mirror, airplaySceneSnapshot{
		Playback:           model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true, TempoRate: 1},
		PlaybackPositionMS: 42,
		Lyrics:             doc,
		LyricsFontSize:     40,
		DarkMode:           true,
		Locale:             "en",
	})
	if mirror.Lyrics.Peek() != doc || mirror.PlaybackPositionMS.Peek() != 42 || mirror.LyricsFontSize.Peek() != 40 {
		t.Fatalf("mirror was not populated: lyrics=%v position=%d font=%v", mirror.Lyrics.Peek(), mirror.PlaybackPositionMS.Peek(), mirror.LyricsFontSize.Peek())
	}
}

func TestAirPlayOffscreenStageDrawsCenteredLyrics(t *testing.T) {
	mirror := appstate.NewMirrorStore()
	songID := "song"
	snapshot := airplaySceneSnapshot{
		Playback:           model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true, TempoRate: 1},
		PlaybackPositionMS: 500,
		Lyrics:             &model.LyricsDocument{SongID: songID, Lines: []model.LyricLine{{TimeMS: 0, Text: "hello", Words: []model.LyricWord{{TimeMS: 0, EndMS: 1000, Text: "hello"}}}}},
		LyricsFontSize:     40,
		DarkMode:           true,
		Locale:             "en",
	}
	composition := airPlayComposition(mirror, func() airplaySceneSnapshot { return snapshot })
	composition.Width, composition.Height, composition.Frames = 640, 360, 1
	var img *image.RGBA
	err := render.Frames(context.Background(), composition, render.Options{Workers: 1, Renderer: render.CPU}, func(_ int, frame *image.RGBA) error {
		img = frame
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if img == nil {
		t.Fatal("no frame rendered")
	}
	bright := 0
	for y := int(float64(img.Rect.Dy()) * 0.34); y < int(float64(img.Rect.Dy())*0.55); y++ {
		for x := img.Rect.Dx() / 5; x < img.Rect.Dx()*4/5; x++ {
			at := img.PixOffset(x, y)
			if img.Pix[at] > 40 || img.Pix[at+1] > 40 || img.Pix[at+2] > 40 {
				bright++
			}
		}
	}
	if bright == 0 {
		t.Fatal("no lyric pixels near the audience optical center")
	}
}

func TestAirPlayOffscreenStageHasNoReactiveInvariantWarnings(t *testing.T) {
	tester := ui.NewTester(func() {}, 100, 100)
	defer tester.Close()
	before := len(tester.Untracked())
	mirror := appstate.NewMirrorStore()
	composition := airPlayComposition(mirror, func() airplaySceneSnapshot {
		return airplaySceneSnapshot{DarkMode: true, Locale: "en"}
	})
	composition.Width, composition.Height, composition.Frames = 320, 180, 1
	err := render.Frames(context.Background(), composition, render.Options{Workers: 1, Renderer: render.CPU}, func(int, *image.RGBA) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := tester.Untracked()[before:]; len(got) != 0 {
		t.Fatalf("reactive invariant warnings: %v", got)
	}
}

func TestAirPlayMirrorsTheQueue(t *testing.T) {
	host, mirror := appstate.NewMirrorStore(), appstate.NewMirrorStore()
	host.Queue.Set([]model.QueueItem{{ID: "1", SongID: "next"}})
	applyAirPlayScene(mirror, snapshotAirPlayScene(host))
	if got := mirror.Queue.Peek(); len(got) != 1 || got[0].SongID != "next" {
		t.Fatalf("mirrored queue = %+v", got)
	}
}

func TestAirPlayMirrorsOnlyTheGuestBadge(t *testing.T) {
	host := appstate.NewMirrorStore()
	mirror := appstate.NewMirrorStore()
	songID := "song" // With no song on, the idle stage shows the code in another place.
	host.Playback.Set(model.PlaybackSnapshot{SongID: &songID, State: model.PlaybackPlaying, IsPlaying: true, TempoRate: 1})
	status := model.PhoneRemoteStatus{Enabled: true, URLs: []string{"https://192.0.2.10:38475/#trusted-test"}}
	renderFrame := func() *image.RGBA {
		host.PhoneRemote.Set(status)
		scene := snapshotAirPlayScene(host)
		composition := airPlayComposition(mirror, func() airplaySceneSnapshot { return scene })
		composition.Frames = 1
		var img *image.RGBA
		err := render.Frames(context.Background(), composition, render.Options{Workers: 1, Renderer: render.CPU}, func(_ int, frame *image.RGBA) error {
			img = frame
			return nil
		})
		if err != nil || img == nil {
			t.Fatal("audience frame unavailable")
		}
		return img
	}
	before := renderFrame()
	status.GuestURL = "https://192.0.2.10:38475/guest/#stage-test"
	status.GuestCode = "4821"
	after := renderFrame()
	if m := mirror.PhoneRemote.Peek(); m.GuestURL != status.GuestURL || m.GuestCode != status.GuestCode || len(m.URLs) != 0 || m.Enabled {
		t.Fatal("audience mirror received trusted phone pairing data")
	}
	// Find the white badge on the previously black corner of the audience
	// frame. Its quiet zone must be white and its interior black and white.
	white, black := 0, 0
	var badge image.Rectangle
	for y := 0; y < 150; y++ {
		for x := after.Bounds().Max.X - 150; x < after.Bounds().Max.X; x++ {
			if before.RGBAAt(x, y).R > 16 {
				t.Fatal("trusted pairing appeared on the audience stage")
			}
			switch after.RGBAAt(x, y).R {
			case 255:
				white++
				badge = badge.Union(image.Rect(x, y, x+1, y+1))
			case 0:
				black++
			}
		}
	}
	if white < 5000 || black < 3000 || badge.Dx() < 90 {
		t.Fatal("missing high-contrast guest QR on the audience frame")
	}
	darkModules := 0
	for y := range badge.Dx() {
		for x := range badge.Dx() {
			if after.RGBAAt(badge.Min.X+x, badge.Min.Y+y).R < 16 {
				if min(x, y, badge.Dx()-x-1, badge.Dx()-y-1) < 8 {
					t.Fatal("QR quiet zone was clipped")
				}
				darkModules++
			}
		}
	}
	if darkModules < 2000 {
		t.Fatal("missing high-contrast guest QR on the audience frame")
	}
}
