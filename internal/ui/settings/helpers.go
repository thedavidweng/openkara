// Package settings implements the onboarding wizard, missing-library
// recovery flow, settings overlay, and dialog/banner hosts for the MyGo UI.
package settings

import (
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func themeOf(store *uistate.AppStore) uikit.Theme {
	theme := uikit.ThemeForMode(store.DarkMode.Peek())
	if store.DarkMode.Peek() {
		// The Tauri settings surface uses the neutral macOS dark tokens from
		// src/styles/globals.css. Keep the correction local because uikit is
		// shared by the stage/player packages.
		theme.Background = style.Hex("#1c1c1e")
		theme.Surface = style.Hex("#121212")
		theme.SurfaceMuted = style.Hex("#171719")
		theme.Sidebar = style.Hex("#1c1c1e")
		theme.Toolbar = style.Hex("#1c1c1e")
		theme.SurfaceRaised = theme.SurfaceMuted
		theme.SurfaceOverlay = theme.Sidebar
		theme.SurfaceSunken = theme.Surface
		theme.Border = style.Hex("#2c2c2e")
		theme.BorderLight = style.Hex("#38383a")
		theme.BorderStrong = theme.BorderLight
		theme.Hover = style.Hex("#2c2c2e")
		theme.Active = style.Hex("#3a3a3c")
		theme.Text = style.Hex("#d1d1d6")
		theme.TextDim = style.Hex("#8e8e93")
		theme.TextMuted = theme.TextDim
		theme.TextDimmer = style.Hex("#a1a9b3")
		theme.TextSubtle = theme.TextDimmer
		theme.ControlPrimary = style.Hex("#ebebf5")
		theme.ControlPrimaryFg = style.Hex("#121212")
		theme.Secondary = theme.Hover
		theme.SecondaryHover = theme.Active
		theme.SecondaryPressed = theme.Active
		theme.GhostHover = style.RGBA(255, 255, 255, 0.04)
		theme.SelectedBg = style.RGBA(255, 255, 255, 0.10)
		theme.SelectedBorder = style.RGBA(255, 255, 255, 0.16)
	}
	return theme
}

// tr translates key through the app translator, falling back to the key
// itself when no translator is wired (tests, nil services).
func tr(store *uistate.AppStore, key string, vars ...map[string]any) string {
	if store.Services != nil && store.Services.I18n != nil {
		if v := store.Services.I18n.T(key, vars...); v != key {
			return v
		}
	}
	return key
}

// trd is tr as a reactive string binding: it re-reads the locale signal so
// texts refresh when the language switches live.
func trd(store *uistate.AppStore, key string, vars ...map[string]any) func() string {
	return func() string {
		store.Locale.Get()
		return tr(store, key, vars...)
	}
}

func heading(theme uikit.Theme, store *uistate.AppStore, key string) ui.Element {
	return ui.Text(trd(store, key)).Style(
		style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
}

func bodyText[V ui.StringValue](theme uikit.Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text))
}

func mutedText[V ui.StringValue](theme uikit.Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim))
}

// kvRow renders one label/value line of a details section.
func kvRow[V ui.StringValue](theme uikit.Theme, label string, value V) ui.Element {
	row := ui.Row().Style(style.Gap(theme.Spacing.MD), style.Align(style.Start))
	row.Children(func() {
		ui.Text(label).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextSubtle), style.Width(170), style.NoShrink(true))
		ui.Text(value).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.Text), style.Grow(1))
	})
	return row
}

func fmtBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func fmtDurationMS(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	total := ms / 1000
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}

func strv(p *string, fallback string) string {
	if p == nil || *p == "" {
		return fallback
	}
	return *p
}

// cfgValue reads an effective config value, nil-safe, since the effective
// getters have pointer receivers and Config() returns a copy.
func cfgValue[T any](store *uistate.AppStore, read func(*config.AppConfig) T) (T, bool) {
	var zero T
	if store.Services == nil || store.Services.Config == nil {
		return zero, false
	}
	cfg := store.Services.Config.Config()
	return read(&cfg), true
}

