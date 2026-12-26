package uikit

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The controls below are the native widgets in the classic look and drawn
// ones in the tactile look, so the classic look stays exactly as MyGo draws
// it.

var (
	switchTrack = style.Of(
		style.Width(42), style.Height(24), style.Radius(12), style.Padding(0), style.NoShrink(true), style.Position(style.Relative),
		Well, style.FocusVisible(style.Shadow(style.BoxShadow{Spread: 2, Color: adaptiveOpenKaraTheme.FocusRing})),
		ui.Animate(&ui.Transition{Animation: ui.Snappy, Colors: true, Shadow: true}),
	)
	switchKnob = style.Of(
		style.Position(style.Absolute), style.Top(2), style.Left(2), style.Width(20), style.Height(20), style.Radius(10),
		ui.GradientFill(vertical(style.Hex("#ffffff"), style.Hex("#e3e4ea"))),
		style.Shadow(style.BoxShadow{Spread: 0.5, Color: style.RGBA(0, 0, 0, 0.18)}, style.BoxShadow{Y: 1, Blur: 3, Color: style.RGBA(0, 0, 0, 0.35)}),
		ui.Animate(&ui.Transition{Animation: ui.Snappy, Position: true}),
	)
	switchKnobOn = style.Of(style.Left(20))
)

// Switch is a labelled on/off switch. onChange, when not nil, runs only for
// the user's own toggles.
func Switch(theme Theme, on *ui.Signal[bool], label string, onChange func()) {
	ui.Show(Tactile, func() {
		track := ui.SwitchBase(on).Label(label).Style(switchTrack, style.Checked(EmphasisFace(theme.Accent))).OnChange(onChange)
		track.Children(func() {
			ui.Box().Style(switchKnob, style.When(on, switchKnobOn))
		})
	}, func() {
		ui.Switch(on, "").Label(label).Style(style.Padding(2, 0), style.MinHeight(24)).OnChange(onChange)
	})
}

var (
	segmentRail = style.Of(Well, style.Padding(2), style.NoShrink(true), style.Gap(2), style.Radius(8), style.Align(style.Center))
	segmentItem = style.Of(
		style.MinHeight(24), style.Padding(0, 12), style.Radius(6), style.NoShrink(true), style.Justify(style.Center), style.Align(style.Center),
		style.FontSize(12), style.FontWeight(style.Medium), style.Cursor(style.CursorPointer),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut}, Colors: true, Shadow: true}),
	)
)

// Segmented is a row of mutually exclusive choices.
func Segmented(theme Theme, selected *ui.Signal[int], label string, labels ...string) {
	ui.Show(Tactile, func() {
		parts := ui.SegmentedBase(selected)
		parts.Group.Label(label).Style(segmentRail)
		parts.Group.Children(func() {
			for _, text := range labels {
				parts.Segment().Style(segmentItem, style.TextColor(theme.TextDim), style.Hover(style.TextColor(theme.Text)),
					style.Checked(RaisedFace, style.TextColor(theme.Text))).Children(func() {
					ui.Text(text).Style(style.SingleLine(true))
				})
			}
		})
	}, func() {
		ui.Segmented(selected, labels...).Label(label).Style(style.MinHeight(30))
	})
}

// SliderOptions are a Slider's optional behavior.
type SliderOptions struct {
	// Step snaps the value and marks each step under the track.
	Step     float64
	Disabled func() bool
	// Value is the value in words, for assistive technology.
	Value   func() string
	Tooltip func() string
}

// Slider sets value between lo and hi; the tactile track fills in fill.
// Style applies to the classic and the tactile slider alike, so callers size
// it once.
func Slider(fill style.Color, value *ui.Signal[float64], lo, hi float64, label string, opt SliderOptions, attrs ...style.Attr) {
	finish := func(el ui.Element) {
		el.Label(label).Style(attrs...)
		if opt.Value != nil {
			el.Value(opt.Value)
		}
		if opt.Tooltip != nil {
			el.Tooltip(opt.Tooltip)
		}
		if opt.Disabled != nil {
			el.Disabled(opt.Disabled)
		}
	}
	ui.Show(Tactile, func() {
		el := ui.SliderBase(value, lo, hi, ui.SliderOptions{Step: opt.Step}).Style(style.Height(20), style.MinWidth(60), style.Radius(6), style.Cursor(style.CursorPointer))
		finish(el)
		el.Draw(func(p *ui.Painter, r ui.Rect) {
			at := func(v float64) float32 {
				if hi <= lo {
					return 0
				}
				return float32(min(max((v-lo)/(hi-lo), 0), 1))
			}
			if opt.Step > 0 {
				drawTicks(p, r, int((hi-lo)/opt.Step))
			}
			// A range across zero, as an equalizer band's, fills out from zero.
			DrawTrack(p, r, at(min(max(0, lo), hi)), at(value.Peek()), fill, true, p.Hovered() || p.Pressed())
		})
		ui.Effect(func() {
			value.Get()
			el.Repaint()
		})
	}, func() {
		if opt.Step > 0 {
			finish(ui.StepSlider(value, lo, hi, opt.Step))
		} else {
			finish(ui.Slider(value, lo, hi))
		}
	})
}

