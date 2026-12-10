package uikit

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Child emits UI into the current parent. Constructors take Child rather
// than Element because MyGo elements attach where they are constructed.
type Child func()

func emit(children []Child) func() {
	return func() {
		for _, child := range children {
			if child != nil {
				child()
			}
		}
	}
}

func Row(gap float32, children ...Child) ui.Element {
	return ui.Row().Style(style.Gap(gap)).Children(emit(children))
}

func Col(gap float32, children ...Child) ui.Element {
	return ui.Column().Style(style.Gap(gap)).Children(emit(children))
}

func Card(theme Theme, children ...Child) ui.Element {
	card := ui.Column().Style(
		style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border),
		style.Radius(theme.Radius.LG), style.Padding(theme.Spacing.LG), style.Gap(theme.Spacing.MD),
	)
	return card.Children(emit(children))
}

func Section[V ui.StringValue](theme Theme, title V, children ...Child) ui.Element {
	return Card(theme, append([]Child{func() {
		ui.Text(title).Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
	}}, children...)...)
}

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
	if len(options) != 0 {
		opt = options[0]
		if opt.Variant == "" {
			opt.Variant = ButtonPrimary
		}
		if opt.Size == "" {
			opt.Size = ButtonMedium
		}
	}
	loading, disabled := boolReader(opt.Loading), boolReader(opt.Disabled)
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
		iconSize := float32(14)
		if opt.Size == ButtonLarge {
			iconSize = 18
		}
		if opt.Loading != nil {
			ui.Spinner().Style(style.Width(iconSize), style.Height(iconSize)).Hidden(func() bool { return !loading() })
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

func buttonStyle(theme Theme, variant ButtonVariant, size ButtonSize) style.Attr {
	height, padX, fontSize := float32(28), float32(12), theme.Type.Body
	if size == ButtonSmall {
		height, padX, fontSize = 24, 9, theme.Type.Small
	} else if size == ButtonLarge {
		height, padX, fontSize = 36, 16, theme.Type.BodyLarge
	}
	base := []style.Attr{
		style.MinHeight(height), style.Padding(0, padX), style.Gap(6), style.Radius(theme.Radius.MD),
		style.FontSize(fontSize), style.FontWeight(style.Medium), style.BorderWidth(1), style.BorderColor(style.Transparent),
	}
	switch variant {
	case ButtonPrimary:
		base = append(base, style.Background(theme.ControlPrimary), style.TextColor(theme.ControlPrimaryFg), style.Hover(style.Background(theme.ControlPrimary.Mix(style.Hex("#ffffff"), 0.12))))
	case ButtonSecondary:
		base = append(base, style.Background(theme.Hover), style.TextColor(theme.Text), style.BorderColor(theme.Border), style.Hover(style.Background(theme.Active)))
	case ButtonGhost:
		base = append(base, style.Background(style.Transparent), style.TextColor(theme.TextDim), style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)))
	case ButtonAccent:
		base = append(base, style.Background(theme.Accent), style.TextColor(theme.OnAccent), style.Hover(style.Background(theme.AccentHover)))
	case ButtonDanger:
		base = append(base, style.Background(theme.Danger), style.TextColor(theme.DestructiveFg), style.Hover(style.Background(theme.DangerHover)))
	case ButtonIcon:
		base = append(base, style.Width(height), style.Padding(0), style.Justify(style.Center), style.Background(style.Transparent), style.TextColor(theme.TextDim), style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)))
	}
	return style.Of(base...)
}

func Btn[V ui.StringValue](theme Theme, label V, variant ButtonVariant, onClick func()) ui.Element {
	return Button(theme, label, ButtonOptions{Variant: variant, OnClick: onClick})
}

