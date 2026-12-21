package stage

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestGuestQRHasItsOwnSpaceOnBothLyricsStages(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height float32
		audience      bool
	}{
		{"desktop", 800, 600, false},
		{"compact", 460, 560, false},
		{"audience", 1280, 720, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := newStageTestStore(nil)
			setPlaying(store, "song", 1000, 90000)
			store.Lyrics.Set(&model.LyricsDocument{SongID: "song", Timing: model.LyricsTimingLine, Lines: []model.LyricLine{
				{TimeMS: 0, Text: "A line of lyrics"},
				{TimeMS: 2000, Text: "The second line"},
			}})
			status := model.PhoneRemoteStatus{Enabled: true, URLs: []string{"https://192.0.2.10:38475/#trusted-test"}}
			store.PhoneRemote.Set(status)
			tt := ui.NewTester(func() {
				if tc.audience {
					AudiencePlaybackStage(store, nil)
				} else {
					PlaybackStage(store, nil)
				}
			}, tc.width, tc.height)
			defer tt.Close()
			tt.SetReduceMotion(true)
			tt.Advance(time.Second)
			const label = "Scan to request a song"
			if _, ok := tt.Find(label); ok {
				t.Fatal("trusted pairing alone put a code on stage")
			}
			status.GuestURL = "https://192.0.2.10:38475/guest/#stage-test"
			status.GuestCode = "4821"
			store.PhoneRemote.Set(status)
			for range 3 {
				tt.Frame()
			}
			// The compact badge has room for the QR only.
			if tt.HasExactText("4821") != (tc.name != "compact") {
				t.Error("pairing code shown on the wrong stage size")
			}
			badge, ok := tt.Find(label)
			if !ok || badge.W < 90 || badge.H != badge.W || badge.X < 0 || badge.Y < 0 ||
				badge.X+badge.W > tc.width || badge.Y+badge.H > tc.height {
				t.Fatalf("missing or clipped guest QR, bounds %+v", badge)
			}
			if _, ok := tt.AccessNamed(label); !ok {
				t.Error("stage QR has no accessible label")
			}
			panel, ok := tt.Find("Lyrics panel")
			if !ok || (panel.X+panel.W > badge.X && panel.Y < badge.Y+badge.H) || !tt.HasExactText("A line of lyrics") {
				t.Fatalf("guest QR overlaps the lyrics panel, panel %+v badge %+v", panel, badge)
			}
			if _, ok := tt.Find("Lyrics controls"); ok == tc.audience {
				t.Error("guest QR changed presenter control visibility")
			}
			store.PlaybackPositionMS.Set(2300)
			tt.Advance(time.Second)
			if moved, ok := tt.Find(label); !ok || moved != badge {
				t.Error("QR moved as the lyrics advanced")
			}
			status.GuestCode = "0937"
			store.PhoneRemote.Set(status)
			tt.Advance(time.Second)
			if tc.name != "compact" && (!tt.HasExactText("0937") || !tt.HasExactText("Or enter this code")) {
				t.Error("stage kept the old pairing code")
			}
			store.Services.I18n.SetLocale("zh-CN")
			store.Locale.Set("zh-CN")
			tt.Advance(time.Second)
			if _, ok := tt.AccessNamed("扫码点歌"); !ok {
				t.Error("guest QR accessible name did not follow the selected app language")
			}
			if tc.audience && !tt.HasExactText("来宾点歌") {
				t.Error("missing localized guest caption on the audience stage")
			}
		})
	}
}

func TestHiddenGuestSessionShowsNoStageQR(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height float32
		audience      bool
	}{
		{"playback", 800, 600, false},
		{"audience", 1280, 720, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := newStageTestStore(nil)
			setPlaying(store, "song", 1000, 90000)
			store.Lyrics.Set(&model.LyricsDocument{SongID: "song", Timing: model.LyricsTimingLine, Lines: []model.LyricLine{
				{TimeMS: 0, Text: "A line of lyrics"},
			}})
			store.PhoneRemote.Set(model.PhoneRemoteStatus{GuestActive: true, GuestVisible: false, GuestURL: ""})
			tt := ui.NewTester(func() {
				if tc.audience {
					AudiencePlaybackStage(store, nil)
				} else {
					PlaybackStage(store, nil)
				}
			}, tc.width, tc.height)
			defer tt.Close()
			tt.SetReduceMotion(true)
			tt.Advance(time.Second)
			const label = "Scan to request a song"
			if _, ok := tt.Find(label); ok {
				t.Fatal("hidden guest session put a code on stage")
			}
			panel, ok := tt.Find("Lyrics panel")
			if !ok || panel.X != 0 || panel.W != tc.width {
				t.Fatalf("hidden guest session reserved QR space, panel %+v width %v", panel, tc.width)
			}
			status := store.PhoneRemote.Peek()
			status.GuestVisible = true
			status.GuestURL = "https://192.0.2.10:38475/guest/#stage-test"
			store.PhoneRemote.Set(status)
			appeared := false
			for range 3 {
				tt.Frame()
				if _, ok := tt.Find(label); ok {
					appeared = true
					break
				}
			}
			if !appeared {
				t.Fatal("showing the guest session did not bring back the stage QR within three frames")
			}
		})
	}
}
