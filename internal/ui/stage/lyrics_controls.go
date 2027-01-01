package stage

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func renderPlainLyricsLines(theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey) {
	fontSize := standardLyricsFontSize(key.fontStep) * 0.72
	romanSize := fontSize * 0.78
	if key.mobile {
		fontSize, romanSize = key.fontSize(false), mobileRomanSize
	}
	uikit.Col(14, func() {
		for i, line := range doc.Lines {
			var roman *string
			if key.roman {
				roman = effectiveRoman(line, i, key)
			}
			if roman == nil {
				ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.TextColor(theme.Text))
				continue
			}
			uikit.Col(2, func() {
				ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.TextColor(theme.Text))
				ui.Text(*roman).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(romanSize), style.FontWeight(style.Medium), style.TextColor(theme.TextDim))
			}).Style(style.Width(style.Fill))
		}
	}).Style(style.Width(style.Fill), style.Align(style.Center))
}

func renderPlainLyrics(store *appstate.Store, theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey, starts []int) {
	page := min(max(key.page, 0), len(starts)-1)
	fontSize := lyricFontSizeForStep(key.fontStep, true)
	uikit.Col(40, func() {
		for _, index := range plainPageIndices(len(doc.Lines), page, starts) {
			line := doc.Lines[index]
			var roman *string
			if key.roman {
				roman = effectiveRoman(line, index, key)
			}
			if roman == nil {
				ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.LineHeight(1.08), style.TextColor(style.Hex("#ffffff")))
				continue
			}
			uikit.Col(plainRomanGap, func() {
				ui.Text(line.Text).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize), style.FontWeight(style.Medium), style.LineHeight(1.08), style.TextColor(style.Hex("#ffffff")))
				ui.Text(*roman).Style(style.Width(style.Fill), style.TextAlign(style.Center), style.FontSize(fontSize*plainRomanScale), style.FontWeight(style.Medium), style.LineHeight(1.08), style.TextColor(style.Hex("#ffffff").Alpha(0.65)))
			}).Style(style.Width(style.Fill))
		}
	}).Style(style.Width(style.Fill), style.Align(style.Center))
}

func renderPlainLyricsPageControls(store *appstate.Store, theme uikit.Theme, doc *model.LyricsDocument, key lyricsViewKey, starts []int) {
	page := min(max(key.page, 0), len(starts)-1)
	pages := len(starts)
	// Keyboard paging reads the stored count, so keep it in step with the
	// partition, which pronunciation rows and the window size change.
	if state := store.PlainTextPage.Peek(); state.PageCount != pages {
		state.PageCount = pages
		store.PlainTextPage.Set(state)
	}
	overlay := ui.Box().Style(style.Position(style.Absolute), style.Right(16), style.Top(0), style.Width(48), style.Height(style.Fill), style.Justify(style.Center), style.ZIndex(10))
	overlay.Children(func() {
		uikit.Col(12, func() {
			uikit.Button(theme, "⌃", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Disabled: page <= 0, AriaLabel: tr(store, "lyrics.previousPage"), Tooltip: tr(store, "lyrics.previousPage"), OnClick: func() { setPlainTextPage(store, page-1, pages) }})
			uikit.Button(theme, "⌄", uikit.ButtonOptions{Variant: uikit.ButtonSecondary, Size: uikit.ButtonSmall, Disabled: page >= pages-1, AriaLabel: tr(store, "lyrics.nextPage"), Tooltip: tr(store, "lyrics.nextPage"), OnClick: func() { setPlainTextPage(store, page+1, pages) }})
		})
	})
}

// compactLyricsButton draws an SVG icon: text glyphs sit off the centre of
// their line box, which leaves them off the centre of the highlight.
func compactLyricsButton[V ui.BoolValue](theme uikit.Theme, label string, icon *ui.SVG, active V, onClick func()) ui.Element {
	button := uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, AriaLabel: label, Tooltip: label, OnClick: onClick}).Selected(active).Style(style.MinWidth(28), style.Width(28), style.Height(28), style.Padding(0), style.Radius(7))
	button.Children(func() { uikit.SvgIcon(icon, 14) })
	return button
}

