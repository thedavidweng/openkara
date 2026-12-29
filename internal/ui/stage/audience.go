package stage

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

const (
	// The audience stage is laid out for a screen of this size, the size AirPlay
	// draws, and drawn larger on a larger one: people read it from across a room.
	audienceDesignWidth  = 1280
	audienceDesignHeight = 720
	audienceFooterHeight = 64
	audienceFadeHeight   = 72
	audienceEdge         = 28
	// audienceEndSlackMS is how close to its end a stopped song counts as over.
	audienceEndSlackMS = 250
	// audienceIdleQueue is how many songs after the next one the idle stage lists.
	audienceIdleQueue = 3
)

func audienceScale(size ui.Size, smallest float32) float32 {
	return max(smallest, min(size.Width/audienceDesignWidth, size.Height/audienceDesignHeight))
}

// scaledForAudience builds content at the design size and draws it to fill its
// parent, no smaller than smallest times that size.
func scaledForAudience(smallest float32, content func()) {
	outer := fillViewport(ui.Box()).Style(style.Overflow(style.Clip))
	outer.Children(func() {
		ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Origin(0, 0), style.Dynamic(func() style.Attr {
			size := outer.Size().Get()
			scale := audienceScale(size, smallest)
			return style.Of(style.Width(size.Width/scale), style.Height(size.Height/scale), style.Scale(scale))
		})).Children(content)
	})
}

// audienceIdle reports whether no song is on: none was started, or the last one is over.
func audienceIdle(store *appstate.Store) bool {
	if store.ActiveYoutubeURL.Get() != "" {
		return false
	}
	playback := store.Playback.Get()
	if snapshotSongID(playback) == "" {
		return true
	}
	return !playback.IsPlaying && playback.DurationMS != nil && *playback.DurationMS > 0 &&
		store.PlaybackPositionMS.Get()+audienceEndSlackMS >= *playback.DurationMS
}

func queueSingerName(item model.QueueItem) string { return stringOr(item.Singer, "") }

// audienceNowTitle is the song on stage, for the line below the lyrics.
func audienceNowTitle(store *appstate.Store) (title, artist string) {
	playback := store.Playback.Get()
	title, artist = stringOr(playback.Title, ""), stringOr(playback.Artist, "")
	if song := store.CurrentSong.Get(); song != nil && song.Hash == snapshotSongID(playback) {
		title, artist = stringOr(song.Title, title), stringOr(song.Artist, artist)
	}
	return title, artist
}

type audienceFooterKey struct{ title, artist, next, singer string }

func audienceFooterOf(store *appstate.Store) audienceFooterKey {
	var key audienceFooterKey
	key.title, key.artist = audienceNowTitle(store)
	if queue := store.Queue.Get(); len(queue) > 0 {
		key.next, key.singer = stringOr(queue[0].Title, queue[0].SongID), queueSingerName(queue[0])
	}
	return key
}

// audienceFooter names the song being sung, and who gets ready to sing what next.
func audienceFooter(store *appstate.Store) {
	theme := audienceTheme
	line := func(size float32, color style.Color, text string) {
		ui.Text(text).Style(style.FontSize(size), style.FontWeight(style.Semibold), style.TextColor(color), style.MaxLines(1), style.MinWidth(0))
	}
	ui.DynamicOn(func() audienceFooterKey { return audienceFooterOf(store) }, func(key audienceFooterKey) {
		if key == (audienceFooterKey{}) {
			return
		}
		ui.Show(func() bool { return store.DisplayedLyricsStyle(true) == config.LyricsStyleScroll }, func() {
			// Lines scrolling behind the footer fade out instead of being cut.
			ui.Box().Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Bottom(audienceFooterHeight), style.Height(audienceFadeHeight), style.ZIndex(10)).IgnoreInput(true).Draw(func(p *ui.Painter, r ui.Rect) {
				p.FillGradient(r, ui.LinearGradient{From: style.RGBA(0, 0, 0, 0), To: style.Hex("#000000"), Angle: 180}, 0)
			})
		})
		ui.Row().Style(style.Position(style.Absolute), style.Left(0), style.Right(0), style.Bottom(0), style.Height(audienceFooterHeight), style.Padding(0, audienceEdge), style.Gap(48), style.Align(style.Center), style.Justify(style.SpaceBetween), style.ZIndex(10)).Children(func() {
			ui.Row().Style(style.Gap(12), style.Align(style.Center), style.MinWidth(0), style.Shrink(1)).Children(func() {
				line(20, theme.LyricsActive, key.title)
				if key.artist != "" {
					line(17, theme.TextDim, key.artist)
				}
			})
			if key.next == "" {
				return
			}
			ui.Row().Style(style.Gap(12), style.Align(style.Center), style.MinWidth(0), style.Shrink(1)).Children(func() {
				ui.Text(store.TD("queue.upNext")).Style(style.FontSize(17), style.FontWeight(style.Semibold), style.TextColor(theme.TextDim), style.NoShrink(true))
				line(20, theme.LyricsActive, key.next)
				if key.singer != "" {
					line(17, theme.TextDim, key.singer)
				}
			})
		})
	})
}

