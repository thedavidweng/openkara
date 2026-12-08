package uikit

import (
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
	SM     float32
	MD     float32
	LG     float32
	Pill   float32
	Circle float32
}

type StemTheme struct {
	Vocals      style.Color
	Drums       style.Color
	Bass        style.Color
	Instruments style.Color
}

type KaraokeTheme struct {
	Active   style.Color
	Swept    style.Color
	Upcoming style.Color
}

type Theme struct {
	Name string

	Background       style.Color
	Surface          style.Color
	SurfaceRaised    style.Color
	SurfaceOverlay   style.Color
	SurfaceSunken    style.Color
	Glass            style.Color
	Ambience         style.Color
	Backdrop         style.Color
	Text             style.Color
	TextMuted        style.Color
	TextSubtle       style.Color
	TextOnAccent     style.Color
	Accent           style.Color
	AccentHover      style.Color
	AccentPressed    style.Color
	AccentSoft       style.Color
	Secondary        style.Color
	SecondaryHover   style.Color
	SecondaryPressed style.Color
	Border           style.Color
	BorderStrong     style.Color
	FocusRing        style.Color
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

	Karaoke KaraokeTheme
	Stem    StemTheme

	Type     TypeScale
	Spacing  SpacingScale
	Radius   RadiusScale
	Shadow   style.BoxShadow
	ShadowSM style.BoxShadow
}

func DarkTheme() Theme {
	return Theme{
		Name:             "openkara-dark",
		Background:       style.Hex("#090B12"),
		Surface:          style.Hex("#10141F"),
		SurfaceRaised:    style.Hex("#171D2B"),
		SurfaceOverlay:   style.Hex("#202839"),
		SurfaceSunken:    style.Hex("#070910"),
		Glass:            style.RGBA(23, 29, 43, 0.78),
		Ambience:         style.Hex("#243252"),
		Backdrop:         style.RGBA(0, 0, 0, 0.58),
		Text:             style.Hex("#F4F7FB"),
		TextMuted:        style.Hex("#A8B3C5"),
		TextSubtle:       style.Hex("#728096"),
		TextOnAccent:     style.Hex("#FFFFFF"),
		Accent:           style.Hex("#7C5CFF"),
		AccentHover:      style.Hex("#8D71FF"),
		AccentPressed:    style.Hex("#6547E8"),
		AccentSoft:       style.RGBA(124, 92, 255, 0.16),
		Secondary:        style.RGBA(255, 255, 255, 0.08),
		SecondaryHover:   style.RGBA(255, 255, 255, 0.13),
		SecondaryPressed: style.RGBA(255, 255, 255, 0.17),
		Border:           style.RGBA(255, 255, 255, 0.10),
		BorderStrong:     style.RGBA(255, 255, 255, 0.20),
		FocusRing:        style.RGBA(124, 92, 255, 0.55),
		Danger:           style.Hex("#F05265"),
		DangerHover:      style.Hex("#FF6A7C"),
		DangerPressed:    style.Hex("#D93D52"),
		DangerSoft:       style.RGBA(240, 82, 101, 0.16),
		Warning:          style.Hex("#F6B44B"),
		WarningSoft:      style.RGBA(246, 180, 75, 0.16),
		Success:          style.Hex("#35C989"),
		SuccessSoft:      style.RGBA(53, 201, 137, 0.16),
		Info:             style.Hex("#57A7FF"),
		InfoSoft:         style.RGBA(87, 167, 255, 0.16),
		Karaoke: KaraokeTheme{
			Active:   style.Hex("#FFFFFF"),
			Swept:    style.Hex("#8D71FF"),
			Upcoming: style.Hex("#69758D"),
		},
		Stem: StemTheme{
			Vocals:      style.Hex("#FF6B9D"),
			Drums:       style.Hex("#FFB35C"),
			Bass:        style.Hex("#58D68D"),
			Instruments: style.Hex("#58A6FF"),
		},
		Type:     typeScale(),
		Spacing:  spacingScale(),
		Radius:   radiusScale(),
		Shadow:   style.BoxShadow{Y: 14, Blur: 44, Color: style.RGBA(0, 0, 0, 0.42)},
		ShadowSM: style.BoxShadow{Y: 4, Blur: 16, Color: style.RGBA(0, 0, 0, 0.30)},
	}
}