// LyricsPanelToolbar exposes the floating lyrics presentation controls;
// styleOpen and sourceOpen are whether its popups show.
func LyricsPanelToolbar(store *appstate.Store, styleOpen, sourceOpen *ui.Signal[bool]) ui.Element {
	theme := themeFor(store)
	row := ui.Row().Style(style.Gap(2))
	row.Children(func() {
		compactLyricsButton(theme, tr(store, "lyrics.romanizeTooltip"), lucideLanguages, store.LyricsRomanization.Get, store.ToggleLyricsRomanization)
		compactLyricsButton(theme, tr(store, "lyrics.editTooltip"), lucidePencil, false, func() { openLyricsEditor(store) })
		lyricsSourceButton(store, theme, sourceOpen)
		ui.Show(func() bool { return timedLyrics(store) }, func() { lyricsStyleButton(store, theme, styleOpen) })
		// Switching alignment no longer rebuilds the lyrics, so this button follows it itself.
		ui.Dynamic(func() {
			if store.LyricsStyle.Get() != config.LyricsStyleScroll {
				return
			}
			left := store.LyricsAlign.Get() == config.LyricsAlignmentLeft
			compactLyricsButton(theme, pick(left, tr(store, "lyrics.switchToCentered"), tr(store, "lyrics.switchToLeftAligned")), lucideAlignLeft, left, store.ToggleLyricsAlignment)
		})
	})
	return row
}

func timedLyrics(store *appstate.Store) bool {
	doc := store.Lyrics.Get()
	return doc != nil && doc.Timing != model.LyricsTimingPlain
}

var lucideGalleryVertical = lucideSVG(`<path d="M3 2h18"/><rect width="18" height="12" x="3" y="6" rx="2"/><path d="M3 22h18"/>`)

func lyricsStyleButton(store *appstate.Store, theme uikit.Theme, open *ui.Signal[bool]) {
	button := compactLyricsButton(theme, tr(store, "lyrics.styleTooltip"), lucideGalleryVertical, false, nil)
	button.PopoverMenuButton(func(m *ui.Menu) {
		for _, id := range config.LyricsStyles {
			m.Item(tr(store, "lyrics.style_"+string(id))).Radio(store.LyricsStyle.Peek() == id).OnClick(func() { store.SetLyricsStyle(id) })
		}
		if runtime.GOOS != "js" {
			m.Separator()
			m.Submenu(tr(store, "lyrics.audienceStyle"), func(m *ui.Menu) { AudienceLyricsStyleMenu(store, m) })
		}
	}, ui.PopoverMenuButtonOptions{Open: open})
}

// AudienceLyricsStyleMenu fills m with the styles of the audience display.
func AudienceLyricsStyleMenu(store *appstate.Store, m *ui.Menu) {
	for _, id := range slices.Concat([]config.LyricsStyle{""}, config.LyricsStyles, []config.LyricsStyle{config.LyricsStyleVideo}) {
		label := "lyrics.style_" + string(id)
		if id == "" {
			label = "lyrics.styleSameAsMain"
		}
		m.Item(tr(store, label)).Radio(store.AudienceLyricsStyle.Peek() == id).OnClick(func() { store.SetAudienceLyricsStyle(id) })
		if id == "" {
			m.Separator()
		}
	}
}

func openLyricsEditor(store *appstate.Store) {
	songID, text := playbackSongID(store), ""
	if doc := store.Lyrics.Peek(); doc != nil {
		text = doc.RawLRC
		if songID == "" {
			songID = doc.SongID
		}
	}
	if songID != "" {
		lyricsEditDialog.Set(&lyricsEditRequest{songID: songID, text: text})
	}
}

var lucideALargeSmall = lucideSVG(`<path d="M21 14h-5"/><path d="M16 16v-3.5a2.5 2.5 0 0 1 5 0V16"/><path d="M4.5 13h6"/><path d="m3 16 4.5-9 4.5 9"/>`)

