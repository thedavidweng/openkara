package uikit

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type ButtonVariant string

const (
	ButtonPrimary   ButtonVariant = "primary"
	ButtonSecondary ButtonVariant = "secondary"
	ButtonGhost     ButtonVariant = "ghost"
	ButtonAccent    ButtonVariant = "accent"
	ButtonDanger    ButtonVariant = "danger"
	ButtonIcon      ButtonVariant = "icon"
)

type ButtonSize string

const (
	ButtonSmall  ButtonSize = "sm"
	ButtonMedium ButtonSize = "md"
	ButtonLarge  ButtonSize = "lg"
)

type ButtonOptions struct {
	Variant   ButtonVariant
	Size      ButtonSize
	Icon      IconName
	Disabled  any
	Loading   any
	Tooltip   string
	AriaLabel string
	OnClick   func()
}

func Button[V ui.StringValue](theme Theme, label V, options ...ButtonOptions) ui.Element {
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
	loading := boolReader(opt.Loading)
	disabled := boolReader(opt.Disabled)
	el := ui.Button("").Style(buttonStyle(theme, opt.Variant, opt.Size)).Label(label)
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
		if opt.Size == ButtonLarge {
			iconSize = 20
		}
		if opt.Loading != nil {
			spinner := ui.Spinner().Style(style.Width(iconSize), style.Height(iconSize), style.TextColor(buttonTextColor(theme, opt.Variant)))
			spinner.Hidden(func() bool { return !loading() })
		}
		if opt.Icon != "" {
			Icon(opt.Icon, iconSize).Style(style.TextColor(buttonTextColor(theme, opt.Variant)))
		}
		if text, ok := any(label).(string); !ok || text != "" {
			ui.Text(label).Style(style.TextColor(buttonTextColor(theme, opt.Variant)))
		}
	})
	return el
}