// persistConfig mutates and saves the app config through the manager, nil-safe.
func persistConfig(store *uistate.AppStore, action string, fn func(c *config.AppConfig)) {
	if store.Services == nil || store.Services.Config == nil {
		return
	}
	if err := store.Services.Config.Update(fn); err != nil {
		store.ReportError(action, err)
	}
}

// pickFolder opens the native directory picker off the UI thread and invokes
// onPicked with the chosen path. Cancellation is silent.
func pickFolder(store *uistate.AppStore, title string, onPicked func(path string)) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:     title,
			Directory: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		onPicked(paths[0])
	}()
}

// confirm routes a destructive/confirming action through the shared dialog.
func confirm(store *uistate.AppStore, title, message, confirmLabel string, danger bool, onConfirm func()) {
	store.ShowDialog(uistate.ActiveDialogState{
		Kind: uistate.DialogConfirmation,
		Confirmation: &uistate.ConfirmationDialog{
			Title:        title,
			Message:      message,
			ConfirmLabel: confirmLabel,
			CancelLabel:  tr(store, "common.cancel"),
			Danger:       danger,
			OnConfirm:    onConfirm,
		},
	})
}

// The settings UI follows the web app's compact 13px-root scale. These
// constants deliberately sit between the coarse uikit spacing steps.
const (
	settingsPagePad    = float32(16.25)
	settingsPagePadXL  = float32(32.5)
	settingsPageGap    = float32(19.5)
	settingsCardPad    = float32(16.25)
	settingsCardGap    = float32(9.75)
	settingsControlGap = float32(6.5)
	settingsRadius     = float32(6.5)
	settingsControlRad = float32(6.5)
	settingsButtonRad  = float32(4.875)
	settingsNavWidth   = float32(143)
)

type settingsButtonVariant int

const (
	settingsButtonPrimary settingsButtonVariant = iota
	settingsButtonSecondary
	settingsButtonGhost
	settingsButtonDangerOutline
	settingsButtonDangerSolid
)

func settingsButtonColors(theme uikit.Theme, variant settingsButtonVariant) (bg, fg, border, hoverBG, hoverFG, hoverBorder style.Color) {
	switch variant {
	case settingsButtonPrimary:
		return theme.ControlPrimary, theme.ControlPrimaryFg, theme.ControlPrimary,
			theme.ControlPrimary.Mix(style.RGB(255, 255, 255), 0.12), theme.ControlPrimaryFg, theme.ControlPrimary
	case settingsButtonDangerOutline:
		return theme.Surface, theme.Danger, theme.Border,
			theme.Danger, theme.DestructiveFg, theme.Danger
	case settingsButtonDangerSolid:
		return theme.Danger, theme.DestructiveFg, theme.Danger,
			theme.Danger.Mix(style.RGB(0, 0, 0), 0.08), theme.DestructiveFg, theme.Danger
	case settingsButtonGhost:
		return style.RGBA(0, 0, 0, 0), theme.TextDim, style.RGBA(0, 0, 0, 0),
			theme.GhostHover, theme.Text, style.RGBA(0, 0, 0, 0)
	default:
		return theme.Surface, theme.Text, theme.BorderLight,
			theme.Hover, theme.Text, theme.BorderLight
	}
}

// settingsButton is the compact bordered/monochrome button used throughout
// the web settings surface. uikit.Button's larger desktop metrics do not
// match the 13px-root settings design.
func settingsButton[V ui.StringValue](theme uikit.Theme, label V, variant settingsButtonVariant, onClick func()) ui.Element {
	bg, fg, border, hoverBG, hoverFG, hoverBorder := settingsButtonColors(theme, variant)
	btn := ui.Button("").Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.Center),
		style.Gap(settingsControlGap),
		style.Padding(4.875, 9.75),
		style.MinHeight(24.25),
		style.FontSize(12),
		style.TextColor(fg),
		style.Background(bg),
		style.BorderWidth(1),
		style.BorderColor(border),
		style.Radius(settingsButtonRad),
		style.NoShrink(true),
		style.Hover(style.Background(hoverBG), style.TextColor(hoverFG), style.BorderColor(hoverBorder)),
	).Label(label)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() {
		if s, ok := any(label).(string); !ok || s != "" {
			ui.Text(label)
		}
	})
	return btn
}

