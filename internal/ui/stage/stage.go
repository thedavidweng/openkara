package stage

import (
	"context"
	"fmt"
	"image"
	"math"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func themeFor(store *appstate.Store) uikit.Theme {
	if store == nil || store.DarkMode == nil {
		return uikit.DarkTheme()
	}
	return uikit.AdaptiveTheme()
}

func isYouTubeSongID(songID string) bool { return strings.HasPrefix(songID, "yt:") }

func valueOr[T any](v *T, fallback T) T {
	if v != nil {
		return *v
	}
	return fallback
}

func stringOr(v *string, fallback string) string {
	if v != nil && strings.TrimSpace(*v) != "" {
		return *v
	}
	return fallback
}

func formatMS(ms uint64) string {
	total := ms / 1000
	if hours := total / 3600; hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, (total%3600)/60, total%60)
	}
	return fmt.Sprintf("%d:%02d", (total%3600)/60, total%60)
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

func pick[T any](cond bool, yes, no T) T {
	if cond {
		return yes
	}
	return no
}

func stageIconButton[V ui.StringValue](label V, width, height, radius float32, attrs ...style.Attr) ui.Element {
	return ui.Button("").Label(label).Style(
		style.Width(width), style.Height(height), style.Padding(0), style.Justify(style.Center), style.Align(style.Center),
		style.Radius(radius), style.BorderWidth(0), style.Background(style.Transparent), uikit.Pressable,
	).Style(attrs...)
}

func applyPlaybackSnapshot(store *appstate.Store, snapshot model.PlaybackSnapshot) {
	store.Playback.Set(snapshot)
	store.StemLevels.Set(snapshot.StemVolumes)
	store.PitchSemitones.Set(snapshot.PitchSemitones)
	if snapshot.TempoRate > 0 {
		store.TempoRatio.Set(snapshot.TempoRate)
	}
}

func updatePlayback(store *appstate.Store, action string, fn func(context.Context) (model.PlaybackSnapshot, error)) {
	if store == nil || store.Services == nil || store.Services.Audio == nil || fn == nil {
		return
	}
	store.RunValue(action, func(ctx context.Context) (any, error) { return fn(ctx) }, func(value any) {
		if snapshot, ok := value.(model.PlaybackSnapshot); ok {
			applyPlaybackSnapshot(store, snapshot)
		}
	})
}

var (
	stageConfigSaveMu   sync.Mutex
	stageConfigSaveTail = func() chan struct{} {
		ch := make(chan struct{})
		close(ch)
		return ch
	}()
)

func saveConfig(store *appstate.Store, mutate func(*config.AppConfig)) {
	if store == nil || store.Services == nil || store.Services.Config == nil || mutate == nil {
		return
	}
	manager := store.Services.Config
	stageConfigSaveMu.Lock()
	previous := stageConfigSaveTail
	done := make(chan struct{})
	stageConfigSaveTail = done
	stageConfigSaveMu.Unlock()
	store.Run("Save settings", func(context.Context) error {
		<-previous
		defer close(done)
		return manager.Update(mutate)
	})
}

type stageMode int

const (
	stageLyrics stageMode = iota
	stageCDG
	stageYouTube
	stageIdle // Only on the audience stage.
)

// stageKey picks what the stage shows. Only a YouTube video starts the
// stage over with each song: the lyrics stage lives on across songs, so
// its backdrop and lyrics fade from one song to the next.
type stageKey struct {
	mode   stageMode
	songID string
}

func currentStageKey(store *appstate.Store) stageKey {
	key := stageKey{mode: stageLyrics}
	if store == nil {
		return key
	}
	songID := snapshotSongID(store.Playback.Get())
	// The YouTube view outlives its video: the song after it gets the lyrics stage.
	if isYouTubeSongID(songID) || store.ActiveYoutubeURL.Get() != "" || songID == "" && store.ActiveView.Get() == appstate.ViewYouTube {
		key.mode, key.songID = stageYouTube, songID
	} else if validCdgFrame(store.CdgFrame.Get()) {
		key.mode = stageCDG
	}
	return key
}

// ShowsVideo reports whether the stage shows a picture of its own, a YouTube
// video or CD+G graphics, which the lyrics controls do nothing to.
func ShowsVideo(store *appstate.Store) bool { return currentStageKey(store).mode != stageLyrics }

// PlaybackStage is the central performance surface. The YouTube slot is a
// factory so the host element is created inside the stage when that mode is active.
func PlaybackStage(store *appstate.Store, youtubeSlot func() ui.Element) ui.Element {
	return playbackStage(store, youtubeSlot, false, StageOptions{})
}