// audienceIdleStage fills the screen between songs: who sings next, and how to
// ask for a song. With an empty queue and no guest session it stays black.
func audienceIdleStage(store *appstate.Store) {
	theme := audienceTheme
	ui.Row().Label(tr(store, "a11y.audienceStage")).Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(64, 80), style.Gap(72), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		ui.DynamicOn(func() uint64 { return queueFingerprint(store.Queue.Get()) }, func(uint64) {
			queue := store.Queue.Peek()
			if len(queue) == 0 {
				return
			}
			ui.Column().Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Gap(40)).Children(func() {
				next, singer := queue[0], queueSingerName(queue[0])
				title, artist := stringOr(next.Title, next.SongID), stringOr(next.Artist, "")
				ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
					ui.Text(store.TD("queue.upNext")).Style(style.FontSize(28), style.FontWeight(style.Semibold), style.TextColor(theme.TextDim))
					big := title
					if singer != "" {
						big = singer
					}
					ui.Text(big).Role(ui.RoleHeading).Level(1).Style(style.FontSize(96), style.LineHeight(1.15), style.FontWeight(style.Bold), style.TextColor(theme.LyricsActive), style.Wrap(true), style.MaxLines(pick(singer != "", 1, 2)), style.Width(style.Fill))
					if singer != "" {
						ui.Text(title).Style(style.FontSize(44), style.LineHeight(1.2), style.FontWeight(style.Bold), style.TextColor(theme.LyricsActive), style.Wrap(true), style.MaxLines(2), style.Width(style.Fill))
					}
					if artist != "" {
						ui.Text(artist).Style(style.FontSize(24), style.TextColor(theme.TextDim), style.MaxLines(1), style.Width(style.Fill))
					}
				})
				if len(queue) == 1 {
					return
				}
				ui.Column().Role(ui.RoleList).Label(tr(store, "queue.title")).Style(style.Width(style.Fill), style.Gap(14)).Children(func() {
					for _, item := range queue[1:min(len(queue), 1+audienceIdleQueue)] {
						ui.Row().Role(ui.RoleListItem).Style(style.Width(style.Fill), style.Gap(24), style.Align(style.Center), style.Justify(style.SpaceBetween)).Children(func() {
							ui.Text(stringOr(item.Title, item.SongID)).Style(style.FontSize(26), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.MaxLines(1), style.MinWidth(0), style.Shrink(1))
							if name := queueSingerName(item); name != "" {
								ui.Text(name).Style(style.FontSize(22), style.TextColor(theme.TextDim), style.MaxLines(1), style.MinWidth(0), style.MaxWidth(style.Percent(40)), style.Shrink(1))
							}
						})
					}
				})
			})
		})
		ui.DynamicOn(func() string { return store.PhoneRemote.Get().GuestURL }, func(link string) {
			if link == "" {
				return
			}
			bitmap, err := uikit.QRBitmap(link)
			if err != nil {
				return
			}
			const side = 288
			panel := uikit.LightTheme() // The code needs a white panel in every theme.
			ui.Column().Style(style.Width(side+64), style.NoShrink(true), style.Padding(32), style.Gap(14), style.Align(style.Center), style.Radius(32), style.Background(panel.Surface)).Children(func() {
				ui.Text(store.TD("settings.phoneRemote.guestScan")).Style(style.FontSize(26), style.LineHeight(1.2), style.FontWeight(style.Bold), style.TextAlign(style.Center), style.TextColor(panel.Text), style.Wrap(true), style.Width(style.Fill))
				ui.Image(bitmap.Pixelated()).Fit(ui.Contain).Style(style.Width(side), style.Height(side), style.NoShrink(true)).Label(store.TD("settings.phoneRemote.guestScan"))
				ui.Show(func() bool { return store.PhoneRemote.Get().GuestCode != "" }, func() {
					ui.Text(store.TD("settings.phoneRemote.guestCode")).Style(style.FontSize(18), style.TextAlign(style.Center), style.TextColor(panel.TextDim), style.Wrap(true), style.Width(style.Fill))
					ui.Text(func() string { return store.PhoneRemote.Get().GuestCode }).Style(style.FontSize(72), style.LineHeight(1), style.FontWeight(style.Bold), style.FontFeatures("tnum"), style.LetterSpacing(5), style.TextAlign(style.Center), style.TextColor(panel.Text))
				})
			})
		})
	})
}

// queueFingerprint changes when what the idle stage shows of the queue does.
func queueFingerprint(queue []model.QueueItem) uint64 {
	h := uint64(14695981039346656037)
	add := func(s string) {
		for i := range len(s) {
			h = (h ^ uint64(s[i])) * 1099511628211
		}
		h = (h ^ 0xff) * 1099511628211
	}
	for _, item := range queue[:min(len(queue), 1+audienceIdleQueue)] {
		add(item.SongID)
		add(stringOr(item.Title, ""))
		add(stringOr(item.Artist, ""))
		add(queueSingerName(item))
	}
	return h
}
