package settings

// tree.go is the small deferred-emission tree DSL the settings UI is
// written in. A kd ("kid") is a closure that emits elements into whatever
// container is current when it runs; containers are curried so that a page
// reads as nested data instead of imperative element plumbing. Because
// emission is deferred to invocation, a tree argument evaluates to the same
// element tree, in the same order and with the same styles, as the hand-
// written ui.Column().Style(...).Children(func() {...}) nesting it replaces.
//
// Anything imperative (signals, watches, service tasks, one-off widgets) is
// still a valid kid: kd is a plain func() alias, so a func literal mixes
// freely with the declarative helpers.

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

type kd = func()

// all groups kids into a single emission, in order.
func all(kids ...kd) kd {
	return func() {
		for _, k := range kids {
			k()
		}
	}
}

// vc opens a vertical container with attrs and fills it with kids.
func vc(attrs ...style.Attr) func(...kd) kd {
	return func(kids ...kd) kd {
		return func() {
			ui.Column().Style(attrs...).Children(all(kids...))
		}
	}
}

// hr is vc for a horizontal container.
func hr(attrs ...style.Attr) func(...kd) kd {
	return func(kids ...kd) kd {
		return func() {
			ui.Row().Style(attrs...).Children(all(kids...))
		}
	}
}

// tx is a text leaf.
func tx[V ui.StringValue](v V, attrs ...style.Attr) kd {
	return func() { ui.Text(v).Style(attrs...) }
}

// tt is tx bound to the reactive translation of key.
func tt(store *uistate.AppStore, key string, attrs ...style.Attr) kd {
	return tx(trd(store, key), attrs...)
}

// cond shows kids while c is true.
func cond[V ui.BoolValue](c V, kids ...kd) kd {
	return func() { ui.Show(c, all(kids...)) }
}

// condOr shows thenKids while c is true, orKid otherwise.
func condOr[V ui.BoolValue](c V, thenKids kd, orKid kd) kd {
	return func() { ui.Show(c, thenKids, orKid) }
}

// each renders items with row, keyed as ui.For requires.
func each[T any, K comparable, V ui.ListValue[T]](items V, key func(T) K, row func(T) kd) kd {
	return func() {
		ui.For(items, key, func(item T) { row(item)() })
	}
}

// dyn rebuilds fn's emissions whenever the signals fn reads change.
func dyn(fn func()) kd {
	return func() { ui.Dynamic(fn) }
}

// ico is an icon leaf.
func ico(icon uikit.IconName, size float32, attrs ...style.Attr) kd {
	return func() { uikit.Icon(icon, size).Style(attrs...) }
}

func svgico(svg *ui.SVG, size float32, attrs ...style.Attr) kd {
	return func() { uikit.SvgIcon(svg, size).Style(attrs...) }
}

// Theme-independent structural attrs shared across the settings tree.
var (
	fill  = style.Width(style.Fill)
	fillH = style.Height(style.Fill)
	ctr   = style.Align(style.Center)
	start = style.Align(style.Start)
	end   = style.Align(style.End)
	grow1 = style.Grow(1)
	minw0 = style.MinWidth(0)
	noshr = style.NoShrink(true)
	wrap  = style.Wrap(true)

	g1   = style.Gap(1)
	g2   = style.Gap(2)
	g325 = style.Gap(3.25)
	g65  = style.Gap(6.5)
	g975 = style.Gap(9.75)
	g13  = style.Gap(13)

	fs10 = style.FontSize(10)
	fs11 = style.FontSize(11)
	fs12 = style.FontSize(12)
	fs13 = style.FontSize(13)
	fs14 = style.FontSize(14)

	semibold = style.FontWeight(style.Semibold)
	medium   = style.FontWeight(style.Medium)
	lh132    = style.LineHeight(1.32)
	lh135    = style.LineHeight(1.35)
)

// th is the theme plus the text colors and composite panels the settings
// trees reuse, derived once per page instead of restated per element.
type th struct {
	uikit.Theme
	txt  style.Attr // regular text color
	dim  style.Attr // TextDim
	mut  style.Attr // TextMuted
	dmr  style.Attr // TextDimmer
	sub  style.Attr // TextSubtle
	dngr style.Attr // Danger
	acc  style.Attr // Accent
	fld  style.Attr // field label: 12 medium dim
	desc style.Attr // description: 11 dim with line height
	card style.Attr // bordered raised content card (9.75 radius)
	lrow style.Attr // selectable library-row container style
	div  style.Attr // top-bordered section divider item
	divL style.Attr // div with the light border
}

func newTh(theme uikit.Theme) th {
	return th{
		Theme: theme, txt: style.TextColor(theme.Text), dim: style.TextColor(theme.TextDim),
		mut: style.TextColor(theme.TextMuted), dmr: style.TextColor(theme.TextDimmer),
		sub: style.TextColor(theme.TextSubtle), dngr: style.TextColor(theme.Danger),
		acc: style.TextColor(theme.Accent), fld: style.Of(fs12, medium, style.TextColor(theme.TextDim)),
		desc: style.Of(fs11, style.TextColor(theme.TextDim), lh132), card: uikit.CompactPanel(theme, 9.75), lrow: style.Of(
			style.Padding(6.5, 9.75), style.Radius(settingsButtonRad),
			style.Background(theme.Surface), style.BorderWidth(1), style.BorderColor(theme.BorderLight), style.Hover(style.Background(theme.Hover)),
			style.Checked(style.Background(theme.Accent.Alpha(0.15)), style.BorderColor(theme.Accent))),
		div:  style.Of(g65, style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.Border), style.PaddingTop(13)),
		divL: style.Of(g65, style.BorderWidth(1, 0, 0, 0), style.BorderColor(theme.BorderLight), style.PaddingTop(9.75), style.MarginTop(3.25))}
}

// cfgSig seeds a signal from the effective config value, nil-safe.
func cfgSig[T comparable](store *uistate.AppStore, initial T, read func(*config.AppConfig) T) *ui.Signal[T] {
	sig := ui.NewSignal(initial)
	if v, ok := cfgValue(store, read); ok {
		sig.Set(v)
	}
	return sig
}
