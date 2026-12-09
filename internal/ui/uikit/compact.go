package uikit

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Compatibility wrappers for the former compact settings widget layer still
// used by the settings UI. They share the single declarative implementation
// in components.go.

func CompactPanel(theme Theme, radius float32) style.Attr {
	return style.Of(style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border), style.Radius(radius))
}

func CompactSlider(value *ui.Signal[float64], lo, hi, step float64, theme Theme) ui.Element {
	return Slider(theme, value, lo, hi, SliderOptions{Step: step, Width: 160, Height: 20}).Style(style.Grow(1), style.MinWidth(80))
}

func CompactSliderFillRange(lo, hi, v float64) (float32, float32, bool) {
	if hi <= lo {
		return 0, 0, false
	}
	pos := float32(min(1, max(0, (v-lo)/(hi-lo))))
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

func CompactFieldLabel[V ui.StringValue](theme Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(theme.Type.Small), style.FontWeight(style.Medium), style.TextColor(theme.TextDim))
}

func CompactDescription[V ui.StringValue](theme Theme, text V) ui.Element {
	return ui.Text(text).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.LineHeight(1.3))
}

func CompactRadio(theme Theme, label string, selected func() bool, onClick func()) ui.Element {
	return ui.Button("").Label(label).Selected(selected).OnClick(onClick)
}

func CompactRadioRow[V ui.StringValue](theme Theme, label V, a11y string, selected func() bool, onClick func()) {
	Row(6, func() { CompactRadio(theme, a11y, selected, onClick) }, func() { ui.Text(label).Style(style.FontSize(theme.Type.Body), style.TextColor(theme.Text)) })
}

func CompactChoiceButton[V ui.StringValue](theme Theme, title V, description func() string, status func() string, selected func() bool, onClick func()) ui.Element {
	btn := ui.Button("").Label(title).Selected(selected).OnClick(onClick).Style(style.Grow(1), style.MinWidth(0), style.Padding(7, 9), style.Radius(theme.Radius.MD), style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border), style.Checked(style.BorderColor(theme.Accent), style.Background(theme.AccentSoft)))
	btn.Children(func() {
		Col(2, func() {
			ui.Text(title).Style(style.FontSize(theme.Type.Body), style.FontWeight(style.Medium), style.TextColor(theme.Text), style.TextAlign(style.Center))
			if description != nil {
				ui.Text(description).Style(style.FontSize(theme.Type.Caption+1), style.TextColor(theme.TextDim), style.TextAlign(style.Center))
			}
			if status != nil {
				ui.Text(status).Style(style.FontSize(theme.Type.Caption), style.TextColor(theme.TextDimmer), style.TextAlign(style.Center))
			}
		}).Style(style.Width(style.Fill), style.Align(style.Center))
	})
	return btn
}

func CompactPillButton[V ui.StringValue](theme Theme, label V, selected func() bool, onClick func()) ui.Element {
	return Button(theme, label, ButtonOptions{Variant: ButtonGhost, Size: ButtonSmall, OnClick: onClick}).Selected(selected)
}

func CompactSmallSVGIconAction(theme Theme, icon *ui.SVG, label string, onClick func()) ui.Element {
	btn := ui.Button("").Label(label).OnClick(onClick).Style(style.Width(24), style.Height(24), style.Padding(0), style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.Border), style.TextColor(theme.TextDim))
	btn.Children(func() { SvgIcon(icon, 12) })
	return btn
}