// settingsWrappedButton keeps the existing uikit.ButtonOptions call sites
// while applying the smaller monochrome web-settings control metrics.
func settingsWrappedButton[V ui.StringValue](theme uikit.Theme, label V, options ...uikit.ButtonOptions) ui.Element {
	opt := uikit.ButtonOptions{Variant: uikit.ButtonPrimary, Size: uikit.ButtonMedium}
	if len(options) > 0 {
		opt = options[0]
		if opt.Variant == "" {
			opt.Variant = uikit.ButtonPrimary
		}
		if opt.Size == "" {
			opt.Size = uikit.ButtonMedium
		}
	}
	loading := boolReaderForSettings(opt.Loading)
	disabled := boolReaderForSettings(opt.Disabled)
	variant := settingsButtonPrimary
	switch opt.Variant {
	case uikit.ButtonSecondary:
		variant = settingsButtonSecondary
	case uikit.ButtonGhost:
		variant = settingsButtonGhost
	case uikit.ButtonDanger:
		variant = settingsButtonDangerOutline
	}
	bg, fg, border, hoverBG, hoverFG, hoverBorder := settingsButtonColors(theme, variant)
	padY, padX, minHeight, fontSize := float32(6.5), float32(13), float32(29.25), float32(13)
	if opt.Size == uikit.ButtonSmall {
		padY, padX, minHeight, fontSize = 4.875, 9.75, 24.25, 12
	}
	if opt.Variant == uikit.ButtonIcon {
		padY, padX, minHeight = 0, 0, 29
	}
	attrs := []style.Attr{
		style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.Center),
		style.Gap(settingsControlGap), style.Padding(padY, padX), style.MinHeight(minHeight),
		style.FontSize(fontSize), style.TextColor(fg), style.Background(bg), style.BorderWidth(1),
		style.BorderColor(border), style.Radius(settingsButtonRad), style.NoShrink(true),
		style.Hover(style.Background(hoverBG), style.TextColor(hoverFG), style.BorderColor(hoverBorder)),
	}
	if opt.Variant == uikit.ButtonIcon {
		attrs = append(attrs, style.Width(29), style.Padding(0), style.BorderWidth(0), style.Background(style.Transparent), style.TextColor(theme.TextDim),
			style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)))
	}
	el := ui.Button("").Style(attrs...).Label(label)
	if opt.Disabled != nil || opt.Loading != nil {
		el.Disabled(func() bool { return disabled() || loading() })
	}
	if opt.AriaLabel != "" {
		el.Label(opt.AriaLabel)
	}
	if opt.Tooltip != "" {
		el.Tooltip(opt.Tooltip)
	}
	if opt.OnClick != nil {
		el.OnClick(opt.OnClick)
	}
	el.Children(func() {
		iconSize := float32(16)
		if opt.Size == uikit.ButtonSmall {
			iconSize = 12
		}
		if opt.Size == uikit.ButtonLarge {
			iconSize = 20
		}
		if opt.Loading != nil {
			spinner := ui.Spinner().Style(style.Width(iconSize), style.Height(iconSize))
			spinner.Hidden(func() bool { return !loading() })
		}
		if opt.Icon != "" {
			uikit.Icon(opt.Icon, iconSize)
		}
		if text, ok := any(label).(string); !ok || text != "" {
			ui.Text(label)
		}
	})
	return el
}

func boolReaderForSettings(v any) func() bool {
	switch x := v.(type) {
	case nil:
		return func() bool { return false }
	case bool:
		return func() bool { return x }
	case func() bool:
		return x
	case *ui.Signal[bool]:
		return x.Get
	case *ui.Memo[bool]:
		return x.Get
	default:
		return func() bool { return false }
	}
}

