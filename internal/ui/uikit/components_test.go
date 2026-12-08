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
	mygo := dark.MyGo()
	if mygo.Background != dark.Background || mygo.Accent != dark.Accent || mygo.FontSize != dark.Type.Body {
		t.Fatalf("MyGo theme mapping is incomplete")
	}
	for name, icon := range iconSet {
		if icon == nil {
			t.Fatalf("icon %q did not parse", name)
		}
	}
}

func TestComponentsMountInTester(t *testing.T) {
	theme := DarkTheme()
	tester := ui.NewTester(func() {
		ToastHost(theme)
		open := ui.NewSignal(true)
		ModalShell(theme, open, "Settings", func(panel ui.Element) {
			ui.Text("Modal body")
		}, func(row ui.Element) {
			Button(theme, "Cancel", ButtonOptions{Variant: ButtonSecondary})
			Button(theme, "Save", ButtonOptions{Variant: ButtonPrimary})
		})

		ui.Column().Children(func() {
			SectionHeader(theme, "Library")
			Card(theme).Children(func() {
				Button(theme, "Play", ButtonOptions{Variant: ButtonPrimary, Icon: IconPlay})
				Button(theme, "Delete", ButtonOptions{Variant: ButtonDanger, Size: ButtonSmall})
				Button(theme, "", ButtonOptions{Variant: ButtonIcon, Icon: IconSettings, AriaLabel: "Settings"})
				Badge(theme, "Ready", BadgeSuccess)
				Divider(theme)
				EmptyState(theme, IconMusic, "No songs", "Import music to begin")
				Spinner(theme)
			})

			volume := ui.NewSignal(0.5)
			Slider(theme, volume, 0, 1, SliderOptions{Label: "Volume"})
			eq := ui.NewSignal(0.0)
			Slider(theme, eq, -12, 12, SliderOptions{Orientation: ui.Vertical, Label: "EQ band", Width: 24, Height: 120})
			enabled := ui.NewSignal(true)
			Toggle(theme, enabled, "Enabled")
			choice := ui.NewSignal("one")
			Select(theme, choice, []string{"one", "two"})
			Dropdown(theme, choice, []string{"one", "two"})
			text := ui.NewSignal("")
			TextField(theme, text, "Search")
			tab := ui.NewSignal(0)
			TabBar(theme, tab, "Library", "Streaming")
			ProgressBar(theme, 0.5)
			ProgressBar(theme, -1.0)
			Banner(theme, BannerOptions{Kind: BannerWarning, Title: "Missing files", Message: "Two songs are unavailable"})
			Banner(theme, BannerOptions{Kind: BannerProgress, Title: "Separating", Indeterminate: true})
		})
	}, 800, 900)
	tester.Frame()
	tester.Close()
}
