package uikit

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Tactile switches uikit between the classic flat look (false) and the
// tactile one, whose controls carry light, edges and depth. Every surface
// reads it through style.When, so flipping it restyles open windows in place.
var Tactile = ui.NewSignal(false)

// The tactile material follows one light: it comes from above, so raised
// faces brighten toward their top edge and wear a thin highlight there, every
// control has a dark outer edge that gives it thickness, and wells sink with
// an inner shadow along their top.
var (
	white = style.Hex("#ffffff")
	black = style.Hex("#000000")

	// White text reads on the whole face Emphasis makes of these.
	accentFill = style.Hex("#00468f")
	dangerFill = style.Hex("#b00012")

	edge      = style.LightDark(style.RGBA(15, 17, 26, 0.14), style.RGBA(0, 0, 0, 0.62))
	edgeSoft  = style.LightDark(style.RGBA(15, 17, 26, 0.08), style.RGBA(0, 0, 0, 0.45))
	highlight = style.LightDark(style.RGBA(255, 255, 255, 0.95), style.RGBA(255, 255, 255, 0.09))
	sheen     = style.LightDark(style.RGBA(255, 255, 255, 0.70), style.RGBA(255, 255, 255, 0.055))
	drop      = style.LightDark(style.RGBA(15, 17, 26, 0.10), style.RGBA(0, 0, 0, 0.45))
	sink      = style.LightDark(style.RGBA(15, 17, 26, 0.10), style.RGBA(0, 0, 0, 0.55))
	lip       = style.LightDark(style.RGBA(255, 255, 255, 0.85), style.RGBA(255, 255, 255, 0.05))

	raisedTop    = style.LightDark(style.Hex("#ffffff"), style.Hex("#323238"))
	raisedBottom = style.LightDark(style.Hex("#f1f2f5"), style.Hex("#26262b"))
	raisedHover  = style.LightDark(style.Hex("#f6f7f9"), style.Hex("#2c2c31"))
	raisedPress  = style.LightDark(style.Hex("#e8e9ee"), style.Hex("#212125"))
	wellFill     = style.LightDark(style.Hex("#eceef2"), style.Hex("#101012"))
	panelTop     = style.LightDark(style.Hex("#ffffff"), style.Hex("#202024"))
	panelBottom  = style.LightDark(style.Hex("#f8f8fa"), style.Hex("#1a1a1d"))
	glassTop     = style.LightDark(style.RGB(255, 255, 255), style.RGB(52, 52, 60))
	glassBottom  = style.LightDark(style.RGB(246, 247, 250), style.RGB(36, 36, 42))
	pearlTop     = style.LightDark(style.Hex("#2c2c31"), style.Hex("#ffffff"))
	pearlBottom  = style.LightDark(style.Hex("#141416"), style.Hex("#dcdce3"))
	pearlRim     = style.LightDark(style.RGBA(0, 0, 0, 0.85), style.RGBA(0, 0, 0, 0.55))
)

// press is the motion every tactile control shares: quick enough that a click
// never waits on it, soft enough that the face visibly settles.
var press = ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut}, Shadow: true, Pose: true, Colors: true})

func vertical(top, bottom style.Color) ui.Gradient {
	return ui.LinearGradient{From: top, To: bottom, Angle: 180, Oklab: true}
}

var (
	raisedFace = vertical(raisedTop, raisedBottom)
	raisedLift = vertical(raisedTop, raisedHover)
	raisedSunk = vertical(raisedPress, raisedBottom)
	panelFace  = vertical(panelTop, panelBottom)
	glassFace  = vertical(glassTop, glassBottom)
	pearlFace  = vertical(pearlTop, pearlBottom)
)

// RaisedFace is a neutral control at rest; Raised adds how it answers the
// pointer. A state (Checked) takes the face, which holds no states itself.
var RaisedFace = style.Of(
	ui.GradientFill(raisedFace), style.BorderColor(style.Transparent),
	style.Shadow(
		style.BoxShadow{Y: 1, Color: highlight, Inset: true},
		style.BoxShadow{Spread: 1, Color: edge},
		style.BoxShadow{Y: 1, Blur: 2, Color: drop},
	),
)

// Raised is a neutral control face: secondary buttons, chips, the chosen
// segment.
var Raised = style.Of(
	RaisedFace,
	style.Hover(ui.GradientFill(raisedLift)),
	style.Pressed(ui.GradientFill(raisedSunk), style.Translate(0, 0.5), style.Shadow(
		style.BoxShadow{Y: 1, Blur: 2, Color: sink, Inset: true},
		style.BoxShadow{Spread: 1, Color: edge},
	)),
	press,
)

