package state

import (
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

// Whatever accent the desktop has, the native controls keep the contrast of
// WCAG 2.2 AA (1.4.3 and 1.4.11).
func TestNativeThemeContrast(t *testing.T) {
	for _, accent := range []string{"", "#007aff", "#ffc600", "#8c8c8c", "#f74f9e"} {
		for _, dark := range []bool{false, true} {
			var prefs ui.Preferences
			if accent != "" {
				prefs.Accent = style.Hex(accent)
			}
			theme := nativeTheme(dark, prefs)
			page := uikit.LightTheme().Background
			if dark {
				page = uikit.SettingsTheme(true).Background
			}
			for _, c := range []struct {
				what   string
				fg, bg style.Color
				want   float64
			}{
				{"text on the accent", theme.AccentText, theme.Accent, 4.5},
				{"link", theme.Accent, page, 4.5},
				{"danger button", theme.Danger, theme.Surface, 4.5},
				{"muted text", theme.TextMuted, page, 4.5},
				{"check box edge", theme.Resolve(theme.BorderStrong), page, 3},
				{"focus ring", theme.Focus, page, 3},
			} {
				if got := uikit.Contrast(c.fg, c.bg); got < c.want {
					t.Errorf("accent %q, dark %v: %s is %.2f to 1", accent, dark, c.what, got)
				}
			}
		}
	}
}