func settingsIconButton(theme uikit.Theme, icon uikit.IconName, label string, onClick func()) ui.Element {
	btn := ui.Button("").Style(
		style.Width(29), style.Height(29),
		style.Align(style.Center), style.Justify(style.Center),
		style.Background(style.RGBA(0, 0, 0, 0)),
		style.BorderWidth(0),
		style.Radius(9.75),
		style.TextColor(theme.TextDim),
		style.NoShrink(true),
		style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
	).Label(label)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() { uikit.Icon(icon, 16) })
	return btn
}

func settingsPanel(theme uikit.Theme, radius float32) style.Attr {
	return style.Of(
		style.Background(theme.Surface),
		style.BorderWidth(1),
		style.BorderColor(theme.Border),
		style.Radius(radius),
	)
}

func settingsTextFieldStyle(theme uikit.Theme) style.Attr {
	return style.Of(
		style.FontSize(13),
		style.TextColor(theme.Text),
		style.Background(theme.Surface),
		style.BorderWidth(1),
		style.BorderColor(theme.BorderLight),
		style.Radius(settingsButtonRad),
		style.Padding(6.5, 9.75),
	)
}

func settingsSelectStyle(theme uikit.Theme) style.Attr {
	return style.Of(
		style.FontSize(13),
		style.TextColor(theme.Text),
		style.Background(theme.Surface),
		style.BorderWidth(1),
		style.BorderColor(theme.BorderLight),
		style.Radius(4.875),
		style.Padding(4.875, 6.5),
	)
}

// settingsSwitch matches the 32x18px pill switches in the web settings UI.
func settingsSwitch(on *ui.Signal[bool], label string, theme uikit.Theme) ui.Element {
	sw := ui.SwitchBase(on).Style(
		style.Width(32), style.Height(18), style.NoShrink(true),
		style.Background(style.RGBA(0, 0, 0, 0)),
	).Label(label)
	sw.Draw(func(p *ui.Painter, r ui.Rect) {
		enabled := on.Peek()
		track := theme.BorderLight.Alpha(0.8)
		border := style.RGBA(0, 0, 0, 0)
		if enabled {
			track = theme.ControlPrimary
		}
		p.Fill(r, track, r.H/2)
		p.Border(r, border, 1, r.H/2)
		inset := float32(1.9)
		d := r.H - 2*inset
		pos := float32(0)
		if enabled {
			pos = r.W - r.H
		}
		knob := ui.Rect{X: r.X + inset + pos, Y: r.Y + inset, W: d, H: d}
		p.Shadow(knob, d/2, 0, 0.5, 2, 0, style.RGBA(0, 0, 0, 0.22))
		knobColor := theme.Text
		if enabled {
			knobColor = theme.ControlPrimaryFg
		}
		p.Fill(knob, knobColor, d/2)
	})
	ui.Effect(func() {
		on.Get()
		sw.Repaint()
	})
	return sw
}

// settingsSliderFillRange returns the filled fraction interval of a
// settings slider. Bipolar ranges fill from their zero midpoint; other
// ranges fill from the minimum.
func settingsSliderFillRange(lo, hi, v float64) (float32, float32, bool) {
	if hi <= lo {
		return 0, 0, false
	}
	pos := float32((v - lo) / (hi - lo))
	if pos < 0 {
		pos = 0
	}
	if pos > 1 {
		pos = 1
	}
	if lo < 0 && hi > 0 {
		zero := float32(-lo / (hi - lo))
		if pos == zero {
			return 0, 0, false
		}
		if pos < zero {
			return pos, zero, true
		}
		return zero, pos, true
	}
	if pos == 0 {
		return 0, 0, false
	}
	return 0, pos, true
}