// Pearl is the round light face of the main transport button: the brightest
// thing on screen, it reads as the one control to reach for.
var Pearl = style.Of(
	ui.GradientFill(pearlFace),
	style.Shadow(
		style.BoxShadow{Y: -1, Color: style.RGBA(0, 0, 0, 0.10), Inset: true},
		style.BoxShadow{Spread: 1, Color: pearlRim},
		style.BoxShadow{Y: 4, Blur: 14, Spread: -2, Color: style.RGBA(0, 0, 0, 0.45)},
	),
	style.Hover(style.Scale(1.04)),
	style.Pressed(style.Scale(0.95)),
	style.Disabled(ui.GradientFill(raisedFace), style.Scale(1), style.Shadow(
		style.BoxShadow{Y: 1, Color: highlight, Inset: true},
		style.BoxShadow{Spread: 1, Color: edge},
	)),
	ui.Animate(&ui.Transition{Animation: ui.Snappy, Shadow: true, Pose: true}),
)

// EmphasisFace is the glossy face of a colored control, from Kumo's recipe:
// the top is c lifted toward white, a 1 DIP highlight runs along the top
// edge, and a ring darker than c gives it an edge.
func EmphasisFace(c style.Color) style.Attr {
	return style.Of(
		ui.GradientFill(vertical(c.Mix(white, 0.18), c)), style.BorderColor(style.Transparent),
		style.Shadow(
			style.BoxShadow{Y: 1, Color: style.RGBA(255, 255, 255, 0.36), Inset: true},
			style.BoxShadow{Spread: 1, Color: c.Mix(black, 0.22)},
			style.BoxShadow{Y: 1, Blur: 2, Color: drop},
			style.BoxShadow{Y: 4, Blur: 12, Spread: -4, Color: c.Alpha(0.55)},
		),
	)
}

const emphasisHoverTop = float32(0.26)

// Emphasis is EmphasisFace answering the pointer: brighter under it, sunk
// while pressed.
func Emphasis(c style.Color) style.Attr {
	return style.Of(
		EmphasisFace(c),
		style.Hover(ui.GradientFill(vertical(c.Mix(white, emphasisHoverTop), c.Mix(white, 0.06)))),
		style.Pressed(ui.GradientFill(vertical(c.Mix(black, 0.06), c.Mix(white, 0.06))), style.Translate(0, 0.5), style.Shadow(
			style.BoxShadow{Y: 1, Blur: 2, Color: style.RGBA(0, 0, 0, 0.25), Inset: true},
			style.BoxShadow{Spread: 1, Color: c.Mix(black, 0.22)},
		)),
		press,
	)
}

// EmphasisAccent and emphasisDanger are the colored faces that hold white
// text.
var (
	EmphasisAccent = style.Of(Emphasis(accentFill), style.TextColor(white))
	emphasisDanger = style.Of(Emphasis(dangerFill), style.TextColor(white))
)

// Well is a surface sunk into the one around it: fields, tracks, the rail of
// a segmented control.
var Well = style.Of(
	style.Background(wellFill), style.BorderColor(style.Transparent),
	style.Shadow(
		style.BoxShadow{Y: 1, Blur: 3, Color: sink, Inset: true},
		style.BoxShadow{Y: 1, Color: lip},
	),
)

// Panel is a raised sheet that holds content: cards, settings groups.
var Panel = style.Of(
	ui.GradientFill(panelFace), style.BorderColor(style.Transparent),
	style.Shadow(
		style.BoxShadow{Y: 1, Color: sheen, Inset: true},
		style.BoxShadow{Spread: 1, Color: edgeSoft},
		style.BoxShadow{Y: 6, Blur: 18, Spread: -6, Color: drop},
	),
)

// Glass floats over everything else: popovers, menus, toasts, dialogs.
var Glass = style.Of(
	ui.GradientFill(glassFace), style.BorderColor(style.Transparent),
	style.Shadow(
		style.BoxShadow{Y: 1, Color: highlight, Inset: true},
		style.BoxShadow{Spread: 1, Color: edge},
		style.BoxShadow{Y: 18, Blur: 44, Spread: -10, Color: style.LightDark(style.RGBA(15, 17, 26, 0.22), style.RGBA(0, 0, 0, 0.75))},
	),
)

// Pressable gives a borderless control (icon buttons, ghost buttons) the
// tactile press: it gives a little under the pointer and springs back.
var Pressable = style.When(Tactile, press, style.Pressed(style.Scale(0.92)))

