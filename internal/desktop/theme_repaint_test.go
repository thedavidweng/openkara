package desktop

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func repaintLuminance(img *image.RGBA, x, y int) int {
	p := img.RGBAAt(x, y)
	return 299*int(p.R) + 587*int(p.G) + 114*int(p.B)
}

func repaintPoints() map[string]struct{ x, y int } {
	return map[string]struct{ x, y int }{
		"sidebar":   {x: 8, y: 500},
		"stage":     {x: 500, y: 100},
		"playerBar": {x: 1000, y: 790},
	}
}

func repaintLuminances(img *image.RGBA) map[string]int {
	out := map[string]int{}
	for name, p := range repaintPoints() {
		out[name] = repaintLuminance(img, p.x, p.y)
	}
	return out
}

func TestThemeSwitchRepaintsMainWindowLive(t *testing.T) {
	store := appstate.NewStore(nil, func(fn func()) { fn() }, func() bool { return true })
	store.ThemePreference.Set(config.ThemeDark)
	store.DarkMode.Set(true)
	desktop := &App{Store: store}

	tester := ui.NewTesterWith(func() { desktop.RootView() }, 1280, 800, ui.TesterOptions{Dark: true})
	defer tester.Close()
	tester.Frame()

	dark := repaintLuminances(tester.Image())

	store.DarkMode.Set(false)
	tester.Frame()
	for name, got := range repaintLuminances(tester.Image()) {
		if got <= dark[name]+100000 {
			t.Errorf("%s did not repaint light: dark luminance %d, light luminance %d", name, dark[name], got)
		}
	}

	store.DarkMode.Set(true)
	tester.Frame()
	for name, got := range repaintLuminances(tester.Image()) {
		if got > dark[name]+20000 {
			t.Errorf("%s did not repaint dark: original dark luminance %d, repainted luminance %d", name, dark[name], got)
		}
	}
}

func TestSystemThemeChangeRepaintsMainWindowLive(t *testing.T) {
	store := appstate.NewStore(nil, func(fn func()) { fn() }, func() bool { return true })
	store.ThemePreference.Set(config.ThemeSystem)
	desktop := &App{Store: store}

	tester := ui.NewTesterWith(func() { desktop.RootView() }, 1280, 800, ui.TesterOptions{Dark: true})
	defer tester.Close()
	tester.Frame()
	dark := repaintLuminances(tester.Image())

	tester.SetDark(false)
	if store.DarkMode.Peek() {
		t.Fatal("system light change did not update the resolved mode")
	}
	for name, got := range repaintLuminances(tester.Image()) {
		if got <= dark[name]+100000 {
			t.Errorf("%s did not follow the system light change: dark luminance %d, light luminance %d", name, dark[name], got)
		}
	}

	tester.SetDark(true)
	if !store.DarkMode.Peek() {
		t.Fatal("system dark change did not update the resolved mode")
	}
	for name, got := range repaintLuminances(tester.Image()) {
		if got > dark[name]+20000 {
			t.Errorf("%s did not follow the system dark change: original dark luminance %d, repainted luminance %d", name, dark[name], got)
		}
	}
}