func IconBtn(theme Theme, icon IconName, label string, onClick func()) ui.Element {
	return Button(theme, "", ButtonOptions{Variant: ButtonIcon, Icon: icon, AriaLabel: label, OnClick: onClick})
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
	IconQueue        IconName = "queue"
	IconSettings     IconName = "settings"
	IconSearch       IconName = "search"
	IconPlus         IconName = "plus"
	IconFolder       IconName = "folder"
	IconMusic        IconName = "music"
	IconMic          IconName = "mic"
	IconSliders      IconName = "sliders"
	IconMonitor      IconName = "monitor"
	IconCloud        IconName = "cloud"
	IconGlobe        IconName = "globe"
	IconYouTube      IconName = "youtube"
	IconCheck        IconName = "check"
	IconClose        IconName = "close"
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
	IconQueue:        svg(`<path d="M4 6h16"/><path d="M4 11h16"/><path d="M4 16h9"/><path d="m17 15 4 3-4 3z" fill="currentColor" stroke="none"/>`),
	IconSettings:     svg(`<circle cx="12" cy="12" r="3"/><path d="M19 12a7 7 0 0 0-.1-1.2l2-1.5-2-3.4-2.3 1a7 7 0 0 0-2-1.2L14.2 3h-4l-.4 2.7a7 7 0 0 0-2 1.2l-2.3-1-2 3.4 2 1.5A7 7 0 0 0 5 12c0 .4 0 .8.1 1.2l-2 1.5 2 3.4 2.3-1a7 7 0 0 0 2 1.2l.4 2.7h4l.4-2.7a7 7 0 0 0 2-1.2l2.3 1 2-3.4-2-1.5c.1-.4.1-.8.1-1.2z"/>`),
	IconSearch:       svg(`<circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/>`),
	IconPlus:         svg(`<path d="M12 5v14"/><path d="M5 12h14"/>`),
	IconFolder:       svg(`<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>`),
	IconMusic:        svg(`<path d="M9 18V5l12-2v13"/><circle cx="6" cy="18" r="3"/><circle cx="18" cy="16" r="3"/>`),
	IconMic:          svg(`<rect x="9" y="2" width="6" height="12" rx="3"/><path d="M5 10a7 7 0 0 0 14 0"/><path d="M12 17v5"/>`),
	IconSliders:      svg(`<path d="M4 6h10"/><path d="M18 6h2"/><circle cx="16" cy="6" r="2"/><path d="M4 12h2"/><path d="M10 12h10"/><circle cx="8" cy="12" r="2"/><path d="M4 18h12"/><path d="M20 18h0"/><circle cx="18" cy="18" r="2"/>`),
	IconMonitor:      svg(`<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8"/><path d="M12 16v4"/>`),
	IconCloud:        svg(`<path d="M17.5 18a4.5 4.5 0 0 0 .4-9A6 6 0 0 0 6.2 10.5 4 4 0 0 0 7 18z"/>`),
	IconGlobe:        svg(`<circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a14 14 0 0 1 0 18"/><path d="M12 3a14 14 0 0 0 0 18"/>`),
	IconYouTube:      svg(`<rect x="2.5" y="6" width="19" height="12" rx="4"/><path d="m10 9.5 5 2.5-5 2.5z" fill="currentColor" stroke="none"/>`),
	IconCheck:        svg(`<path d="m4 12.5 5 5L20 6.5"/>`),
	IconClose:        svg(`<path d="M6 6l12 12"/><path d="M18 6 6 18"/>`),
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

func SectionHeader[V ui.StringValue](theme Theme, title V) ui.Element {
	return ui.Text(title).Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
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
	return ui.Text(label).Style(style.FontSize(theme.Type.Caption), style.FontWeight(style.Medium), style.TextColor(fg), style.Background(bg), style.Padding(2, 7), style.Radius(theme.Radius.Pill), style.NoShrink(true))
}

func Pill[V ui.StringValue](theme Theme, text V, color style.Color) ui.Element {
	return ui.Text(text).Style(style.FontSize(theme.Type.Caption), style.TextColor(color), style.Background(color.Alpha(0.14)), style.Padding(2, 7), style.Radius(theme.Radius.Pill))
}

func Divider(theme Theme) ui.Element { return ui.Divider().Style(style.Background(theme.Border)) }

func EmptyState(theme Theme, icon IconName, title, body string) ui.Element {
	return Col(theme.Spacing.MD, func() {
		Icon(icon, 32).Style(style.TextColor(theme.TextSubtle))
		ui.Text(title).Style(style.FontSize(theme.Type.Title), style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.TextAlign(style.Center))
		if body != "" {
			ui.Text(body).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.TextMuted), style.TextAlign(style.Center), style.MaxWidth(420))
		}
	}).Style(style.Align(style.Center), style.Justify(style.Center), style.Padding(theme.Spacing.XL), style.Grow(1))
}

func Spinner(theme Theme) ui.Element { return ui.Spinner().Style(style.TextColor(theme.Accent)) }

type SliderOptions struct {
	Orientation ui.Orientation
	Step        float64
	LargeStep   float64
	Label       string
	Width       float32
	Height      float32
}