func buttonStyle(theme Theme, variant ButtonVariant, size ButtonSize) style.Attr {
	padY, padX, height, fontSize := theme.Spacing.XS, theme.Spacing.SM+1.625, float32(26), theme.Type.Small
	switch size {
	case ButtonSmall:
		padY, padX, height, fontSize = theme.Spacing.XS, theme.Spacing.SM, 24, theme.Type.Caption+1
	case ButtonLarge:
		padY, padX, height, fontSize = theme.Spacing.SM, theme.Spacing.LG, 36, theme.Type.Body
	}
	attrs := []style.Attr{
		style.MinHeight(height), style.Padding(padY, padX), style.Gap(theme.Spacing.SM), style.Radius(theme.Radius.SM),
		style.FontSize(fontSize), style.FontWeight(style.Medium), style.BorderWidth(1), style.BorderColor(style.Transparent),
	}
	switch variant {
	case ButtonPrimary:
		attrs = append(attrs,
			style.Background(theme.ControlPrimary), style.TextColor(theme.ControlPrimaryFg),
			style.Hover(style.Background(theme.ControlPrimary.Mix(style.Hex("#ffffff"), 0.12))),
			style.Pressed(style.Background(theme.ControlPrimary.Mix(style.Hex("#ffffff"), 0.20))),
		)
	case ButtonSecondary:
		attrs = append(attrs,
			style.Background(theme.Hover), style.TextColor(theme.ControlPrimary), style.BorderColor(theme.BorderLight),
			style.Hover(style.Background(theme.Active)), style.Pressed(style.Background(theme.Active)),
		)
	case ButtonGhost:
		attrs = append(attrs,
			style.Background(style.Transparent), style.TextColor(theme.TextDim),
			style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
			style.Pressed(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
		)
	case ButtonAccent:
		attrs = append(attrs,
			style.Background(theme.Accent), style.TextColor(theme.OnAccent),
			style.Hover(style.Background(theme.AccentHover)), style.Pressed(style.Background(theme.AccentHover)),
		)
	case ButtonDanger:
		attrs = append(attrs,
			style.Background(theme.Destructive), style.TextColor(theme.DestructiveFg),
			style.Hover(style.Background(theme.DangerHover)), style.Pressed(style.Background(theme.DangerPressed)),
		)
	case ButtonIcon:
		attrs = append(attrs,
			style.Width(height), style.Padding(0), style.Justify(style.Center),
			style.Background(style.Transparent), style.TextColor(theme.TextDim),
			style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
			style.Pressed(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
		)
	}
	return style.Of(attrs...)
}

func buttonTextColor(theme Theme, variant ButtonVariant) style.Color {
	switch variant {
	case ButtonPrimary:
		return theme.ControlPrimaryFg
	case ButtonAccent:
		return theme.OnAccent
	case ButtonDanger:
		return theme.DestructiveFg
	case ButtonGhost, ButtonIcon:
		return theme.TextDim
	case ButtonSecondary:
		return theme.ControlPrimary
	default:
		return theme.Text
	}
}

func boolReader(v any) func() bool {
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

type IconName string

const (
	IconPlay         IconName = "play"
	IconPause        IconName = "pause"
	IconNext         IconName = "next"
	IconPrevious     IconName = "previous"
	IconVolume       IconName = "volume"
	IconMute         IconName = "mute"
	IconLyrics       IconName = "lyrics"
	IconQueue        IconName = "queue"
	IconSettings     IconName = "settings"
	IconSearch       IconName = "search"
	IconPlus         IconName = "plus"
	IconFolder       IconName = "folder"
	IconMusic        IconName = "music"
	IconMic          IconName = "mic"
	IconSliders      IconName = "sliders"
	IconMonitor      IconName = "monitor"
	IconAirPlay      IconName = "airplay"
	IconCloud        IconName = "cloud"
	IconGlobe        IconName = "globe"
	IconYouTube      IconName = "youtube"
	IconSparkles     IconName = "sparkles"
	IconCheck        IconName = "check"
	IconClose        IconName = "close"
	IconChevron      IconName = "chevron"
	IconChevronDown  IconName = "chevron_down"
	IconChevronUp    IconName = "chevron_up"
	IconChevronLeft  IconName = "chevron_left"
	IconChevronRight IconName = "chevron_right"
	IconTrash        IconName = "trash"
	IconEdit         IconName = "edit"
	IconRefresh      IconName = "refresh"
	IconDownload     IconName = "download"
	IconWarning      IconName = "warning"
	IconInfo         IconName = "info"
)

func svg(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var iconSet = map[IconName]*ui.SVG{
	IconPlay:         svg(`<path d="M8 5v14l11-7z" fill="currentColor" stroke="none"/>`),
	IconPause:        svg(`<rect x="6" y="5" width="4" height="14" rx="1" fill="currentColor" stroke="none"/><rect x="14" y="5" width="4" height="14" rx="1" fill="currentColor" stroke="none"/>`),
	IconNext:         svg(`<path d="M5 5v14l9-7z" fill="currentColor" stroke="none"/><path d="M16 5v14"/>`),
	IconPrevious:     svg(`<path d="M19 5v14l-9-7z" fill="currentColor" stroke="none"/><path d="M8 5v14"/>`),
	IconVolume:       svg(`<path d="M11 5 6 9H3v6h3l5 4z"/><path d="M15.5 8.5a5 5 0 0 1 0 7"/><path d="M18.5 5.5a9 9 0 0 1 0 13"/>`),
	IconMute:         svg(`<path d="M11 5 6 9H3v6h3l5 4z"/><path d="m16 9 6 6"/><path d="m22 9-6 6"/>`),
	IconLyrics:       svg(`<path d="M4 6h16"/><path d="M4 12h10"/><path d="M4 18h13"/>`),
	IconQueue:        svg(`<path d="M4 6h16"/><path d="M4 11h16"/><path d="M4 16h9"/><path d="m17 15 4 3-4 3z" fill="currentColor" stroke="none"/>`),
	IconSettings:     svg(`<circle cx="12" cy="12" r="3"/><path d="M19 12a7 7 0 0 0-.1-1.2l2-1.5-2-3.4-2.3 1a7 7 0 0 0-2-1.2L14.2 3h-4l-.4 2.7a7 7 0 0 0-2 1.2l-2.3-1-2 3.4 2 1.5A7 7 0 0 0 5 12c0 .4 0 .8.1 1.2l-2 1.5 2 3.4 2.3-1a7 7 0 0 0 2 1.2l.4 2.7h4l.4-2.7a7 7 0 0 0 2-1.2l2.3 1 2-3.4-2-1.5c.1-.4.1-.8.1-1.2z"/>`),
	IconSearch:       svg(`<circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/>`),
	IconPlus:         svg(`<path d="M12 5v14"/><path d="M5 12h14"/>`),
	IconFolder:       svg(`<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>`),
	IconMusic:        svg(`<path d="M9 18V5l12-2v13"/><circle cx="6" cy="18" r="3"/><circle cx="18" cy="16" r="3"/>`),
	IconMic:          svg(`<rect x="9" y="2" width="6" height="12" rx="3"/><path d="M5 10a7 7 0 0 0 14 0"/><path d="M12 17v5"/>`),
	IconSliders:      svg(`<path d="M4 6h10"/><path d="M18 6h2"/><circle cx="16" cy="6" r="2"/><path d="M4 12h2"/><path d="M10 12h10"/><circle cx="8" cy="12" r="2"/><path d="M4 18h12"/><path d="M20 18h0"/><circle cx="18" cy="18" r="2"/>`),
	IconMonitor:      svg(`<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8"/><path d="M12 16v4"/>`),
	IconAirPlay:      svg(`<rect x="3" y="5" width="18" height="12" rx="2"/><path d="m8 20 4-4 4 4z" fill="currentColor" stroke="none"/>`),
	IconCloud:        svg(`<path d="M17.5 18a4.5 4.5 0 0 0 .4-9A6 6 0 0 0 6.2 10.5 4 4 0 0 0 7 18z"/>`),
	IconGlobe:        svg(`<circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a14 14 0 0 1 0 18"/><path d="M12 3a14 14 0 0 0 0 18"/>`),
	IconYouTube:      svg(`<rect x="2.5" y="6" width="19" height="12" rx="4"/><path d="m10 9.5 5 2.5-5 2.5z" fill="currentColor" stroke="none"/>`),
	IconSparkles:     svg(`<path d="M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8z"/><path d="M19 15l.9 2.1L22 18l-2.1.9L19 21l-.9-2.1L16 18l2.1-.9z"/>`),
	IconCheck:        svg(`<path d="m4 12.5 5 5L20 6.5"/>`),
	IconClose:        svg(`<path d="M6 6l12 12"/><path d="M18 6 6 18"/>`),
	IconChevron:      svg(`<path d="m6 9 6 6 6-6"/>`),
	IconChevronDown:  svg(`<path d="m6 9 6 6 6-6"/>`),
	IconChevronUp:    svg(`<path d="m6 15 6-6 6 6"/>`),
	IconChevronLeft:  svg(`<path d="m15 6-6 6 6 6"/>`),
	IconChevronRight: svg(`<path d="m9 6 6 6-6 6"/>`),
	IconTrash:        svg(`<path d="M4 7h16"/><path d="M9 7V4h6v3"/><path d="M6 7l1 14h10l1-14"/><path d="M10 11v6"/><path d="M14 11v6"/>`),
	IconEdit:         svg(`<path d="M4 20h4l11-11a2.8 2.8 0 0 0-4-4L4 16z"/><path d="m13.5 6.5 4 4"/>`),
	IconRefresh:      svg(`<path d="M20 12a8 8 0 1 1-2.3-5.7"/><path d="M20 4v5h-5"/>`),
	IconDownload:     svg(`<path d="M12 3v12"/><path d="m7 10 5 5 5-5"/><path d="M4 21h16"/>`),
	IconWarning:      svg(`<path d="M12 3 2 21h20z"/><path d="M12 9v5"/><path d="M12 17.5h.01"/>`),
	IconInfo:         svg(`<circle cx="12" cy="12" r="9"/><path d="M12 11v6"/><path d="M12 7h.01"/>`),
}

func Icon(name IconName, size float32) ui.Element {
	icon := iconSet[name]
	if icon == nil {
		icon = iconSet[IconClose]
	}
	return SvgIcon(icon, size)
}

func SvgIcon(icon *ui.SVG, size float32) ui.Element {
	return ui.Icon(icon).Style(style.Width(size), style.Height(size), style.NoShrink(true))
}

func Card(theme Theme) ui.Element {
	return ui.Column().Style(
		style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border),
		style.Radius(theme.Radius.LG), style.Padding(theme.Spacing.LG), style.Shadow(theme.ShadowSM),
	)
}

func SectionHeader[V ui.StringValue](theme Theme, title V) ui.Element {
	row := ui.Row().Style(style.Align(style.Center), style.Gap(theme.Spacing.MD), style.MinHeight(32))
	row.Children(func() {
		ui.Text(title).Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
		ui.Spacer()
	})
	return row
}

type BadgeVariant string

const (
	BadgeNeutral BadgeVariant = "neutral"
	BadgeAccent  BadgeVariant = "accent"
	BadgeSuccess BadgeVariant = "success"
	BadgeWarning BadgeVariant = "warning"
	BadgeDanger  BadgeVariant = "danger"
)

func Badge[V ui.StringValue](theme Theme, label V, variant BadgeVariant) ui.Element {
	fg, bg := theme.TextMuted, theme.Secondary
	switch variant {
	case BadgeAccent:
		fg, bg = theme.Accent, theme.AccentSoft
	case BadgeSuccess:
		fg, bg = theme.Success, theme.SuccessSoft
	case BadgeWarning:
		fg, bg = theme.Warning, theme.WarningSoft
	case BadgeDanger:
		fg, bg = theme.Danger, theme.DangerSoft
	}
	el := ui.Row().Style(style.Padding(2, 8), style.Radius(theme.Radius.Pill), style.Background(bg), style.Align(style.Center), style.NoShrink(true))
	el.Children(func() {
		ui.Text(label).Style(style.FontSize(theme.Type.Caption), style.FontWeight(style.Medium), style.TextColor(fg))
	})
	return el
}

func Divider(theme Theme) ui.Element {
	return ui.Divider().Style(style.Background(theme.Border))
}

func EmptyState(theme Theme, icon IconName, title, body string) ui.Element {
	el := ui.Column().Style(style.Align(style.Center), style.Justify(style.Center), style.Gap(theme.Spacing.MD), style.Padding(theme.Spacing.XXL), style.Grow(1))
	el.Children(func() {
		Icon(icon, 36).Style(style.TextColor(theme.TextSubtle))
		ui.Text(title).Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
		if body != "" {
			ui.Text(body).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextMuted), style.TextAlign(style.Center), style.MaxWidth(420))
		}
	})
	return el
}

func Spinner(theme Theme) ui.Element {
	return ui.Spinner().Style(style.TextColor(theme.Accent))
}

type SliderOptions struct {
	Orientation ui.Orientation
	Step        float64
	LargeStep   float64
	Accent      style.Color
	Label       string
	Width       float32
	Height      float32
}

func Slider(theme Theme, value *ui.Signal[float64], lo, hi float64, options ...SliderOptions) ui.Element {
	opt := SliderOptions{Orientation: ui.Horizontal, Width: 180, Height: 24}
	if len(options) > 0 {
		opt = options[0]
		if opt.Orientation == 0 {
			opt.Orientation = ui.Horizontal
		}
		if opt.Width == 0 {
			opt.Width = 180
		}
		if opt.Height == 0 {
			opt.Height = 24
		}
	}
	accent := opt.Accent
	if !accent.IsSet() {
		accent = theme.Accent
	}
	el := ui.SliderBase(value, lo, hi, ui.SliderOptions{Orientation: opt.Orientation, Step: opt.Step, LargeStep: opt.LargeStep}).Style(style.Width(opt.Width), style.Height(opt.Height), style.NoShrink(true))
	if opt.Label != "" {
		el.Label(opt.Label)
	}
	vertical := opt.Orientation == ui.Vertical
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		fraction := float32(0)
		if hi > lo {
			fraction = float32((value.Peek() - lo) / (hi - lo))
		}
		if fraction < 0 {
			fraction = 0
		}
		if fraction > 1 {
			fraction = 1
		}
		const knob = float32(14)
		const inset = knob / 2
		if vertical {
			trackW := float32(6)
			x := r.X + r.W/2 - trackW/2
			y := r.Y + inset
			h := r.H - 2*inset
			track := ui.Rect{X: x, Y: y, W: trackW, H: h}
			centerY := y + (1-fraction)*h
			fill := ui.Rect{X: x, Y: centerY, W: trackW, H: y + h - centerY}
			knobRect := ui.Rect{X: r.X + r.W/2 - knob/2, Y: centerY - knob/2, W: knob, H: knob}
			p.Fill(track, theme.Border, trackW/2)
			p.Fill(fill, accent, trackW/2)
			p.Fill(knobRect, theme.SurfaceRaised, knob/2)
			p.Border(knobRect, accent, 1.5, knob/2)
			return
		}
		trackH := float32(6)
		x := r.X + inset
		y := r.Y + r.H/2 - trackH/2
		w := r.W - 2*inset
		track := ui.Rect{X: x, Y: y, W: w, H: trackH}
		centerX := x + fraction*w
		fill := ui.Rect{X: x, Y: y, W: centerX - x, H: trackH}
		knobRect := ui.Rect{X: centerX - knob/2, Y: r.Y + r.H/2 - knob/2, W: knob, H: knob}
		p.Fill(track, theme.Border, trackH/2)
		p.Fill(fill, accent, trackH/2)
		p.Fill(knobRect, theme.SurfaceRaised, knob/2)
		p.Border(knobRect, accent, 1.5, knob/2)
	})
	ui.Effect(func() {
		value.Get()
		el.Repaint()
	})
	return el
}

