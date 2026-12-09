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
	surface := style.Hex(v.surface)
	surfaceMuted := style.Hex(v.surfaceMuted)
	sidebar := style.Hex(v.sidebar)
	toolbar := style.Hex(v.toolbar)
	border := style.Hex(v.border)
	borderLight := style.Hex(v.borderLight)
	hover := style.Hex(v.hover)
	active := style.Hex(v.active)
	text := style.Hex(v.text)
	textDim := style.Hex(v.textDim)
	textDimmer := style.Hex("#a1a9b3")
	controlPrimary := style.Hex(v.controlPrimary)
	controlPrimaryFg := style.Hex(v.controlPrimaryFg)
	accent := style.Hex("#3397ff")
	accentHover := style.Hex("#4aa3ff")
	onAccent := style.Hex("#151618")
	destructive := style.Hex("#ff3b30")
	destructiveFg := style.Hex("#f5f5f7")
	success := style.Hex("#32d74b")
	warning := style.Hex("#ffb340")
	lyricsActive := style.Hex("#ffffff")
	lyricsPast := style.RGBA(255, 255, 255, 0.45)
	lyricsFuture := style.RGBA(255, 255, 255, 0.50)

	return Theme{
		Name: "openkara-dark", Background: sidebar, Surface: surface, SurfaceMuted: surfaceMuted,
		Sidebar: sidebar, Toolbar: toolbar, SurfaceRaised: surfaceMuted, SurfaceOverlay: sidebar,
		SurfaceSunken: surface, Glass: style.RGBA(255, 255, 255, 0.09), Ambience: surfaceMuted,
		Backdrop: style.RGBA(0, 0, 0, 0.5), Text: text, TextDim: textDim, TextDimmer: textDimmer,
		TextMuted: textDim, TextSubtle: textDimmer, ControlPrimary: controlPrimary,
		ControlPrimaryFg: controlPrimaryFg, TextOnAccent: onAccent, Accent: accent,
		AccentHover: accentHover, AccentPressed: accentHover, AccentSoft: accent.Alpha(0.18), OnAccent: onAccent,
		Secondary: hover, SecondaryHover: active, SecondaryPressed: active, Border: border,
		BorderLight: borderLight, BorderStrong: borderLight, Hover: hover, Active: active,
		GhostHover: style.RGBA(255, 255, 255, 0.06), SelectedBg: style.RGBA(255, 255, 255, 0.10),
		SelectedBorder: style.RGBA(255, 255, 255, 0.16), FocusRing: style.RGBA(0, 122, 255, 0.55),
		Destructive: destructive, DestructiveFg: destructiveFg, Danger: destructive,
		DangerHover: destructive, DangerPressed: destructive, DangerSoft: destructive.Alpha(0.16),
		Warning: warning, WarningSoft: warning.Alpha(0.16), Success: success, SuccessSoft: success.Alpha(0.16),
		Info: accent, InfoSoft: accent.Alpha(0.16), LyricsActive: lyricsActive, LyricsPast: lyricsPast, LyricsFuture: lyricsFuture,
		Karaoke: KaraokeTheme{Active: lyricsActive, Past: lyricsPast, Swept: lyricsActive, Upcoming: lyricsFuture},
		Stem: StemTheme{
			Vocals: style.Hex("#ff6b9d"), Drums: style.Hex("#ffb35c"), Bass: style.Hex("#58d68d"), Instruments: style.Hex("#58a6ff"),
		},
		Type: typeScale(), Spacing: spacingScale(), Radius: radiusScale(sidebarRadius), PanelBlur: panelBlur,
		ToolbarHeight: 48.75, SidebarWidth: 260,
		Shadow:   style.BoxShadow{Y: 16, Blur: 48, Color: style.RGBA(0, 0, 0, 0.60)},
		ShadowSM: style.BoxShadow{Y: 8, Blur: 24, Color: style.RGBA(0, 0, 0, 0.50)},
	}
}

