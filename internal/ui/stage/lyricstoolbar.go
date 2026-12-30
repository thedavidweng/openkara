package stage

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// lyricsToolbarInset is the toolbar's distance from the stage's edges.
const lyricsToolbarInset = 12

var lucideGripVertical = lucideSVG(`<circle cx="9" cy="12" r="1"/><circle cx="9" cy="5" r="1"/><circle cx="9" cy="19" r="1"/><circle cx="15" cy="12" r="1"/><circle cx="15" cy="5" r="1"/><circle cx="15" cy="19" r="1"/>`)

// lyricsToolbar is the floating bar of lyrics controls, which the user
// drags by its grip or background anywhere within stage. It lays out at
// the top right corner and moves from there by offset, which outlives the
// bar as lyrics come and go, so a new song shows it where it was.
func lyricsToolbar(store *appstate.Store, theme uikit.Theme, follow lyricsFollowState, stage ui.Element) {
	offset := ui.NewSignal(ui.Point{})
	ui.Show(func() bool {
		key := currentLyricsKey(store)
		return key.songID != "" && !key.loading && key.doc != nil && len(key.doc.Lines) > 0
	}, func() {
		bounds, dragging := &ui.Rect{}, ui.NewSignal(false)
		// The menu and panel are layers outside the bar, so the pointer leaves
		// the bar to reach them.
		styleOpen, sourceOpen, adjustOpen := ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false)
		bar := ui.Row().Style(style.Position(style.Absolute), style.Right(lyricsToolbarInset), style.Top(lyricsToolbarInset), style.ZIndex(10), style.Align(style.Center), style.Gap(2), style.Padding(3), style.Radius(10), style.Background(theme.Surface.Alpha(0.88)), style.BorderWidth(1), style.BorderColor(theme.Border.Alpha(0.7)), style.Opacity(func() float32 {
			return pick[float32](styleOpen.Get() || sourceOpen.Get() || adjustOpen.Get(), 1, 0)
		}), style.GroupHover(style.Opacity(1)), style.GroupFocusWithin(style.Opacity(1))).Label(tr(store, "a11y.lyricsControls"))
		bar.Draggable(offset, ui.DraggableOptions{Bounds: bounds, Dragging: dragging, OnDragEnd: func(ui.Point) {
			setLyricsToolbarPosition(store, lyricsToolbarPositionAt(offset.Peek(), *bounds))
		}})
		bar.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Clicks == 2 {
				setLyricsToolbarPosition(store, config.LyricsToolbarPosition{})
				offset.Set(ui.Point{})
			}
		})
		// The room the stage leaves the bar, read again as either resizes,
		// keeps the bar at its place in it and within it.
		ui.Watch(func() [2]ui.Size { return [2]ui.Size{stage.Size().Get(), bar.Size().Get()} }, func(sizes, prev [2]ui.Size) {
			room, size := sizes[0], sizes[1]
			if size.Width == 0 {
				return
			}
			if prev[1].Width == 0 {
				// The bar's first place, known once it is laid out, is no move.
				ui.Current().DisableAnimations()
			}
			w, h := max(0, room.Width-size.Width-2*lyricsToolbarInset), max(0, room.Height-size.Height-2*lyricsToolbarInset)
			*bounds = ui.Rect{X: -w, W: w, H: h}
			offset.Set(lyricsToolbarOffset(store.LyricsToolbarPosition.Peek(), *bounds))
		})
		bar.Children(func() {
			grip := ui.Box().Style(style.Width(14), style.Height(28), style.Justify(style.Center), style.Align(style.Center), style.TextColor(theme.TextDimmer), style.Cursor(func() style.CursorShape {
				return pick(dragging.Get(), style.CursorGrabbing, style.CursorGrab)
			}))
			grip.Children(func() { uikit.SvgIcon(lucideGripVertical, 12) })
			ui.Show(func() bool { return timedLyrics(store) && store.LyricsStyle.Get() == config.LyricsStyleScroll }, func() {
				compactLyricsButton(theme, tr(store, "lyrics.followPlaying"), lucideLocateFixed, false, func() { follow.enabled.Set(true); follow.nonce.Set(follow.nonce.Peek() + 1) })
			})
			LyricsPanelToolbar(store, styleOpen, sourceOpen)
			lyricsAdjustButton(store, theme, adjustOpen, func() {
				at := nextLyricsToolbarCorner(lyricsToolbarPositionAt(offset.Peek(), *bounds))
				setLyricsToolbarPosition(store, at)
				offset.Set(lyricsToolbarOffset(at, *bounds))
			})
		})
	})
}

// nextLyricsToolbarCorner is the corner of the stage after the one nearest
// to at, clockwise.
func nextLyricsToolbarCorner(at config.LyricsToolbarPosition) config.LyricsToolbarPosition {
	left, bottom := at.FromRight >= 0.5, at.FromTop >= 0.5
	switch {
	case !left && !bottom:
		return config.LyricsToolbarPosition{FromTop: 1}
	case !left && bottom:
		return config.LyricsToolbarPosition{FromRight: 1, FromTop: 1}
	case left && bottom:
		return config.LyricsToolbarPosition{FromRight: 1}
	}
	return config.LyricsToolbarPosition{}
}

func lyricsToolbarOffset(at config.LyricsToolbarPosition, bounds ui.Rect) ui.Point {
	return ui.Point{X: -at.FromRight * bounds.W, Y: at.FromTop * bounds.H}
}

func lyricsToolbarPositionAt(offset ui.Point, bounds ui.Rect) config.LyricsToolbarPosition {
	var at config.LyricsToolbarPosition
	if bounds.W > 0 {
		at.FromRight = -offset.X / bounds.W
	}
	if bounds.H > 0 {
		at.FromTop = offset.Y / bounds.H
	}
	return at
}

func setLyricsToolbarPosition(store *appstate.Store, at config.LyricsToolbarPosition) {
	store.LyricsToolbarPosition.Set(at)
	saveConfig(store, func(cfg *config.AppConfig) { cfg.LyricsToolbarPosition = &at })
}