func Toggle(theme Theme, value *ui.Signal[bool], label string) ui.Element {
	return Switch(theme, value, label)
}

func Switch(theme Theme, value *ui.Signal[bool], label string) ui.Element {
	return ui.Switch(value, label).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body))
}

func Select[V ui.ListValue[string]](theme Theme, selected *ui.Signal[string], options V) ui.Element {
	return ui.Select(selected, options).Style(
		style.Background(theme.SurfaceRaised), style.TextColor(theme.Text), style.BorderColor(theme.Border),
		style.Radius(theme.Radius.MD), style.FontSize(theme.Type.Body),
	)
}

func Dropdown[V ui.ListValue[string]](theme Theme, selected *ui.Signal[string], options V) ui.Element {
	return Select(theme, selected, options)
}

func TextField(theme Theme, value *ui.Signal[string], placeholder string) *ui.TextInputElement {
	field := ui.TextInput(value).Placeholder(placeholder)
	field.Style(
		style.Background(theme.SurfaceRaised), style.TextColor(theme.Text), style.BorderColor(theme.Border),
		style.Radius(theme.Radius.MD), style.FontSize(theme.Type.Body), style.Padding(6, 10),
	)
	return field
}

func TabBar(theme Theme, selected *ui.Signal[int], labels ...string) ui.Element {
	return ui.Tabs(selected, labels...).Style(
		style.Background(theme.Secondary), style.Radius(theme.Radius.MD), style.Padding(3),
		style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Body),
	)
}