func LightTheme() Theme {
	return Theme{
		Name:             "openkara-light",
		Background:       style.Hex("#F4F6FA"),
		Surface:          style.Hex("#FFFFFF"),
		SurfaceRaised:    style.Hex("#FFFFFF"),
		SurfaceOverlay:   style.Hex("#F9FAFD"),
		SurfaceSunken:    style.Hex("#E9EDF4"),
		Glass:            style.RGBA(255, 255, 255, 0.82),
		Ambience:         style.Hex("#DCE5F8"),
		Backdrop:         style.RGBA(28, 35, 52, 0.36),
		Text:             style.Hex("#151B29"),
		TextMuted:        style.Hex("#536176"),
		TextSubtle:       style.Hex("#7C899D"),
		TextOnAccent:     style.Hex("#FFFFFF"),
		Accent:           style.Hex("#684BEF"),
		AccentHover:      style.Hex("#785DFF"),
		AccentPressed:    style.Hex("#563BD7"),
		AccentSoft:       style.RGBA(104, 75, 239, 0.12),
		Secondary:        style.RGBA(21, 27, 41, 0.06),
		SecondaryHover:   style.RGBA(21, 27, 41, 0.10),
		SecondaryPressed: style.RGBA(21, 27, 41, 0.14),
		Border:           style.RGBA(21, 27, 41, 0.12),
		BorderStrong:     style.RGBA(21, 27, 41, 0.22),
		FocusRing:        style.RGBA(104, 75, 239, 0.45),
		Danger:           style.Hex("#D93650"),
		DangerHover:      style.Hex("#E84D64"),
		DangerPressed:    style.Hex("#BD2941"),
		DangerSoft:       style.RGBA(217, 54, 80, 0.12),
		Warning:          style.Hex("#A96800"),
		WarningSoft:      style.RGBA(233, 157, 34, 0.18),
		Success:          style.Hex("#128057"),
		SuccessSoft:      style.RGBA(30, 164, 108, 0.14),
		Info:             style.Hex("#1769C8"),
		InfoSoft:         style.RGBA(43, 128, 224, 0.13),
		Karaoke: KaraokeTheme{
			Active:   style.Hex("#151B29"),
			Swept:    style.Hex("#684BEF"),
			Upcoming: style.Hex("#8D99AD"),
		},
		Stem: StemTheme{
			Vocals:      style.Hex("#D93678"),
			Drums:       style.Hex("#C36A08"),
			Bass:        style.Hex("#168456"),
			Instruments: style.Hex("#1769C8"),
		},
		Type:     typeScale(),
		Spacing:  spacingScale(),
		Radius:   radiusScale(),
		Shadow:   style.BoxShadow{Y: 14, Blur: 42, Color: style.RGBA(35, 45, 70, 0.20)},
		ShadowSM: style.BoxShadow{Y: 3, Blur: 14, Color: style.RGBA(35, 45, 70, 0.14)},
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
	base.AccentText = t.TextOnAccent
	base.Danger = t.Danger
	base.Warning = t.Warning
	base.Success = t.Success
	base.Focus = t.FocusRing
	base.Selection = t.AccentSoft
	base.Inverse = t.SurfaceOverlay
	base.InverseText = t.Text
	base.Radius = t.Radius.MD
	base.FontSize = t.Type.Body
	base.Spacing = t.Spacing.XS
	return base
}

func typeScale() TypeScale {
	return TypeScale{Caption: 11, Small: 12, Body: 14, BodyLarge: 16, Title: 20, Headline: 28, Display: 40}
}

func spacingScale() SpacingScale {
	return SpacingScale{XXS: 2, XS: 4, SM: 8, MD: 12, LG: 16, XL: 24, XXL: 32}
}

func radiusScale() RadiusScale {
	return RadiusScale{SM: 6, MD: 10, LG: 16, Pill: 999, Circle: 9999}
}