// StageOptions is what a screen of its own changes on the stage. The zero
// value is PlaybackStage as it is.
type StageOptions struct {
	Lyrics LyricsSizes
	// Transparent leaves out the background and the cover behind the lyrics,
	// so that what is behind the stage shows.
	Transparent bool
	// SideInset is the room at each side of the lyrics, 40 when zero.
	SideInset float32
	// NoToolbar leaves out the floating lyrics controls.
	NoToolbar bool
	// ReturnAfter is how long after the last scroll by hand the lyrics go
	// back to following the song, which selecting a line does at once. Zero
	// leaves that to the floating controls.
	ReturnAfter time.Duration
	// MobileText shows untimed lyrics, and the messages in place of lyrics,
	// as phones and tablets do.
	MobileText bool
}

func (o StageOptions) sideInset() float32 {
	if o.SideInset > 0 {
		return o.SideInset
	}
	return lyricsSideInset
}

// PlaybackStageWith is PlaybackStage with options.
func PlaybackStageWith(store *appstate.Store, youtubeSlot func() ui.Element, options StageOptions) ui.Element {
	return playbackStage(store, youtubeSlot, false, options)
}

// AudiencePlaybackStage is the projection form: no cover ambience and no main-window editing controls.
// Between songs it shows who sings next and how guests can request a song.
func AudiencePlaybackStage(store *appstate.Store, youtubeSlot func() ui.Element) ui.Element {
	return playbackStage(store, youtubeSlot, true, StageOptions{})
}

func playbackStage(store *appstate.Store, youtubeSlot func() ui.Element, audience bool, options StageOptions) ui.Element {
	theme := themeFor(store)
	background := theme.Surface
	if audience {
		background = style.Hex("#000000")
	} else if options.Transparent {
		background = style.Transparent
	}
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Background(background), style.Position(style.Relative)).Label(tr(store, "a11y.playbackStage"))
	root.Children(func() {
		LyricsDialogHost(store)
		ui.DynamicOn(func() stageKey {
			if audience && audienceIdle(store) {
				return stageKey{mode: stageIdle}
			}
			return currentStageKey(store)
		}, func(key stageKey) {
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
			case stageIdle:
				scaledForAudience(0.1, func() { audienceIdleStage(store) })
			default:
				if audience {
					// The lyrics wrap and shrink their badge in a small window instead.
					scaledForAudience(1, func() { lyricsStage(store, theme, true, options) })
				} else {
					lyricsStage(store, theme, false, options)
				}
			}
		})
		if !audience {
			backToSourceButton(store, theme)
		}
	})
	return root
}

type stageAmbienceKey struct {
	songID  string
	enabled bool
	cdg     bool
	playing bool
	cover   int
}

// ambienceFade crossfades the cover backdrop as songs change and playback
// starts or stops: slow enough to read as ambience, not as a cut.
var ambienceFade = &ui.Transition{Animation: ui.Animation{Duration: 600 * time.Millisecond, Ease: ui.EaseInOut}, Opacity: true}

func fillViewport(el ui.Element) ui.Element {
	return el.Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0), style.Width(style.Fill), style.Height(style.Fill))
}