func ProgressBar[V ui.FloatValue](theme Theme, value V) ui.Element {
	return ui.ProgressBar(value).Style(
		style.Background(theme.Border), style.TextColor(theme.Accent), style.Height(6), style.Radius(3), style.MinWidth(80),
	)
}

func progressBarAny(theme Theme, value any, indeterminate bool) ui.Element {
	if indeterminate {
		return ProgressBar(theme, -1.0)
	}
	switch v := value.(type) {
	case nil:
		return ProgressBar(theme, -1.0)
	case float32:
		return ProgressBar(theme, v)
	case float64:
		return ProgressBar(theme, v)
	case int:
		return ProgressBar(theme, v)
	case func() float64:
		return ProgressBar(theme, v)
	case *ui.Signal[float64]:
		return ProgressBar(theme, v)
	case *ui.Memo[float64]:
		return ProgressBar(theme, v)
	case *ui.Async[float64]:
		return ProgressBar(theme, v)
	default:
		return ProgressBar(theme, -1.0)
	}
}

func ModalShell(theme Theme, open *ui.Signal[bool], title string, body func(ui.Element), footer func(ui.Element)) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Justify(style.Center), style.Align(style.Center), style.Background(theme.Backdrop), style.Padding(theme.Spacing.XL))
		panel.Style(
			style.MinWidth(360), style.MaxWidth(620), style.MaxHeight(720),
			style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border),
			style.Radius(theme.Radius.LG), style.Padding(theme.Spacing.XL), style.Gap(theme.Spacing.LG), style.Shadow(theme.Shadow),
		)
		panel.Children(func() {
			if title != "" {
				ui.Text(title).Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			}
			if body != nil {
				body(panel)
			}
			if footer != nil {
				row := ui.Row().Style(style.Justify(style.End), style.Gap(theme.Spacing.SM), style.PaddingTop(theme.Spacing.SM))
				row.Children(func() { footer(row) })
			}
		})
	})
}

