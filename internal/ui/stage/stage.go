package stage

import (
	"context"
	"fmt"
	"image"
	"math"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func themeFor(store *uistate.AppStore) uikit.Theme {
	if store == nil || store.DarkMode == nil {
		return uikit.DarkTheme()
	}
	return uikit.ThemeForMode(store.DarkMode.Peek())
}

func isYouTubeSongID(songID string) bool {
	return strings.HasPrefix(songID, "yt:")
}

func stringOr(v *string, fallback string) string {
	if v != nil && strings.TrimSpace(*v) != "" {
		return *v
	}
	return fallback
}

func formatMS(ms uint64) string {
	total := ms / 1000
	hours := total / 3600
	minutes := (total % 3600) / 60
	seconds := total % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, seconds)
	}
	return fmt.Sprintf("%d:%02d", minutes, seconds)
}

func clamp01(v float64) float64 {
	return math.Max(0, math.Min(1, v))
}

func mixColor(a, b style.Color, t float64) style.Color {
	t = clamp01(t)
	mix := func(x, y uint8) uint8 {
		return uint8(float64(x)*(1-t) + float64(y)*t + 0.5)
	}
	return style.RGBA(mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), float32(mix(a.A, b.A))/255)
}

func applyPlaybackSnapshot(store *uistate.AppStore, snapshot model.PlaybackSnapshot) {
	store.Playback.Set(snapshot)
	store.StemLevels.Set(snapshot.StemVolumes)
	store.PitchSemitones.Set(snapshot.PitchSemitones)
	if snapshot.TempoRate > 0 {
		store.TempoRatio.Set(snapshot.TempoRate)
	}
}

func updatePlayback(store *uistate.AppStore, action string, fn func(context.Context) (model.PlaybackSnapshot, error)) {
	if store == nil || store.Services == nil || store.Services.Audio == nil || fn == nil {
		return
	}
	store.RunValue(action, func(ctx context.Context) (any, error) {
		return fn(ctx)
	}, func(value any) {
		if snapshot, ok := value.(model.PlaybackSnapshot); ok {
			applyPlaybackSnapshot(store, snapshot)
		}
	})
}

func saveConfig(store *uistate.AppStore, mutate func(*config.AppConfig)) {
	if store == nil || store.Services == nil || store.Services.Config == nil || mutate == nil {
		return
	}
	manager := store.Services.Config
	store.Run("Save settings", func(context.Context) error {
		return manager.Update(mutate)
	})
}

func coverBitmap(song *model.Song) *ui.Bitmap {
	if song == nil || len(song.CoverArt) == 0 {
		return nil
	}
	bitmap, err := ui.DecodeBitmap(song.CoverArt)
	if err != nil {
		return nil
	}
	return bitmap
}

type stageMode int

const (
	stageLyrics stageMode = iota
	stageCDG
	stageYouTube
)

type stageKey struct {
	mode         stageMode
	songID       string
	frameVersion uint64
}

func currentStageKey(store *uistate.AppStore) stageKey {
	key := stageKey{mode: stageLyrics}
	if store == nil {
		return key
	}
	activeView := store.ActiveView.Get()
	snapshot := store.Playback.Get()
	songID := ""
	if snapshot.SongID != nil {
		songID = *snapshot.SongID
		key.songID = songID
	}
	if activeView == uistate.ViewYouTube || isYouTubeSongID(songID) {
		key.mode = stageYouTube
		return key
	}
	if frame := store.CdgFrame.Get(); validCdgFrame(frame) {
		key.mode = stageCDG
		key.frameVersion = frame.FrameVersion
	}
	return key
}

// PlaybackStage is the central performance surface. The YouTube slot is a
// factory so the host element is created inside the stage when that mode is
// active.
func PlaybackStage(store *uistate.AppStore, youtubeSlot func() ui.Element) ui.Element {
	theme := themeFor(store)
	root := ui.Box().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.Grow(1),
		style.Background(theme.Surface), style.Position(style.Relative),
	).Label("Playback stage")
	root.Children(func() {
		ui.DynamicOn(func() stageKey { return currentStageKey(store) }, func(key stageKey) {
			switch key.mode {
			case stageYouTube:
				container := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#000000")))
				container.Children(func() {
					if youtubeSlot != nil {
						youtubeSlot()
					} else {
						uikit.EmptyState(theme, uikit.IconYouTube, "YouTube playback", "The YouTube player surface is not attached.")
					}
				})
			case stageCDG:
				CdgView(store)
			default:
				lyricsStage(store, theme)
			}
		})
	})
	return root
}

