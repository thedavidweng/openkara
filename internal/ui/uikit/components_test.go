package uikit

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestThemeTokensAndMyGoTheme(t *testing.T) {
	dark := DarkTheme()
	light := LightTheme()
	if dark.Name != "openkara-dark" || light.Name != "openkara-light" {
		t.Fatalf("unexpected theme names")
	}
	if !dark.Accent.IsSet() || !dark.Karaoke.Active.IsSet() || !dark.Stem.Vocals.IsSet() {
		t.Fatalf("dark semantic colors are unset")
	}
	if dark.Type.Body <= 0 || dark.Spacing.MD <= 0 || dark.Radius.MD <= 0 {
		t.Fatalf("dark scale is incomplete")
	}
	for name, icon := range iconSet {
		if icon == nil {
			t.Fatalf("icon %q did not parse", name)
		}
	}
}

func TestSwitchOnChangeRunsOnlyForUserToggles(t *testing.T) {
	for _, tactile := range []bool{false, true} {
		Tactile.Set(tactile)
		on := ui.NewSignal(false)
		changes := 0
		tt := ui.NewTester(func() { Switch(DarkTheme(), on, "Enable", func() { changes++ }) }, 200, 80)
		tt.Frame()
		on.Set(true)
		tt.Frame()
		if changes != 0 {
			t.Fatalf("tactile=%v: app-set value ran onChange %d times", tactile, changes)
		}
		sw, ok := tt.AccessByRole(ui.RoleSwitch, "Enable")
		if !ok {
			t.Fatalf("tactile=%v: switch not found", tactile)
		}
		tt.ClickAt(ui.Point{X: sw.Bounds.X + sw.Bounds.W/2, Y: sw.Bounds.Y + sw.Bounds.H/2})
		tt.Frame()
		if changes != 1 || on.Peek() {
			t.Fatalf("tactile=%v: click gave changes=%d on=%v, want 1 and false", tactile, changes, on.Peek())
		}
		tt.Close()
	}
	Tactile.Set(false)
}