// lyricsAdjustButton opens the panel of lyrics timing and size, the
// steppers the toolbar keeps out of its row, with moveBar, the way to move
// the toolbar without dragging it (WCAG 2.5.7).
func lyricsAdjustButton(store *appstate.Store, theme uikit.Theme, open *ui.Signal[bool], moveBar func()) {
	button := compactLyricsButton(theme, tr(store, "lyrics.adjustTooltip"), lucideALargeSmall, false, func() { open.Set(!open.Peek()) })
	button.Style(style.Checked(style.Background(theme.SelectedBg), style.TextColor(theme.Text))).Checked(open.Get)
	ui.PopoverBase(button, open, func(panel ui.Element) {
		panel.Style(stepperPanel(theme)).Label(tr(store, "a11y.lyricsTimingSize"))
		stepperRow(theme, stepper{label: tr(store, "lyrics.offsetLabel"), decrease: tr(store, "lyrics.offsetDecrease"), increase: tr(store, "lyrics.offsetIncrease"), reset: tr(store, "lyrics.offsetReset"),
			value:   func() string { return fmt.Sprintf("%+.1fs", float64(store.LyricsOffsetMs.Get())/1000) },
			changed: func() bool { return store.LyricsOffsetMs.Get() != 0 },
			atMin:   func() bool { return false },
			atMax:   func() bool { return false },
			step:    func(d int) { adjustLyricsOffset(store, int64(d)*500) },
			restore: func() { setLyricsOffset(store, 0) }})
		step := func() int { _ = store.LyricsFontSize.Get(); return lyricsFontStep(store) }
		stepperRow(theme, stepper{label: tr(store, "lyrics.sizeLabel"), decrease: tr(store, "lyrics.fontSizeDecrease"), increase: tr(store, "lyrics.fontSizeIncrease"), reset: tr(store, "lyrics.fontSizeReset"),
			value:   func() string { return [5]string{"XS", "S", "M", "L", "XL"}[step()+2] },
			changed: func() bool { return step() != 0 },
			atMin:   func() bool { return step() <= -2 },
			atMax:   func() bool { return step() >= 2 },
			step:    func(d int) { AdjustLyricsFontStep(store, d) },
			restore: func() { SetLyricsFontStep(store, 0) },
			mods:    ui.Cmd, keys: [3]ui.Key{ui.KeyMinus, ui.KeyEqual, ui.Key0}})
		panelDivider(theme)
		uikit.Button(theme, tr(store, "lyrics.moveControls"), uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() {
			open.Set(false)
			moveBar()
		}})
	}, ui.Placement{Side: ui.SideBottom, Align: style.End, Offset: 6})
}

func AdjustLyricsFontStep(store *appstate.Store, delta int) {
	SetLyricsFontStep(store, lyricsFontStep(store)+delta)
}

func SetLyricsFontStep(store *appstate.Store, step int) {
	setLyricsFontSize(store, float32(32+4*max(-2, min(2, step))))
}

func setLyricsFontSize(store *appstate.Store, size float32) {
	size = float32(math.Round(math.Max(24, math.Min(40, float64(size)))/4) * 4)
	store.LyricsFontSize.Set(size)
	step := int8((size - 32) / 4)
	saveConfig(store, func(cfg *config.AppConfig) { cfg.LyricsFontStep = &step })
}

func adjustLyricsOffset(store *appstate.Store, delta int64) {
	setLyricsOffset(store, store.LyricsOffsetMs.Peek()+delta)
}

func setLyricsOffset(store *appstate.Store, offset int64) {
	store.LyricsOffsetMs.Set(offset)
	songID := playbackSongID(store)
	if songID == "" {
		if doc := store.Lyrics.Peek(); doc != nil {
			songID = doc.SongID
		}
	}
	if songID == "" || store.Services == nil || store.Services.Lyrics == nil {
		return
	}
	store.Run("Save lyrics timing", func(ctx context.Context) error { return store.Services.Lyrics.SetOffset(ctx, songID, offset) })
}