// settingsSlider draws the compact pill range control used by the web
// playback settings. SliderBase keeps press, drag, keyboard and assistive
// behavior; the horizontal padding makes the value endpoints land at the
// thumb centers.
func settingsSlider(value *ui.Signal[float64], lo, hi, step float64, theme uikit.Theme) ui.Element {
	const thumbD = float32(15)
	const trackH = float32(5.5)
	sl := ui.SliderBase(value, lo, hi, ui.SliderOptions{Step: step}).Style(
		style.Height(18), style.Grow(1), style.MinWidth(96), style.Padding(0, thumbD/2),
		style.Background(style.RGBA(0, 0, 0, 0)),
	)
	sl.Draw(func(p *ui.Painter, r ui.Rect) {
		v := value.Peek()
		t := float32(0)
		if hi > lo {
			t = float32((v - lo) / (hi - lo))
			if t < 0 {
				t = 0
			}
			if t > 1 {
				t = 1
			}
		}
		cy := r.Y + r.H/2
		trackW := r.W - thumbD
		if trackW <= 0 {
			return
		}
		track := ui.Rect{X: r.X + thumbD/2, Y: cy - trackH/2, W: trackW, H: trackH}
		p.Fill(track, theme.Active, trackH/2)
		if from, to, ok := settingsSliderFillRange(lo, hi, v); ok {
			fill := track
			fill.X += trackW * from
			fill.W = trackW * (to - from)
			p.Fill(fill, theme.Accent.Alpha(0.86), trackH/2)
		}
		x := track.X + trackW*t
		thumb := ui.Rect{X: x - thumbD/2, Y: cy - thumbD/2, W: thumbD, H: thumbD}
		p.Shadow(thumb, thumbD/2, 0, 0.75, 2.5, 0, style.RGBA(0, 0, 0, 0.24))
		p.Fill(thumb, style.RGB(255, 255, 255), thumbD/2)
	})
	ui.Effect(func() {
		value.Get()
		sl.Repaint()
	})
	return sl
}

func settingsDivider(theme uikit.Theme) ui.Element {
	return ui.Divider().Style(style.Background(theme.Border), style.Margin(2.5, 0))
}

func settingsFieldLabel[V ui.StringValue](theme uikit.Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.TextDim))
}

func settingsDescription[V ui.StringValue](theme uikit.Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.LineHeight(1.32))
}

// settingsCheckbox is the small accent checkbox used by the web settings
// sections (13px square at the 13px root font size).
func settingsCheckbox(on *ui.Signal[bool], label string, theme uikit.Theme) ui.Element {
	cb := ui.CheckboxBase(on).Style(
		style.Width(13), style.Height(13), style.NoShrink(true),
		style.Align(style.Center), style.Justify(style.Center),
		style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Radius(3.25),
	).Label(label)
	cb.Children(func() {
		uikit.Icon(uikit.IconCheck, 9).Style(style.TextColor(style.RGB(255, 255, 255))).Hidden(func() bool { return !on.Get() })
	})
	cb.Draw(func(p *ui.Painter, r ui.Rect) {
		if on.Peek() {
			p.Fill(r, theme.Accent, 3.25)
			p.Border(r, theme.Accent, 1, 3.25)
		}
	})
	ui.Effect(func() {
		on.Get()
		cb.Repaint()
	})
	return cb
}

func settingsCheckboxRow(store *uistate.AppStore, theme uikit.Theme, on *ui.Signal[bool], labelKey, descKey string) {
	ui.Column().Style(style.Gap(3.25)).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(9.75)).Children(func() {
			settingsCheckbox(on, tr(store, labelKey), theme)
			ui.Text(trd(store, labelKey)).Style(style.FontSize(13), style.TextColor(theme.Text))
		})
		if descKey != "" {
			settingsDescription(theme, trd(store, descKey))
		}
	})
}

// settingsRadio draws the small native-like radio circle used in the web UI.
func settingsRadio(theme uikit.Theme, label string, selected func() bool, onClick func()) ui.Element {
	radio := ui.Button("").Style(
		style.Width(13), style.Height(13), style.NoShrink(true), style.Padding(0), style.BorderWidth(0),
		style.Background(style.Transparent),
	).Label(label)
	radio.OnClick(onClick)
	radio.Draw(func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, theme.Surface, r.H/2)
		p.Border(r, theme.BorderLight, 1, r.H/2)
		if selected() {
			d := float32(5)
			dot := ui.Rect{X: r.X + (r.W-d)/2, Y: r.Y + (r.H-d)/2, W: d, H: d}
			p.Fill(dot, theme.Accent, d/2)
		}
	})
	ui.Effect(func() {
		selected()
		radio.Repaint()
	})
	return radio
}