func Slider(theme Theme, value *ui.Signal[float64], lo, hi float64, options ...SliderOptions) ui.Element {
	opt := SliderOptions{Orientation: ui.Horizontal, Width: 180, Height: 24}
	if len(options) != 0 {
		opt = options[0]
	}
	if opt.Width == 0 {
		opt.Width = 180
	}
	el := ui.SliderBase(value, lo, hi, ui.SliderOptions{Orientation: opt.Orientation, Step: opt.Step, LargeStep: opt.LargeStep})
	el.Style(style.Width(opt.Width), style.Height(opt.Height), style.NoShrink(true), style.TextColor(theme.Accent))
	if opt.Label != "" {
		el.Label(opt.Label)
	}
	// SliderBase is behavior-only; use MyGo's native slider look by embedding
	// a native slider is not possible without duplicating the binding, so draw
	// a minimal native-like track and thumb.
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		pos := float32(0)
		if hi > lo {
			pos = float32((value.Peek() - lo) / (hi - lo))
			pos = max(0, min(1, pos))
		}
		if opt.Orientation == ui.Vertical {
			x, h := r.X+r.W/2, r.H-14
			y := r.Y + 7 + (1-pos)*h
			p.Fill(ui.Rect{X: x - 2, Y: r.Y + 7, W: 4, H: h}, theme.Border, 2)
			p.Fill(ui.Rect{X: x - 6, Y: y - 6, W: 12, H: 12}, theme.Accent, 6)
			return
		}
		y, w := r.Y+r.H/2, r.W-14
		x := r.X + 7 + pos*w
		p.Fill(ui.Rect{X: r.X + 7, Y: y - 2, W: w, H: 4}, theme.Border, 2)
		p.Fill(ui.Rect{X: r.X + 7, Y: y - 2, W: pos * w, H: 4}, theme.Accent, 2)
		p.Fill(ui.Rect{X: x - 6, Y: y - 6, W: 12, H: 12}, theme.Accent, 6)
	})
	ui.Effect(func() { value.Get(); el.Repaint() })
	return el
}

func Toggle(theme Theme, value *ui.Signal[bool], label string) ui.Element {
	return ui.Switch(value, label).Style(style.TextColor(theme.Text), style.FontSize(theme.Type.Body))
}

func Select[V ui.ListValue[string]](theme Theme, selected *ui.Signal[string], options V) ui.Element {
	return ui.Select(selected, options).Style(style.Background(theme.SurfaceRaised), style.TextColor(theme.Text), style.BorderColor(theme.Border), style.Radius(theme.Radius.MD), style.FontSize(theme.Type.Body))
}

func TextField(theme Theme, value *ui.Signal[string], placeholder string) *ui.TextInputElement {
	field := ui.TextInput(value).Placeholder(placeholder)
	field.Style(style.Background(theme.SurfaceRaised), style.TextColor(theme.Text), style.BorderColor(theme.Border), style.Radius(theme.Radius.MD), style.FontSize(theme.Type.Body), style.Padding(5, 8))
	return field
}

func TabBar(theme Theme, selected *ui.Signal[int], labels ...string) ui.Element {
	return ui.Tabs(selected, labels...).Style(style.Background(theme.Secondary), style.Radius(theme.Radius.MD), style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Body))
}

func ProgressBar[V ui.FloatValue](theme Theme, value V) ui.Element {
	return ui.ProgressBar(value).Style(style.Background(theme.Border), style.TextColor(theme.Accent), style.Height(5), style.Radius(3), style.MinWidth(60))
}

// progressBarAny accepts the progress values banner callers produce:
// a float64 fraction or a func() float64; anything else is indeterminate.
func progressBarAny(theme Theme, value any, indeterminate bool) ui.Element {
	if !indeterminate {
		switch v := value.(type) {
		case float64:
			return ProgressBar(theme, v)
		case func() float64:
			return ProgressBar(theme, v)
		}
	}
	return ProgressBar(theme, -1.0)
}

func Modal(theme Theme, open *ui.Signal[bool], title string, width float32, body, footer func()) {
	ui.Dialog(open, func(panel ui.Element) {
		panel.Style(style.Width(width), style.MaxWidth(width), style.Gap(theme.Spacing.MD))
		panel.Children(func() {
			if title != "" {
				ui.Text(title).Style(style.FontSize(theme.Type.Headline), style.FontWeight(style.Semibold), style.TextColor(theme.Text))
			}
			if body != nil {
				body()
			}
			if footer != nil {
				Row(theme.Spacing.SM, footer).Style(style.Justify(style.End), style.Width(style.Fill))
			}
		})
	})
}

func ModalShell(theme Theme, open *ui.Signal[bool], title string, body func(ui.Element), footer func(ui.Element)) {
	Modal(theme, open, title, 420, func() {
		if body != nil {
			body(ui.Element{})
		}
	}, func() {
		if footer != nil {
			footer(ui.Element{})
		}
	})
}