// BarFace is a toolbar or the playback bar: a face that catches the light
// along its top edge. Bar is it while the tactile look is on.
var BarFace = style.Of(
	ui.GradientFill(vertical(style.LightDark(style.Hex("#fbfbfc"), style.Hex("#212125")), style.LightDark(style.Hex("#f3f4f6"), style.Hex("#19191c")))),
	style.Shadow(style.BoxShadow{Y: 1, Color: sheen, Inset: true}),
)

var Bar = style.When(Tactile, BarFace)

// Selected is the chosen row of a list or the sidebar: a soft raised plate,
// quieter than a button so a column of rows never reads as a column of
// buttons.
var Selected = style.Of(
	ui.GradientFill(vertical(style.LightDark(style.Hex("#ffffff"), style.RGBA(255, 255, 255, 0.10)), style.LightDark(style.Hex("#f3f4f7"), style.RGBA(255, 255, 255, 0.065)))),
	style.BorderColor(style.Transparent),
	style.Shadow(
		style.BoxShadow{Y: 1, Color: sheen, Inset: true},
		style.BoxShadow{Spread: 1, Color: edgeSoft},
		style.BoxShadow{Y: 1, Blur: 3, Color: drop},
	),
)

// Chip is a small tinted label in c: status badges, stem counts.
func Chip(c style.Color) style.Attr {
	return style.Of(
		ui.GradientFill(vertical(c.Alpha(0.30), c.Alpha(0.15))),
		style.Shadow(
			style.BoxShadow{Y: 1, Color: style.RGBA(255, 255, 255, 0.14), Inset: true},
			style.BoxShadow{Spread: 1, Color: c.Alpha(0.42), Inset: true},
		),
	)
}

// Artwork frames a cover: a hairline edge and a short shadow lift it off
// the surface it sits on.
var Artwork = style.When(Tactile, style.Shadow(
	style.BoxShadow{Spread: 0.5, Color: edge},
	style.BoxShadow{Y: 2, Blur: 6, Spread: -1, Color: drop},
))

// Popover is a floating panel that opens from a control: glass, fading up
// into place in under a fifth of a second.
var Popover = style.When(Tactile, popover)

var popover = style.Of(Glass,
	style.Enter(style.Opacity(0), style.Translate(0, 6), style.Scale(0.98)),
	style.Exit(style.Opacity(0), style.Translate(0, 4)),
	ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true, Pose: true, ExitDuration: 110 * time.Millisecond}),
)

// Dialog is a modal panel: glass that settles into place as the backdrop
// fades in.
var Dialog = style.When(Tactile, Glass,
	style.Enter(style.Opacity(0), style.Scale(0.97)),
	style.Exit(style.Opacity(0), style.Scale(0.98)),
	ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true, Pose: true, ExitDuration: 120 * time.Millisecond}),
)

// Notice is a toast: glass that slides in from the side it lives on.
var Notice = style.When(Tactile, Glass,
	style.Enter(style.Opacity(0), style.Translate(24, 0)),
	style.Exit(style.Opacity(0), style.Translate(24, 0)),
	ui.Animate(&ui.Transition{Animation: ui.Snappy, Opacity: true, Pose: true, Position: true, ExitDuration: 160 * time.Millisecond}),
)

// Choice is the look of an option card while the tactile look is on: a
// quiet raised card, and the chosen one lit in accent.
func Choice(chosen func() bool, accent style.Color) style.Attr {
	lit := style.Of(
		ui.GradientFill(vertical(accent.Alpha(0.24), accent.Alpha(0.12))), style.BorderColor(style.Transparent),
		style.Shadow(
			style.BoxShadow{Y: 1, Color: style.RGBA(255, 255, 255, 0.12), Inset: true},
			style.BoxShadow{Spread: 1, Color: accent.Alpha(0.85)},
			style.BoxShadow{Y: 4, Blur: 14, Spread: -4, Color: accent.Alpha(0.45)},
		),
	)
	rest := style.Of(RaisedFace, style.Hover(ui.GradientFill(raisedLift)))
	return style.Dynamic(func() style.Attr {
		switch {
		case !Tactile.Get():
			return style.Of()
		case chosen():
			return lit
		}
		return rest
	})
}

// Tactilely is attrs while the tactile look is on, nothing in the classic
// one.
func Tactilely(attrs ...style.Attr) style.Attr { return style.When(Tactile, attrs...) }

// StyledMenu gives an in-window menu the popover glass, rounded rows and
// the same quick reveal in tactile mode. Menu styles are constant, so the
// look is picked each time the menu opens.
func StyledMenu(build func(*ui.Menu)) func(*ui.Menu) {
	return func(m *ui.Menu) {
		if Tactile.Peek() {
			m.Style(popover).ItemStyle(style.Radius(6))
		}
		build(m)
	}
}
