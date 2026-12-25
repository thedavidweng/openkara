package uikit

import (
	"testing"

	"github.com/egoist/mygo/style"
)

// WCAG 2.2 1.4.3: 4.5 to 1 for text, 3 to 1 for large text; 1.4.11: 3 to 1
// for what tells a control or its state.
func TestThemeContrast(t *testing.T) {
	for name, theme := range map[string]Theme{"light": LightTheme(), "dark mac": DarkMacTheme(), "dark": DarkDesktopTheme(), "dark settings": SettingsTheme(true)} {
		check := func(what string, fg, bg style.Color, want float64) {
			t.Helper()
			if got := Contrast(fg.Over(bg), bg); got < want {
				t.Errorf("%s: %s is %.2f to 1, want %.1f", name, what, got, want)
			}
		}
		grounds := map[string]style.Color{
			"surface": theme.Surface, "muted surface": theme.SurfaceMuted, "background": theme.Background, "sidebar": theme.Sidebar, "toolbar": theme.Toolbar,
			"hovered button": theme.Hover,
		}
		for on, ground := range grounds {
			for what, ink := range map[string]style.Color{"text": theme.Text, "dim text": theme.TextDim, "dimmer text": theme.TextDimmer, "accent": theme.Accent, "danger": theme.Danger, "warning": theme.Warning, "success": theme.Success} {
				check(what+" on "+on, ink, ground, 4.5)
			}
			check("focus ring on "+on, theme.FocusRing, ground, 3)
		}
		selected := theme.SelectedBg.Over(theme.Sidebar)
		check("text on a selected row", theme.Text, selected, 4.5)
		check("dim text on a selected row", theme.TextDim, selected, 4.5)
		check("icon on a selected row", theme.Accent, selected, 3)
		check("focus ring on a selected row", theme.FocusRing, selected, 3)
		for what, pair := range map[string][2]style.Color{
			"accent badge": {theme.Accent, theme.AccentSoft}, "danger badge": {theme.Danger, theme.DangerSoft},
			"warning badge": {theme.Warning, theme.WarningSoft}, "success badge": {theme.Success, theme.SuccessSoft},
		} {
			check(what, pair[0], pair[1].Over(theme.Sidebar), 4.5)
		}
		check("primary button", theme.ControlPrimaryFg, theme.ControlPrimary, 4.5)
		check("accent button", theme.OnAccent, theme.Accent, 4.5)
		check("hovered accent button", theme.OnAccent, theme.AccentHover, 4.5)
		check("danger button", theme.DestructiveFg, theme.Danger, 4.5)
		// Pronunciation under a line is its color too, and is not large.
		check("line sung", theme.LyricsPast, theme.Surface, 4.5)
		check("line to come", theme.LyricsFuture, theme.Surface, 4.5)
		for what, stem := range map[string]style.Color{"vocals": theme.Stem.Vocals, "drums": theme.Stem.Drums, "bass": theme.Stem.Bass, "instruments": theme.Stem.Instruments} {
			check(what+" slider", stem, theme.Sidebar, 3)
		}
	}
	for name, fill := range map[string]style.Color{"accent": accentFill, "danger": dangerFill} {
		if got := Contrast(white, fill.Mix(white, emphasisHoverTop)); got < 4.5 {
			t.Errorf("white on the lightest edge of the tactile %s button is %.2f to 1", name, got)
		}
	}
}
