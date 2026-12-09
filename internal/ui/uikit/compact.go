package uikit

// compact.go is the compact 13px-root-density widget set of the settings
// surface, shared by the settings pages, dialogs and onboarding. These
// widgets carry the smaller metrics of the web settings design; the
// desktop-sized variants live in components.go.

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	compactControlGap = float32(6.5)
	compactRadius     = float32(6.5)
	compactButtonRad  = float32(4.875)
)

type CompactButtonVariant int

const (
	CompactButtonPrimary CompactButtonVariant = iota
	CompactButtonSecondary
	CompactButtonGhost
	CompactButtonDangerOutline
	CompactButtonDangerSolid
)

func compactButtonColors(theme Theme, variant CompactButtonVariant) (bg, fg, border, hoverBG, hoverFG, hoverBorder style.Color) {
	switch variant {
	case CompactButtonPrimary:
		return theme.ControlPrimary, theme.ControlPrimaryFg, theme.ControlPrimary,
			theme.ControlPrimary.Mix(style.RGB(255, 255, 255), 0.12), theme.ControlPrimaryFg, theme.ControlPrimary
	case CompactButtonDangerOutline:
		return theme.Surface, theme.Danger, theme.Border, theme.Danger, theme.DestructiveFg, theme.Danger
	case CompactButtonDangerSolid:
		return theme.Danger, theme.DestructiveFg, theme.Danger, theme.Danger.Mix(style.RGB(0, 0, 0), 0.08), theme.DestructiveFg, theme.Danger
	case CompactButtonGhost:
		return style.RGBA(0, 0, 0, 0), theme.TextDim, style.RGBA(0, 0, 0, 0), theme.GhostHover, theme.Text, style.RGBA(0, 0, 0, 0)
	default:
		return theme.Surface, theme.Text, theme.BorderLight, theme.Hover, theme.Text, theme.BorderLight
	}
}

// compactButtonCore builds the compact bordered/monochrome button used
// throughout the web settings surface. Button's larger desktop metrics
// do not match the 13px-root settings design.

func compactButtonCore[V ui.StringValue](theme Theme, label V, variant CompactButtonVariant, opt ButtonOptions) ui.Element {
	bg, fg, border, hoverBG, hoverFG, hoverBorder := compactButtonColors(theme, variant)
	padY, padX, minHeight, fontSize := float32(6.5), float32(13), float32(29.25), float32(13)
	if opt.Size == ButtonSmall {
		padY, padX, minHeight, fontSize = 4.875, 9.75, 24.25, 12
	}
	loading := boolReader(opt.Loading)
	disabled := boolReader(opt.Disabled)
	attrs := []style.Attr{
		style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.Center),
		style.Gap(compactControlGap), style.Padding(padY, padX), style.MinHeight(minHeight),
		style.FontSize(fontSize), style.TextColor(fg), style.Background(bg), style.BorderWidth(1),
		style.BorderColor(border), style.Radius(compactButtonRad), style.NoShrink(true),
		style.Hover(style.Background(hoverBG), style.TextColor(hoverFG), style.BorderColor(hoverBorder))}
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
		if opt.Size == ButtonSmall {
			iconSize = 12
		}
		if opt.Loading != nil {
			spinner := ui.Spinner().Style(style.Width(iconSize), style.Height(iconSize))
			spinner.Hidden(func() bool { return !loading() })
		}
		if opt.Icon != "" {
			Icon(opt.Icon, iconSize)
		}
		if text, ok := any(label).(string); !ok || text != "" {
			ui.Text(label)
		}
	})
	return el
}

// CompactButton is the small settings-core button without icon or loading.

func CompactButton[V ui.StringValue](theme Theme, label V, variant CompactButtonVariant, onClick func()) ui.Element {
	return compactButtonCore(theme, label, variant, ButtonOptions{Size: ButtonSmall, OnClick: onClick})
}

// CompactButtonEx keeps the existing ButtonOptions call sites
// while applying the smaller monochrome web-settings control metrics.