func lyricsStage(store *appstate.Store, theme uikit.Theme, audience bool, options StageOptions) {
	background := theme.Surface
	if audience {
		background = style.Hex("#000000")
	} else if options.Transparent {
		background = style.Transparent
	}
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Position(style.Relative), style.Background(background), style.Overflow(style.Clip))
	root.Children(func() {
		ui.Show(!audience && !options.Transparent, func() {
			// The backdrop changes only when its picture does: covers loading
			// elsewhere in the library leave it alone, so it never fades to itself.
			shown := ui.NewSignal[*ui.Bitmap](nil)
			ui.Watch(func() stageAmbienceKey {
				song := store.CurrentSong.Get()
				key := stageAmbienceKey{enabled: store.CoverArtBackdrop.Get(), playing: store.Playback.Get().SongID != nil, cover: appstate.CoverArtVersion.Get()}
				if song != nil {
					key.songID, key.cdg = song.Hash, song.IsMediaG()
				}
				key.cdg = key.cdg || validCdgFrame(store.CdgFrame.Get())
				return key
			}, func(key stageAmbienceKey, _ stageAmbienceKey) {
				bitmap := ambientCoverBitmap(store, store.CurrentSong.Peek())
				if !key.enabled || !key.playing || key.cdg {
					bitmap = nil
				}
				if bitmap != shown.Peek() {
					shown.Set(bitmap)
				}
			})
			ui.DynamicOn(shown.Get, func(bitmap *ui.Bitmap) {
				if bitmap == nil {
					return
				}
				fillViewport(ui.Box()).Style(ui.Animate(ambienceFade), style.Enter(style.Opacity(0)), style.Exit(style.Opacity(0))).Children(func() {
					fillViewport(ui.Image(bitmap).Fit(ui.Cover).Element).Style(style.Scale(1.25), style.Origin(0.5, 0.5))
					scrim := style.LightDark(style.RGBA(248, 248, 250, 0.82), style.RGBA(12, 12, 14, 0.78))
					fillViewport(ui.Box()).Style(style.Background(scrim))
				})
			})
		})
		ui.Show(func() bool {
			return audience && store.DisplayedLyricsStyle(true) == config.LyricsStyleVideo && timedLyrics(store)
		}, func() { lyricVideoBackdrop(store) })
		guestLink := func() string {
			if runtime.GOOS == "js" {
				return ""
			}
			return store.PhoneRemote.Get().GuestURL
		}
		// Keep the scrolling panel and its draggable toolbar out of the badge.
		// Wide stages have room for equal margins around the centered lyrics.
		const edge, size, compactSize = 12, 135, 99
		compact := func() bool { return root.Size().Get().Width < 580 }
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Dynamic(func() style.Attr {
			bottom := float32(0)
			if audience && audienceFooterOf(store) != (audienceFooterKey{}) {
				bottom = audienceFooterHeight
			}
			if guestLink() == "" {
				return style.Padding(0, 0, bottom, 0)
			}
			if compact() {
				return style.Padding(compactSize+2*edge, 0, bottom, 0)
			}
			const space = size + 2*edge
			left := min(float32(space), max(0, root.Size().Get().Width-space-840))
			return style.Padding(0, space, bottom, left)
		})).Children(func() {
			lyricsPanelWith(store, audience, options).Style(style.Position(style.Relative), style.Width(style.Fill), style.Height(style.Fill), style.ZIndex(10))
		})
		if audience {
			audienceFooter(store)
		}
		ui.DynamicOn(guestLink, func(link string) {
			if link == "" {
				return
			}
			bitmap, err := uikit.QRBitmap(link)
			if err != nil {
				return
			}
			side := func() style.Length { return style.Px(pick(compact(), float32(compactSize), float32(size))) }
			ui.Column().Style(style.Position(style.Absolute), style.Right(edge), style.Top(edge), style.Width(side), style.Align(style.Center), style.Background(style.Hex("#ffffff")), style.ZIndex(10)).Children(func() {
				ui.Image(bitmap.Pixelated()).Fit(ui.Contain).Style(style.Width(side), style.Height(side), style.NoShrink(true)).Label(store.TD("settings.phoneRemote.guestScan"))
				ui.Show(func() bool { return !compact() }, func() {
					ui.Text(store.TD("settings.phoneRemote.guestRequests")).Style(style.FontSize(12), style.FontWeight(style.Semibold), style.TextAlign(style.Center), style.TextColor(style.Hex("#151515")), style.Padding(0, 6, 8, 6), style.Wrap(true))
				})
				ui.Show(func() bool { return !compact() && store.PhoneRemote.Get().GuestCode != "" }, func() {
					ui.Text(store.TD("settings.phoneRemote.guestCode")).Style(style.FontSize(11), style.TextAlign(style.Center), style.TextColor(style.Hex("#55555c")), style.Padding(0, 6, 0, 6), style.Wrap(true))
					ui.Text(func() string { return store.PhoneRemote.Get().GuestCode }).Style(style.FontSize(30), style.FontWeight(style.Bold), style.FontFeatures("tnum"), style.LetterSpacing(2), style.TextAlign(style.Center), style.TextColor(style.Hex("#151515")), style.Padding(0, 6, 8, 6))
				})
			})
		})
	})
}

func validCdgFrame(frame *model.CdgFrame) bool {
	return frame != nil && frame.Width > 0 && frame.Height > 0 && len(frame.RGBA) >= frame.Width*frame.Height*4
}

// CdgView renders the latest CD+G frame with aspect-ratio preservation. CD+G
// output is low-resolution pixel art, so the bitmap is intentionally pixelated.
func CdgView(store *appstate.Store) ui.Element {
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Grow(1), style.Background(style.Hex("#050505")), style.Justify(style.Center), style.Align(style.Center)).Label(tr(store, "a11y.cdgStage"))
	root.Children(func() {
		ui.DynamicOn(func() uint64 {
			if frame := store.CdgFrame.Get(); validCdgFrame(frame) {
				return frame.FrameVersion
			}
			return 0
		}, func(uint64) {
			frame := store.CdgFrame.Peek()
			if validCdgFrame(frame) {
				bitmap := ui.NewBitmap(&image.RGBA{Pix: frame.RGBA[:frame.Width*frame.Height*4], Stride: frame.Width * 4, Rect: image.Rect(0, 0, frame.Width, frame.Height)})
				ui.Image(bitmap.Pixelated()).Fit(ui.Contain).Style(style.Width(style.Fill), style.Height(style.Fill), style.MaxWidth(960), style.MaxHeight(720)).Label(tr(store, "a11y.cdgFrame"))
			}
		})
	})
	return root
}