type BannerKind string

const (
	BannerInfo     BannerKind = "info"
	BannerSuccess  BannerKind = "success"
	BannerWarning  BannerKind = "warning"
	BannerError    BannerKind = "error"
	BannerProgress BannerKind = "progress"
)

type BannerOptions struct {
	Kind          BannerKind
	Title         string
	Message       string
	ActionLabel   string
	OnAction      func()
	Progress      any
	Indeterminate bool
}

func Banner(theme Theme, opt BannerOptions) ui.Element {
	if opt.Kind == "" {
		opt.Kind = BannerInfo
	}
	fg, bg, icon := bannerColors(theme, opt.Kind)
	el := ui.Row().Style(
		style.Align(style.Center), style.Gap(theme.Spacing.MD), style.Padding(theme.Spacing.MD),
		style.Background(bg), style.BorderWidth(1), style.BorderColor(fg.Alpha(0.25)), style.Radius(theme.Radius.MD),
	)
	el.Children(func() {
		if opt.Kind == BannerProgress {
			Spinner(theme)
		} else {
			Icon(icon, 18).Style(style.TextColor(fg))
		}
		ui.Column().Style(style.Grow(1), style.Gap(3)).Children(func() {
			ui.Text(opt.Title).Style(style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.FontSize(theme.Type.Body))
			if opt.Message != "" {
				ui.Text(opt.Message).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
			}
			if opt.Kind == BannerProgress {
				progressBarAny(theme, opt.Progress, opt.Indeterminate).Style(style.Width(180))
			}
		})
		if opt.ActionLabel != "" && opt.OnAction != nil {
			Button(theme, opt.ActionLabel, ButtonOptions{Variant: ButtonSecondary, Size: ButtonSmall, OnClick: opt.OnAction})
		}
	})
	return el
}