func CompactButtonEx[V ui.StringValue](theme Theme, label V, options ...ButtonOptions) ui.Element {
	opt := ButtonOptions{Variant: ButtonPrimary, Size: ButtonMedium}
	if len(options) > 0 {
		opt = options[0]
		if opt.Variant == "" {
			opt.Variant = ButtonPrimary
		}
		if opt.Size == "" {
			opt.Size = ButtonMedium
		}
	}
	variant := CompactButtonPrimary
	switch opt.Variant {
	case ButtonSecondary:
		variant = CompactButtonSecondary
	case ButtonGhost:
		variant = CompactButtonGhost
	case ButtonDanger:
		variant = CompactButtonDangerOutline
	}
	return compactButtonCore(theme, label, variant, opt)
}

// sbtn is the small secondary settings button with an optional icon: the
// dominant action button of the settings pages.

func sbtn[V ui.StringValue](theme Theme, label V, icon IconName, onClick func()) ui.Element {
	return CompactButtonEx(theme, label, ButtonOptions{
		Variant: ButtonSecondary, Size: ButtonSmall, Icon: icon, OnClick: onClick})
}

// gsbtn is sbtn in the ghost variant.

func gsbtn[V ui.StringValue](theme Theme, label V, icon IconName, onClick func()) ui.Element {
	return CompactButtonEx(theme, label, ButtonOptions{
		Variant: ButtonGhost, Size: ButtonSmall, Icon: icon, OnClick: onClick})
}

// dlgCloseBtn is the secondary footer button that dismisses the dialog.

func CompactIconButton(theme Theme, icon IconName, label string, onClick func()) ui.Element {
	btn := ui.Button("").Style(style.Width(29), style.Height(29),
		style.Align(style.Center), style.Justify(style.Center), style.Background(style.RGBA(0, 0, 0, 0)),
		style.BorderWidth(0), style.Radius(9.75), style.TextColor(theme.TextDim), style.NoShrink(true),
		style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text))).Label(label)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Children(func() { Icon(icon, 16) })
	return btn
}

func CompactPanel(theme Theme, radius float32) style.Attr {
	return style.Of(style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border), style.Radius(radius))
}

func CompactSelectStyle(theme Theme) style.Attr {
	return style.Of(style.FontSize(13), style.TextColor(theme.Text), style.Background(theme.Surface),
		style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Radius(4.875), style.Padding(4.875, 6.5))
}

// CompactSwitch matches the 32x18px pill switches in the web settings UI.