// drawTicks marks steps below the track while they are few enough to tell
// apart.
func drawTicks(p *ui.Painter, r ui.Rect, steps int) {
	track := TrackRect(r)
	if steps < 1 || track.W/float32(steps) < 4 {
		return
	}
	y := track.Y + track.H + 3
	for i := 0; i <= steps; i++ {
		x := track.X + track.W*float32(i)/float32(steps)
		p.Fill(ui.Rect{X: x - 0.5, Y: y, W: 1, H: 3}, sink, 0)
	}
}

const trackH, knobSize = float32(6), float32(14)

// TrackRect is the track DrawTrack paints in r: inset by half a knob at
// each end, so the knob never leaves r.
func TrackRect(r ui.Rect) ui.Rect {
	return ui.Rect{X: r.X + knobSize/2, Y: r.Y + (r.H-trackH)/2, W: max(r.W-knobSize, 0), H: trackH}
}

// DrawTrack paints a tactile slider across r: a sunk track, the part from
// origin to fraction filled and glowing in fill, and a pearl knob at
// fraction. Seek bars draw with it too. The knob shows while knob is true;
// active enlarges it.
func DrawTrack(p *ui.Painter, r ui.Rect, origin, fraction float32, fill style.Color, knob, active bool) {
	track := TrackRect(r)
	p.Fill(track, wellFill, trackH/2)
	p.InsetShadow(track, trackH/2, 0, 1, 2, 0, sink)
	if w := track.W * abs(fraction-origin); w > 0 {
		filled := ui.Rect{X: track.X + track.W*min(origin, fraction), Y: track.Y, W: w, H: trackH}
		if origin == 0 {
			filled.W = max(w, trackH)
		}
		p.Shadow(filled, trackH/2, 0, 0, 8, 0, fill.Alpha(0.45))
		p.FillGradient(filled, ui.LinearGradient{From: fill.Mix(black, 0.08), To: fill.Mix(white, 0.22), Angle: 90, Oklab: true}, trackH/2)
	}
	if knob {
		DrawKnob(p, r, fraction, active)
	}
}

// DrawKnob paints the pearl knob of DrawTrack at fraction of the track in r.
func DrawKnob(p *ui.Painter, r ui.Rect, fraction float32, active bool) {
	track := TrackRect(r)
	size := knobSize
	if active {
		size += 2
	}
	k := ui.Rect{X: track.X + track.W*fraction - size/2, Y: r.Y + (r.H-size)/2, W: size, H: size}
	p.Shadow(k, size/2, 0, 1, 4, 0, style.RGBA(0, 0, 0, 0.45))
	p.FillGradient(k, ui.LinearGradient{From: style.Hex("#ffffff"), To: style.Hex("#dcdde3"), Angle: 180, Oklab: true}, size/2)
	p.Border(k, style.RGBA(0, 0, 0, 0.22), 0.5, size/2)
}

// PlainButton and PrimaryButton are MyGo's own buttons, which keep its
// look in classic mode and wear the material in tactile mode.
func PlainButton[V ui.StringValue](label V) ui.Element {
	return ui.Button(label).Style(Tactilely(Raised))
}

func PrimaryButton[V ui.StringValue](label V) ui.Element {
	return ui.PrimaryButton(label).Style(Tactilely(EmphasisAccent))
}

// Destructive marks a button that cannot be undone: red text in classic
// mode, a solid red button in tactile mode.
var Destructive = style.Of(style.TextColor(style.Palette.Danger),
	Tactilely(emphasisDanger))

func abs(v float32) float32 { return max(v, -v) }