func LightTheme() Theme {
	surface := style.Hex("#ffffff")
	surfaceMuted := style.Hex("#f8f8fa")
	sidebar := style.Hex("#f6f7f9")
	toolbar := style.Hex("#fbfbfd")
	border := style.Hex("#dedfe5")
	borderLight := style.Hex("#d0d2da")
	hover := style.Hex("#eceef2")
	active := style.Hex("#e2e5eb")
	text := style.Hex("#1d1d1f")
	textDim := style.Hex("#5f636b")
	controlPrimary := style.Hex("#1d1d1f")
	controlPrimaryFg := style.Hex("#ffffff")
	accent := style.Hex("#0066cc")
	accentHover := style.Hex("#005bb8")
	onAccent := style.Hex("#ffffff")
	destructive := style.Hex("#d70015")
	success := style.Hex("#1a7f37")
	warning := style.Hex("#9a5b00")
	lyricsActive := style.Hex("#16171a")
	lyricsPast := style.RGBA(29, 29, 31, 0.42)
	lyricsFuture := style.RGBA(29, 29, 31, 0.48)
	panelBlur, sidebarRadius := float32(12), float32(6)
	if runtime.GOOS == "darwin" {
		panelBlur, sidebarRadius = 8, 10
	}

	return Theme{
		Name: "openkara-light", Background: sidebar, Surface: surface, SurfaceMuted: surfaceMuted,
		Sidebar: sidebar, Toolbar: toolbar, SurfaceRaised: surfaceMuted, SurfaceOverlay: sidebar,
		SurfaceSunken: surface, Glass: style.RGBA(255, 255, 255, 0.86), Ambience: surfaceMuted,
		Backdrop: style.RGBA(255, 255, 255, 0.76), Text: text, TextDim: textDim, TextDimmer: textDim,
		TextMuted: textDim, TextSubtle: textDim, ControlPrimary: controlPrimary,
		ControlPrimaryFg: controlPrimaryFg, TextOnAccent: onAccent, Accent: accent,
		AccentHover: accentHover, AccentPressed: accentHover, AccentSoft: accent.Alpha(0.12), OnAccent: onAccent,
		Secondary: hover, SecondaryHover: active, SecondaryPressed: active, Border: border,
		BorderLight: borderLight, BorderStrong: borderLight, Hover: hover, Active: active,
		GhostHover: style.RGBA(0, 0, 0, 0.055), SelectedBg: style.Hex("#efefef"), SelectedBorder: style.Hex("#c3c4c9"),
		FocusRing: style.RGBA(0, 122, 255, 0.5), Destructive: destructive, DestructiveFg: style.Hex("#ffffff"),
		Danger: destructive, DangerHover: destructive, DangerPressed: destructive, DangerSoft: destructive.Alpha(0.12),
		Warning: warning, WarningSoft: warning.Alpha(0.14), Success: success, SuccessSoft: success.Alpha(0.14),
		Info: accent, InfoSoft: accent.Alpha(0.12), LyricsActive: lyricsActive, LyricsPast: lyricsPast, LyricsFuture: lyricsFuture,
		Karaoke: KaraokeTheme{Active: lyricsActive, Past: lyricsPast, Swept: lyricsActive, Upcoming: lyricsFuture},
		Stem: StemTheme{
			Vocals: style.Hex("#d93678"), Drums: style.Hex("#c36a08"), Bass: style.Hex("#168456"), Instruments: style.Hex("#1769c8"),
		},
		Type: typeScale(), Spacing: spacingScale(), Radius: radiusScale(sidebarRadius), PanelBlur: panelBlur,
		ToolbarHeight: 48.75, SidebarWidth: 260,
		Shadow:   style.BoxShadow{Y: 16, Blur: 48, Color: style.RGBA(0, 0, 0, 0.20)},
		ShadowSM: style.BoxShadow{Y: 8, Blur: 24, Color: style.RGBA(0, 0, 0, 0.15)},
	}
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