func bannerColors(theme Theme, kind BannerKind) (style.Color, style.Color, IconName) {
	switch kind {
	case BannerSuccess:
		return theme.Success, theme.SuccessSoft, IconCheck
	case BannerWarning:
		return theme.Warning, theme.WarningSoft, IconWarning
	case BannerError:
		return theme.Danger, theme.DangerSoft, IconClose
	case BannerProgress:
		return theme.Accent, theme.AccentSoft, IconRefresh
	default:
		return theme.Info, theme.InfoSoft, IconInfo
	}
}

func ToastHost(theme Theme) {
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(style.Position(style.Absolute), style.Right(16), style.Bottom(16), style.Width(380), style.Gap(10), style.Align(style.End))
	}, func(t ui.ToastParts) {
		kind := BannerInfo
		switch strings.ToLower(t.Type) {
		case "success":
			kind = BannerSuccess
		case "warning":
			kind = BannerWarning
		case "error":
			kind = BannerError
		case "progress":
			kind = BannerProgress
		}
		fg, bg, icon := bannerColors(theme, kind)
		t.Root.Style(
			style.Width(360), style.Padding(12), style.Gap(8), style.Radius(theme.Radius.MD),
			style.Background(theme.SurfaceOverlay), style.BorderWidth(1), style.BorderColor(fg.Alpha(0.28)), style.Shadow(theme.ShadowSM),
		)
		ui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
			if kind == BannerProgress {
				Spinner(theme).Style(style.Width(18), style.Height(18))
			} else {
				Icon(icon, 18).Style(style.TextColor(fg))
			}
			ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
				ui.Text(t.Title).Style(style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.FontSize(theme.Type.Body))
				if t.Description != "" {
					ui.Text(t.Description).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
				}
				if kind == BannerProgress {
					ProgressBar(theme, -1.0).Style(style.MarginTop(6))
				}
			})
			if t.Action != "" {
				t.ActionButton().Style(style.Padding(4, 8), style.Radius(theme.Radius.SM), style.Background(bg), style.TextColor(fg))
			}
			close := t.CloseButton().Label("Dismiss")
			close.Style(style.Width(24), style.Height(24), style.Align(style.Center), style.Justify(style.Center), style.Radius(theme.Radius.SM), style.Background(style.Transparent), style.TextColor(theme.TextMuted))
			close.Children(func() { Icon(IconClose, 14) })
		})
	})
}