func settingsRadioRow[V ui.StringValue](theme uikit.Theme, label V, a11y string, selected func() bool, onClick func()) {
	ui.Row().Style(style.Align(style.Center), style.Gap(6.5)).Children(func() {
		settingsRadio(theme, a11y, selected, onClick)
		ui.Text(label).Style(style.FontSize(13), style.TextColor(theme.Text))
	})
}

// settingsChoiceButton is the two/three-up bordered choice card shared by
// stem mode, model variant, and execution provider settings.
func settingsChoiceButton[V ui.StringValue](theme uikit.Theme, title V, description func() string, status func() string, selected func() bool, onClick func()) ui.Element {
	btn := ui.Button("").Style(
		style.Grow(1), style.MinWidth(0),
		style.Direction(style.Vertical), style.Align(style.Center), style.Justify(style.Center), style.Gap(2),
		style.Padding(6.5, 9.75), style.Radius(settingsButtonRad),
		style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.BorderLight),
		style.TextColor(theme.Text),
		style.Hover(style.Background(theme.Hover)),
		style.Checked(style.Background(theme.Accent.Alpha(0.15)), style.BorderColor(theme.Accent)),
	).Label(title).Selected(selected)
	btn.OnClick(onClick)
	btn.Children(func() {
		ui.Text(title).Style(style.FontSize(13), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.TextAlign(style.Center))
		if description != nil {
			ui.Text(description).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.TextAlign(style.Center), style.LineHeight(1.32))
		}
		if status != nil {
			ui.Text(status).Style(style.FontSize(10), style.TextColor(theme.TextDimmer), style.TextAlign(style.Center), style.LineHeight(1.3))
		}
	})
	return btn
}

func settingsPillButton[V ui.StringValue](theme uikit.Theme, label V, selected func() bool, onClick func()) ui.Element {
	btn := ui.Button("").Style(
		style.Padding(3.25, 8.125), style.Radius(999),
		style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.BorderLight),
		style.FontSize(11), style.TextColor(theme.TextDim),
		style.Hover(style.TextColor(theme.Text)),
		style.Checked(style.Background(theme.SelectedBg), style.BorderColor(theme.SelectedBorder), style.TextColor(theme.Text)),
	).Label(label).Selected(selected)
	btn.OnClick(onClick)
	btn.Children(func() { ui.Text(label) })
	return btn
}

func settingsSmallIconAction(theme uikit.Theme, icon uikit.IconName, label string, onClick func()) ui.Element {
	return settingsSmallIconActionContent(theme, label, onClick, func() { uikit.Icon(icon, 12) })
}

func settingsSmallSVGIconAction(theme uikit.Theme, icon *ui.SVG, label string, onClick func()) ui.Element {
	return settingsSmallIconActionContent(theme, label, onClick, func() { uikit.SvgIcon(icon, 12) })
}

func settingsSmallIconActionContent(theme uikit.Theme, label string, onClick func(), content func()) ui.Element {
	btn := ui.Button("").Style(
		style.Width(22), style.Height(22), style.Align(style.Center), style.Justify(style.Center),
		style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Radius(settingsButtonRad),
		style.TextColor(theme.TextDim), style.NoShrink(true),
		style.Hover(style.Background(theme.Hover), style.TextColor(theme.Text)),
	).Label(label)
	btn.OnClick(onClick)
	btn.Children(content)
	return btn
}

// settingsTextField applies the settings surface's compact bordered input
// metrics while retaining uikit.TextField's behavior.
func settingsTextField(theme uikit.Theme, value *ui.Signal[string], placeholder string) *ui.TextInputElement {
	field := uikit.TextField(theme, value, placeholder)
	field.Style(settingsTextFieldStyle(theme))
	return field
}