type stageAmbienceKey struct {
	songID   string
	coverLen int
	enabled  bool
	cdg      bool
	playing  bool
}

func currentStageSongID(store *uistate.AppStore) string {
	if store == nil {
		return ""
	}
	if id := store.Playback.Peek().SongID; id != nil {
		return *id
	}
	if song := store.CurrentSong.Peek(); song != nil {
		return song.Hash
	}
	return ""
}

func lyricsStage(store *uistate.AppStore, theme uikit.Theme) {
	root := ui.Box().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.Position(style.Relative),
		style.Background(theme.Surface), style.Overflow(style.Clip),
	)
	root.Children(func() {
		ui.DynamicOn(func() stageAmbienceKey {
			song := store.CurrentSong.Get()
			key := stageAmbienceKey{enabled: store.CoverArtBackdrop.Get(), playing: store.Playback.Get().SongID != nil}
			if song != nil {
				key.songID = song.Hash
				key.coverLen = len(song.CoverArt)
				key.cdg = song.IsMediaG()
			}
			if validCdgFrame(store.CdgFrame.Get()) {
				key.cdg = true
			}
			return key
		}, func(key stageAmbienceKey) {
			song := store.CurrentSong.Peek()
			bitmap := coverBitmap(song)
			if !key.enabled || !key.playing || key.cdg || bitmap == nil {
				return
			}
			opacity := float32(0.55)
			scrim := style.RGBA(255, 255, 255, 0.5)
			if theme.Name == "openkara-dark" {
				opacity = 0.4
				scrim = style.RGBA(0, 0, 0, 0.5)
			}
			ui.Image(bitmap).Fit(ui.Cover).Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Width(style.Fill), style.Height(style.Fill), style.Scale(1.1872), style.Origin(0.5, 0.5),
				style.Blur(40), style.Opacity(opacity),
			)
			ui.Box().Style(
				style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
				style.Background(scrim),
			)
		})
		LyricsPanel(store).Style(style.Position(style.Relative), style.Width(style.Fill), style.Height(style.Fill), style.ZIndex(10))
	})
}

func validCdgFrame(frame *model.CdgFrame) bool {
	return frame != nil && frame.Width > 0 && frame.Height > 0 && len(frame.RGBA) >= frame.Width*frame.Height*4
}

func cdgBitmap(frame *model.CdgFrame) *ui.Bitmap {
	if !validCdgFrame(frame) {
		return nil
	}
	w, h := frame.Width, frame.Height
	img := &image.RGBA{Pix: frame.RGBA[:w*h*4], Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	return ui.NewBitmap(img)
}

// CdgView renders the latest CD+G frame with aspect-ratio preservation. CD+G
// output is low-resolution pixel art, so the bitmap is intentionally pixelated.
func CdgView(store *uistate.AppStore) ui.Element {
	theme := themeFor(store)
	root := ui.Box().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.Grow(1),
		style.Background(style.Hex("#050505")), style.Justify(style.Center), style.Align(style.Center),
	).Label("CD+G stage")
	root.Children(func() {
		ui.DynamicOn(func() uint64 {
			if frame := store.CdgFrame.Get(); validCdgFrame(frame) {
				return frame.FrameVersion
			}
			return 0
		}, func(version uint64) {
			frame := store.CdgFrame.Peek()
			bitmap := cdgBitmap(frame)
			if bitmap == nil {
				uikit.EmptyState(theme, uikit.IconMonitor, "Waiting for CD+G", "No decoded CD+G frame is available yet.")
				return
			}
			ui.Image(bitmap.Pixelated()).Fit(ui.Contain).Style(
				style.Width(style.Fill), style.Height(style.Fill), style.MaxWidth(960), style.MaxHeight(720),
			).Label("CD+G video frame")
		})
	})
	return root
}
