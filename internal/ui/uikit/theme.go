package uikit

import (
	"runtime"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type TypeScale struct {
	Caption   float32
	Small     float32
	Body      float32
	BodyLarge float32
	Title     float32
	Headline  float32
	Display   float32
}

type SpacingScale struct {
	XXS float32
	XS  float32
	SM  float32
	MD  float32
	LG  float32
	XL  float32
	XXL float32
}

type RadiusScale struct {
	SM          float32
	MD          float32
	LG          float32
	XL          float32
	Stage       float32
	SidebarItem float32
	Pill        float32
	Circle      float32
}

type StemTheme struct {
	Vocals      style.Color
	Drums       style.Color
	Bass        style.Color
	Instruments style.Color
}

type KaraokeTheme struct {
	Active   style.Color
	Past     style.Color
	Swept    style.Color
	Upcoming style.Color
}

type Theme struct {
	Name string

	Background       style.Color
	Surface          style.Color
	SurfaceMuted     style.Color
	Sidebar          style.Color
	Toolbar          style.Color
	SurfaceRaised    style.Color
	SurfaceOverlay   style.Color
	SurfaceSunken    style.Color
	Glass            style.Color
	Ambience         style.Color
	Backdrop         style.Color
	Text             style.Color
	TextDim          style.Color
	TextDimmer       style.Color
	TextMuted        style.Color
	TextSubtle       style.Color
	ControlPrimary   style.Color
	ControlPrimaryFg style.Color
	TextOnAccent     style.Color
	Accent           style.Color
	AccentHover      style.Color
	AccentPressed    style.Color
	AccentSoft       style.Color
	OnAccent         style.Color
	Secondary        style.Color
	SecondaryHover   style.Color
	SecondaryPressed style.Color
	Border           style.Color
	BorderLight      style.Color
	BorderStrong     style.Color
	Hover            style.Color
	Active           style.Color
	GhostHover       style.Color
	SelectedBg       style.Color
	SelectedBorder   style.Color
	FocusRing        style.Color
	Destructive      style.Color
	DestructiveFg    style.Color
	Danger           style.Color
	DangerHover      style.Color
	DangerPressed    style.Color
	DangerSoft       style.Color
	Warning          style.Color
	WarningSoft      style.Color
	Success          style.Color
	SuccessSoft      style.Color
	Info             style.Color
	InfoSoft         style.Color
	LyricsActive     style.Color
	LyricsPast       style.Color
	LyricsFuture     style.Color

	Karaoke KaraokeTheme
	Stem    StemTheme

	Type          TypeScale
	Spacing       SpacingScale
	Radius        RadiusScale
	PanelBlur     float32
	ToolbarHeight float32
	SidebarWidth  float32
	Shadow        style.BoxShadow
	ShadowSM      style.BoxShadow
}

func DarkTheme() Theme {
	if runtime.GOOS == "darwin" {
		return DarkMacTheme()
	}
	return DarkDesktopTheme()
}

func DarkMacTheme() Theme {
	return darkTheme(darkValues{
		surface: "#161618", surfaceMuted: "#1a1a1d", sidebar: "#1d1d20", toolbar: "#202024",
		border: "#2f2f34", borderLight: "#3d3d43", hover: "#2b2b30", active: "#36363d",
		text: "#e6e6eb", textDim: "#a0a0a7", controlPrimary: "#f5f5f7", controlPrimaryFg: "#18181b",
	}, 8, 10)
}

func DarkDesktopTheme() Theme {
	return darkTheme(darkValues{
		surface: "#151618", surfaceMuted: "#1a1c20", sidebar: "#1b1d20", toolbar: "#181a1d",
		border: "#2f3339", borderLight: "#3c4148", hover: "#23272d", active: "#2b3037",
		text: "#d9dde3", textDim: "#9ea6b0", controlPrimary: "#eef2f7", controlPrimaryFg: "#17191d",
	}, 12, 6)
}

func SettingsTheme(dark bool) Theme {
	if !dark {
		return LightTheme()
	}
	theme := darkTheme(darkValues{
		surface: "#121212", surfaceMuted: "#171719", sidebar: "#1c1c1e", toolbar: "#1c1c1e",
		border: "#2c2c2e", borderLight: "#38383a", hover: "#2c2c2e", active: "#3a3a3c",
		text: "#d1d1d6", textDim: "#8e8e93", controlPrimary: "#ebebf5", controlPrimaryFg: "#121212",
	}, 8, 10)
	theme.Background = style.Hex("#1c1c1e")
	theme.GhostHover = style.RGBA(255, 255, 255, 0.04)
	return theme
}

type darkValues struct {
	surface, surfaceMuted, sidebar, toolbar         string
	border, borderLight, hover, active              string
	text, textDim, controlPrimary, controlPrimaryFg string
}

func darkTheme(v darkValues, panelBlur, sidebarRadius float32) Theme {
	accent := style.Hex("#3397ff")
	destructive := style.Hex("#ff3b30")
	warning := style.Hex("#ffb340")
	success := style.Hex("#32d74b")
	textDimmer := style.Hex("#a1a9b3")
	return finishTheme(Theme{
		Name: "openkara-dark", Surface: style.Hex(v.surface), SurfaceMuted: style.Hex(v.surfaceMuted),
		Sidebar: style.Hex(v.sidebar), Toolbar: style.Hex(v.toolbar),
		Border: style.Hex(v.border), BorderLight: style.Hex(v.borderLight),
		Hover: style.Hex(v.hover), Active: style.Hex(v.active),
		Text: style.Hex(v.text), TextDim: style.Hex(v.textDim), TextDimmer: textDimmer, TextSubtle: textDimmer,
		ControlPrimary: style.Hex(v.controlPrimary), ControlPrimaryFg: style.Hex(v.controlPrimaryFg),
		Accent: accent, AccentHover: style.Hex("#4aa3ff"), AccentSoft: accent.Alpha(0.18), OnAccent: style.Hex("#151618"),
		Destructive: destructive, DestructiveFg: style.Hex("#f5f5f7"), DangerSoft: destructive.Alpha(0.16),
		Warning: warning, WarningSoft: warning.Alpha(0.16), Success: success, SuccessSoft: success.Alpha(0.16), InfoSoft: accent.Alpha(0.16),
		Glass: style.RGBA(255, 255, 255, 0.09), Backdrop: style.RGBA(0, 0, 0, 0.5),
		GhostHover: style.RGBA(255, 255, 255, 0.06), SelectedBg: style.RGBA(255, 255, 255, 0.10),
		SelectedBorder: style.RGBA(255, 255, 255, 0.16), FocusRing: style.RGBA(0, 122, 255, 0.55),
		LyricsActive: style.Hex("#ffffff"), LyricsPast: style.RGBA(255, 255, 255, 0.45), LyricsFuture: style.RGBA(255, 255, 255, 0.50),
		Stem: StemTheme{
			Vocals: style.Hex("#ff6b9d"), Drums: style.Hex("#ffb35c"), Bass: style.Hex("#58d68d"), Instruments: style.Hex("#58a6ff"),
		},
		PanelBlur: panelBlur,
		Shadow:    style.BoxShadow{Y: 16, Blur: 48, Color: style.RGBA(0, 0, 0, 0.60)},
		ShadowSM:  style.BoxShadow{Y: 8, Blur: 24, Color: style.RGBA(0, 0, 0, 0.50)},
	}, sidebarRadius)
}

func LightTheme() Theme {
	accent := style.Hex("#0066cc")
	destructive := style.Hex("#d70015")
	warning := style.Hex("#9a5b00")
	success := style.Hex("#1a7f37")
	textDim := style.Hex("#5f636b")
	panelBlur, sidebarRadius := float32(12), float32(6)
	if runtime.GOOS == "darwin" {
		panelBlur, sidebarRadius = 8, 10
	}
	return finishTheme(Theme{
		Name: "openkara-light", Surface: style.Hex("#ffffff"), SurfaceMuted: style.Hex("#f8f8fa"),
		Sidebar: style.Hex("#f6f7f9"), Toolbar: style.Hex("#fbfbfd"),
		Border: style.Hex("#dedfe5"), BorderLight: style.Hex("#d0d2da"),
		Hover: style.Hex("#eceef2"), Active: style.Hex("#e2e5eb"),
		Text: style.Hex("#1d1d1f"), TextDim: textDim, TextDimmer: textDim, TextSubtle: textDim,
		ControlPrimary: style.Hex("#1d1d1f"), ControlPrimaryFg: style.Hex("#ffffff"),
		Accent: accent, AccentHover: style.Hex("#005bb8"), AccentSoft: accent.Alpha(0.12), OnAccent: style.Hex("#ffffff"),
		Destructive: destructive, DestructiveFg: style.Hex("#ffffff"), DangerSoft: destructive.Alpha(0.12),
		Warning: warning, WarningSoft: warning.Alpha(0.14), Success: success, SuccessSoft: success.Alpha(0.14), InfoSoft: accent.Alpha(0.12),
		Glass: style.RGBA(255, 255, 255, 0.86), Backdrop: style.RGBA(255, 255, 255, 0.76),
		GhostHover: style.RGBA(0, 0, 0, 0.055), SelectedBg: style.Hex("#efefef"),
		SelectedBorder: style.Hex("#c3c4c9"), FocusRing: style.RGBA(0, 122, 255, 0.5),
		LyricsActive: style.Hex("#16171a"), LyricsPast: style.RGBA(29, 29, 31, 0.42), LyricsFuture: style.RGBA(29, 29, 31, 0.48),
		Stem: StemTheme{
			Vocals: style.Hex("#d93678"), Drums: style.Hex("#c36a08"), Bass: style.Hex("#168456"), Instruments: style.Hex("#1769c8"),
		},
		PanelBlur: panelBlur,
		Shadow:    style.BoxShadow{Y: 16, Blur: 48, Color: style.RGBA(0, 0, 0, 0.20)},
		ShadowSM:  style.BoxShadow{Y: 8, Blur: 24, Color: style.RGBA(0, 0, 0, 0.15)},
	}, sidebarRadius)
}

// finishTheme derives every token that is invariant across themes from the
// independent ones, so the construction logic exists exactly once.
func finishTheme(t Theme, sidebarRadius float32) Theme {
	t.Background = t.Sidebar
	t.SurfaceRaised = t.SurfaceMuted
	t.SurfaceOverlay = t.Sidebar
	t.SurfaceSunken = t.Surface
	t.Ambience = t.SurfaceMuted
	t.TextMuted = t.TextDim
	t.TextOnAccent = t.OnAccent
	t.AccentPressed = t.AccentHover
	t.Secondary = t.Hover
	t.SecondaryHover = t.Active
	t.SecondaryPressed = t.Active
	t.BorderStrong = t.BorderLight
	t.Danger = t.Destructive
	t.DangerHover = t.Destructive
	t.DangerPressed = t.Destructive
	t.Info = t.Accent
	t.Karaoke = KaraokeTheme{Active: t.LyricsActive, Past: t.LyricsPast, Swept: t.LyricsActive, Upcoming: t.LyricsFuture}
	t.Type = typeScale()
	t.Spacing = spacingScale()
	t.Radius = radiusScale(sidebarRadius)
	t.ToolbarHeight = 48.75
	t.SidebarWidth = 260
	return t
}

func ThemeForMode(dark bool) Theme {
	if dark {
		return DarkTheme()
	}
	return LightTheme()
}

func (t Theme) MyGo() *ui.Theme {
	base := ui.DarkTheme()
	if t.Name == "openkara-light" {
		base = ui.LightTheme()
	}
	base.Background = t.Background
	base.Surface = t.Surface
	base.SurfaceHover = t.SecondaryHover
	base.SurfacePressed = t.SecondaryPressed
	base.Border = t.Border
	base.BorderStrong = t.BorderStrong
	base.Text = t.Text
	base.TextMuted = t.TextMuted
	base.Accent = t.Accent
	base.AccentHover = t.AccentHover
	base.AccentPressed = t.AccentPressed
	base.AccentText = t.OnAccent
	base.Danger = t.Danger
	base.Warning = t.Warning
	base.Success = t.Success
	base.Focus = t.FocusRing
	base.Selection = t.SelectedBg
	base.Inverse = t.SurfaceOverlay
	base.InverseText = t.Text
	base.Radius = t.Radius.MD
	base.FontSize = t.Type.Body
	base.Spacing = t.Spacing.XS
	return base
}

func typeScale() TypeScale {
	return TypeScale{Caption: 10, Small: 12, Body: 13, BodyLarge: 14, Title: 14, Headline: 16, Display: 28}
}

func spacingScale() SpacingScale {
	return SpacingScale{XXS: 1.625, XS: 3.25, SM: 6.5, MD: 9.75, LG: 13, XL: 19.5, XXL: 26}
}

func radiusScale(sidebarItem float32) RadiusScale {
	return RadiusScale{SM: 4.875, MD: 6.5, LG: 10, XL: 12, Stage: 12, SidebarItem: sidebarItem, Pill: 9999, Circle: 9999}
}