// settingsModalShell is the shared neutral dialog chrome from the Tauri UI:
// black 60% backdrop, sidebar-colored bordered panel, compact title and
// right-aligned monochrome footer buttons.
func settingsModalShell(theme uikit.Theme, open *ui.Signal[bool], title string, body func(ui.Element), footer func(ui.Element)) {
	settingsModalShellExact(theme, open, title, 312, settingsRadius, 0.6, 19.5, body, footer)
}

func settingsModalShellExact(theme uikit.Theme, open *ui.Signal[bool], title string, width, radius, backdropAlpha, padding float32, body func(ui.Element), footer func(ui.Element)) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(
			style.Justify(style.Center), style.Align(style.Center),
			style.Background(style.RGBA(0, 0, 0, backdropAlpha)), style.Padding(13),
		)
		panel.Style(
			style.Width(width), style.MaxHeight(680), style.Direction(style.Vertical),
			style.Background(theme.Sidebar), style.BorderWidth(1), style.BorderColor(theme.Border),
			style.Radius(radius), style.Padding(padding), style.Gap(9.75), style.Shadow(theme.Shadow),
		)
		panel.Children(func() {
			if title != "" {
				ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			}
			if body != nil {
				body(panel)
			}
			if footer != nil {
				row := ui.Row().Style(style.Justify(style.End), style.Gap(6.5), style.PaddingTop(9.75))
				row.Children(func() { footer(row) })
			}
		})
	})
}

func settingsBanner(theme uikit.Theme, opt uikit.BannerOptions) ui.Element {
	fg := theme.Text
	icon := uikit.IconInfo
	switch opt.Kind {
	case uikit.BannerError:
		fg, icon = theme.Danger, uikit.IconWarning
	case uikit.BannerWarning:
		fg, icon = theme.Warning, uikit.IconWarning
	case uikit.BannerSuccess:
		fg, icon = theme.Success, uikit.IconCheck
	case uikit.BannerProgress:
		icon = uikit.IconRefresh
	}
	el := ui.Row().Style(
		style.Width(style.Fill), style.Align(style.Center), style.Gap(9.75),
		style.Padding(9.75, 13), style.Background(theme.Sidebar),
		style.BorderWidth(0, 0, 1, 0), style.BorderColor(theme.Border),
	)
	el.Children(func() {
		if opt.Kind == uikit.BannerProgress {
			uikit.Spinner(theme).Style(style.Width(12), style.Height(12), style.TextColor(theme.Text))
		} else if opt.Kind == uikit.BannerError || opt.Kind == uikit.BannerWarning {
			uikit.Icon(icon, 13).Style(style.TextColor(fg))
		}
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1.5)).Children(func() {
			ui.Text(opt.Title).Style(style.FontSize(12), style.TextColor(fg), style.LineHeight(1.35))
			if opt.Message != "" {
				ui.Text(opt.Message).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.LineHeight(1.32))
			}
			if opt.Kind == uikit.BannerProgress {
				progress := uikit.ProgressBar(theme, -1.0).Style(style.Height(4), style.MarginTop(3.25), style.Width(220))
				switch v := opt.Progress.(type) {
				case float32:
					progress = uikit.ProgressBar(theme, v).Style(style.Height(4), style.MarginTop(3.25), style.Width(220))
				case float64:
					progress = uikit.ProgressBar(theme, v).Style(style.Height(4), style.MarginTop(3.25), style.Width(220))
				case func() float64:
					progress = uikit.ProgressBar(theme, v).Style(style.Height(4), style.MarginTop(3.25), style.Width(220))
				case *ui.Signal[float64]:
					progress = uikit.ProgressBar(theme, v).Style(style.Height(4), style.MarginTop(3.25), style.Width(220))
				}
				_ = progress
			}
		})
		if opt.ActionLabel != "" && opt.OnAction != nil {
			settingsButton(theme, opt.ActionLabel, settingsButtonPrimary, opt.OnAction).Style(style.FontSize(11), style.Padding(4.875, 9.75), style.MinHeight(24))
		}
	})
	return el
}