func CompactSwitch(on *ui.Signal[bool], label string, theme Theme) ui.Element {
	sw := ui.SwitchBase(on).Style(style.Width(32), style.Height(18), style.NoShrink(true), style.Background(style.RGBA(0, 0, 0, 0))).Label(label)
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

// CompactSliderFillRange returns the filled fraction interval of a
// settings slider. Bipolar ranges fill from their zero midpoint; other
// ranges fill from the minimum.

func CompactSliderFillRange(lo, hi, v float64) (float32, float32, bool) {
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

// CompactSlider draws the compact pill range control used by the web
// playback settings. SliderBase keeps press, drag, keyboard and assistive
// behavior; the horizontal padding makes the value endpoints land at the
// thumb centers.

func CompactSlider(value *ui.Signal[float64], lo, hi, step float64, theme Theme) ui.Element {
	const thumbD = float32(15)
	const trackH = float32(5.5)
	sl := ui.SliderBase(value, lo, hi, ui.SliderOptions{Step: step}).Style(
		style.Height(18), style.Grow(1), style.MinWidth(96), style.Padding(0, thumbD/2), style.Background(style.RGBA(0, 0, 0, 0)))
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
		if from, to, ok := CompactSliderFillRange(lo, hi, v); ok {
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

func CompactFieldLabel[V ui.StringValue](theme Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(theme.TextDim))
}

func CompactDescription[V ui.StringValue](theme Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.LineHeight(1.32))
}

// CompactCheckbox is the small accent checkbox used by the web settings
// sections (13px square at the 13px root font size).

func CompactCheckbox(on *ui.Signal[bool], label string, theme Theme) ui.Element {
	cb := ui.CheckboxBase(on).Style(style.Width(13), style.Height(13), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center),
		style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Radius(3.25)).Label(label)
	cb.Children(func() {
		Icon(IconCheck, 9).Style(style.TextColor(style.RGB(255, 255, 255))).Hidden(func() bool { return !on.Get() })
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

// byteProgress turns an optional downloaded/total byte pair into the
// progress binding the banners expect, nil when indeterminate.

// CompactRadio draws the small native-like radio circle used in the web UI.

func CompactRadio(theme Theme, label string, selected func() bool, onClick func()) ui.Element {
	radio := ui.Button("").Style(style.Width(13), style.Height(13), style.NoShrink(true), style.Padding(0), style.BorderWidth(0),
		style.Background(style.Transparent)).Label(label)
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

func CompactRadioRow[V ui.StringValue](theme Theme, label V, a11y string, selected func() bool, onClick func()) {
	ui.Row().Style(style.Align(style.Center), style.Gap(6.5)).Children(func() {
		CompactRadio(theme, a11y, selected, onClick)
		ui.Text(label).Style(style.FontSize(13), style.TextColor(theme.Text))
	})
}

// CompactChoiceButton is the two/three-up bordered choice card shared by
// stem mode, model variant, and execution provider settings.

func CompactChoiceButton[V ui.StringValue](theme Theme, title V, description func() string, status func() string, selected func() bool, onClick func()) ui.Element {
	btn := ui.Button("").Style(style.Grow(1), style.MinWidth(0),
		style.Direction(style.Vertical), style.Align(style.Center), style.Justify(style.Center), style.Gap(2),
		style.Padding(6.5, 9.75), style.Radius(compactButtonRad),
		style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.BorderLight),
		style.TextColor(theme.Text), style.Hover(style.Background(theme.Hover)),
		style.Checked(style.Background(theme.Accent.Alpha(0.15)), style.BorderColor(theme.Accent))).Label(title).Selected(selected)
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

func CompactPillButton[V ui.StringValue](theme Theme, label V, selected func() bool, onClick func()) ui.Element {
	btn := ui.Button("").Style(style.Padding(3.25, 8.125), style.Radius(999),
		style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.BorderLight),
		style.FontSize(11), style.TextColor(theme.TextDim), style.Hover(style.TextColor(theme.Text)),
		style.Checked(style.Background(theme.SelectedBg), style.BorderColor(theme.SelectedBorder), style.TextColor(theme.Text)),
	).Label(label).Selected(selected)
	btn.OnClick(onClick)
	btn.Children(func() { ui.Text(label) })
	return btn
}

func CompactSmallIconAction(theme Theme, icon IconName, label string, onClick func()) ui.Element {
	return compactSmallIconActionContent(theme, label, onClick, func() { Icon(icon, 12) })
}

func CompactSmallSVGIconAction(theme Theme, icon *ui.SVG, label string, onClick func()) ui.Element {
	return compactSmallIconActionContent(theme, label, onClick, func() { SvgIcon(icon, 12) })
}

func compactSmallIconActionContent(theme Theme, label string, onClick func(), content func()) ui.Element {
	btn := ui.Button("").Style(style.Width(22), style.Height(22), style.Align(style.Center), style.Justify(style.Center),
		style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Radius(compactButtonRad),
		style.TextColor(theme.TextDim), style.NoShrink(true), style.Hover(style.Background(theme.Hover), style.TextColor(theme.Text))).Label(label)
	btn.OnClick(onClick)
	btn.Children(content)
	return btn
}

// CompactTextField applies the settings surface's compact bordered input
// metrics while retaining TextField's behavior.

func CompactTextField(theme Theme, value *ui.Signal[string], placeholder string) *ui.TextInputElement {
	field := TextField(theme, value, placeholder)
	field.Style(style.Of(style.FontSize(13), style.TextColor(theme.Text), style.Background(theme.Surface),
		style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Radius(compactButtonRad), style.Padding(6.5, 9.75)))
	return field
}

// CompactModalShell is the shared neutral dialog chrome from the Tauri UI:
// black 60% backdrop, sidebar-colored bordered panel, compact title and
// right-aligned monochrome footer buttons. Body and footer are emission
// closures run inside the panel and the right-aligned footer row.

func CompactModalShell(theme Theme, open *ui.Signal[bool], title string, body, footer func()) {
	CompactModalShellExact(theme, open, title, 312, compactRadius, 0.6, 19.5, body, footer)
}

func CompactModalShellExact(theme Theme, open *ui.Signal[bool], title string, width, radius, backdropAlpha, padding float32, body, footer func()) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Justify(style.Center), style.Align(style.Center), style.Background(style.RGBA(0, 0, 0, backdropAlpha)), style.Padding(13))
		panel.Style(style.Width(width), style.MaxHeight(680), style.Direction(style.Vertical),
			style.Background(theme.Sidebar), style.BorderWidth(1), style.BorderColor(theme.Border),
			style.Radius(radius), style.Padding(padding), style.Gap(9.75), style.Shadow(theme.Shadow))
		panel.Children(func() {
			if title != "" {
				ui.Text(title).Style(style.FontSize(15), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			}
			if body != nil {
				body()
			}
			if footer != nil {
				ui.Row().Style(style.Justify(style.End), style.Gap(6.5), style.PaddingTop(9.75)).Children(footer)
			}
		})
	})
}

// compactBannerProgress draws the banner's small progress bar for whichever
// progress binding type the caller supplied, indeterminate otherwise.

func compactBannerProgress(theme Theme, progress any) {
	styleIt := func(el ui.Element) ui.Element {
		return el.Style(style.Height(4), style.MarginTop(3.25), style.Width(220))
	}
	switch v := progress.(type) {
	case float32:
		styleIt(ProgressBar(theme, v))
	case float64:
		styleIt(ProgressBar(theme, v))
	case func() float64:
		styleIt(ProgressBar(theme, v))
	case *ui.Signal[float64]:
		styleIt(ProgressBar(theme, v))
	default:
		styleIt(ProgressBar(theme, -1.0))
	}
}

func CompactBanner(theme Theme, opt BannerOptions) ui.Element {
	fg := theme.Text
	icon := IconInfo
	switch opt.Kind {
	case BannerError:
		fg, icon = theme.Danger, IconWarning
	case BannerWarning:
		fg, icon = theme.Warning, IconWarning
	case BannerSuccess:
		fg, icon = theme.Success, IconCheck
	case BannerProgress:
		icon = IconRefresh
	}
	el := ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(9.75), style.Padding(9.75, 13), style.Background(theme.Sidebar),
		style.BorderWidth(0, 0, 1, 0), style.BorderColor(theme.Border))
	el.Children(func() {
		if opt.Kind == BannerProgress {
			Spinner(theme).Style(style.Width(12), style.Height(12), style.TextColor(theme.Text))
		} else if opt.Kind == BannerError || opt.Kind == BannerWarning {
			Icon(icon, 13).Style(style.TextColor(fg))
		}
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1.5)).Children(func() {
			ui.Text(opt.Title).Style(style.FontSize(12), style.TextColor(fg), style.LineHeight(1.35))
			if opt.Message != "" {
				ui.Text(opt.Message).Style(style.FontSize(11), style.TextColor(theme.TextDim), style.LineHeight(1.32))
			}
			if opt.Kind == BannerProgress {
				compactBannerProgress(theme, opt.Progress)
			}
		})
		if opt.ActionLabel != "" && opt.OnAction != nil {
			CompactButton(theme, opt.ActionLabel, CompactButtonPrimary, opt.OnAction).Style(style.FontSize(11), style.Padding(4.875, 9.75), style.MinHeight(24))
		}
	})
	return el
}