func SettingRow[V ui.StringValue](theme Theme, title V, desc string, control Child) ui.Element {
	return Row(theme.Spacing.MD, func() {
		Col(2, func() {
			ui.Text(title).Style(style.FontSize(theme.Type.Body), style.FontWeight(style.Medium), style.TextColor(theme.Text))
			if desc != "" {
				ui.Text(desc).Style(style.FontSize(theme.Type.Small), style.TextColor(theme.TextDim), style.LineHeight(1.3))
			}
		}).Style(style.Grow(1), style.MinWidth(0.01))
	}, control).Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween))
}

func ToggleRow[V ui.StringValue](theme Theme, title V, desc string, checked *ui.Signal[bool], onChange func(bool)) ui.Element {
	if onChange != nil {
		ui.Watch(checked.Get, func(v, _ bool) { onChange(v) })
	}
	return SettingRow(theme, title, desc, func() { ui.Switch(checked, "").Label(title) })
}

func SelectRow[V ui.StringValue](theme Theme, title V, desc string, value *ui.Signal[string], options []string, onChange func(string)) ui.Element {
	if onChange != nil {
		ui.Watch(value.Get, func(v, _ string) { onChange(v) })
	}
	return SettingRow(theme, title, desc, func() { Select(theme, value, options).Label(title) })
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
	Kind                 BannerKind
	Title                string
	Message              string
	ActionLabel          string
	OnAction             func()
	SecondaryActionLabel string
	OnSecondaryAction    func()
	Progress             any
	Indeterminate        bool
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

func Banner(theme Theme, opt BannerOptions) ui.Element {
	if opt.Kind == "" {
		opt.Kind = BannerInfo
	}
	fg, bg, icon := bannerColors(theme, opt.Kind)
	return Row(theme.Spacing.MD, func() {
		if opt.Kind == BannerProgress {
			Spinner(theme)
		} else {
			Icon(icon, 16).Style(style.TextColor(fg))
		}
		Col(2, func() {
			ui.Text(opt.Title).Style(style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.FontSize(theme.Type.Body))
			if opt.Message != "" {
				ui.Text(opt.Message).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
			}
			if opt.Kind == BannerProgress {
				progressBarAny(theme, opt.Progress, opt.Indeterminate).Style(style.Width(180))
			}
		}).Style(style.Grow(1), style.MinWidth(0.01))
		if opt.SecondaryActionLabel != "" && opt.OnSecondaryAction != nil {
			Btn(theme, opt.SecondaryActionLabel, ButtonSecondary, opt.OnSecondaryAction)
		}
		if opt.ActionLabel != "" && opt.OnAction != nil {
			Btn(theme, opt.ActionLabel, ButtonPrimary, opt.OnAction)
		}
	}).Style(style.Align(style.Center), style.Padding(theme.Spacing.MD), style.Background(bg), style.BorderWidth(1), style.BorderColor(fg.Alpha(0.25)), style.Radius(theme.Radius.MD))
}

func ToastHost(theme Theme, dismissLabel string) {
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(style.Position(style.Absolute), style.Right(16), style.Bottom(16), style.Width(360), style.Gap(8), style.Align(style.End))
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
		_, bg, icon := bannerColors(theme, kind)
		t.Root.Style(style.Width(340), style.Padding(10), style.Radius(theme.Radius.MD), style.Background(theme.SurfaceOverlay), style.BorderWidth(1), style.BorderColor(theme.Border), style.Shadow(theme.ShadowSM))
		Row(8, func() {
			if kind == BannerProgress {
				Spinner(theme).Style(style.Width(16), style.Height(16))
			} else {
				Icon(icon, 16)
			}
			Col(2, func() {
				ui.Text(t.Title).Style(style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.FontSize(theme.Type.Body))
				if t.Description != "" {
					ui.Text(t.Description).Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small))
				}
				if kind == BannerProgress {
					ProgressBar(theme, -1.0)
				}
			}).Style(style.Grow(1), style.MinWidth(0.01))
			if t.Action != "" {
				t.ActionButton().Style(style.Background(bg))
			}
			t.CloseButton().Label(dismissLabel).Children(func() { Icon(IconClose, 13) })
		})
	})
}

func FmtBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, suffix := float64(n), "B"
	for _, s := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= unit
		suffix = s
		if value < unit {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", value, suffix)
}

func FmtMS(ms uint64) string {
	total := ms / 1000
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}

func StrOr(value *string, fallback string) string {
	if value != nil && *value != "" {
		return *value
	}
	return fallback
}
