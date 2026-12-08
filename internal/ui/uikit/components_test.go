package uikit

import (
	"testing"

	"github.com/egoist/mygo/style"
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

func TestExactOpenKaraDesignTokens(t *testing.T) {
	mac := DarkMacTheme()
	for name, gotWant := range map[string][2]style.Color{
		"surface":      {mac.Surface, style.Hex("#161618")},
		"muted":        {mac.SurfaceMuted, style.Hex("#1a1a1d")},
		"sidebar":      {mac.Sidebar, style.Hex("#1d1d20")},
		"toolbar":      {mac.Toolbar, style.Hex("#202024")},
		"border":       {mac.Border, style.Hex("#2f2f34")},
		"border light": {mac.BorderLight, style.Hex("#3d3d43")},
		"hover":        {mac.Hover, style.Hex("#2b2b30")},
		"active":       {mac.Active, style.Hex("#36363d")},
		"text":         {mac.Text, style.Hex("#e6e6eb")},
		"text dim":     {mac.TextDim, style.Hex("#a0a0a7")},
		"control":      {mac.ControlPrimary, style.Hex("#f5f5f7")},
		"control fg":   {mac.ControlPrimaryFg, style.Hex("#18181b")},
		"accent":       {mac.Accent, style.Hex("#3397ff")},
		"lyrics":       {mac.LyricsActive, style.Hex("#ffffff")},
	} {
		if gotWant[0] != gotWant[1] {
			t.Errorf("mac %s mismatch", name)
		}
	}
	if mac.GhostHover != style.RGBA(255, 255, 255, 0.06) || mac.SelectedBg != style.RGBA(255, 255, 255, 0.10) || mac.SelectedBorder != style.RGBA(255, 255, 255, 0.16) {
		t.Fatalf("mac alpha tokens mismatch")
	}

	desktop := DarkDesktopTheme()
	if desktop.Surface != style.Hex("#151618") || desktop.SurfaceMuted != style.Hex("#1a1c20") || desktop.Sidebar != style.Hex("#1b1d20") || desktop.Toolbar != style.Hex("#181a1d") || desktop.ControlPrimary != style.Hex("#eef2f7") || desktop.ControlPrimaryFg != style.Hex("#17191d") {
		t.Fatalf("desktop dark tokens mismatch")
	}

	light := LightTheme()
	if light.Surface != style.Hex("#ffffff") || light.SurfaceMuted != style.Hex("#f8f8fa") || light.Sidebar != style.Hex("#f6f7f9") || light.Toolbar != style.Hex("#fbfbfd") || light.Text != style.Hex("#1d1d1f") || light.ControlPrimary != style.Hex("#1d1d1f") || light.ControlPrimaryFg != style.Hex("#ffffff") || light.Accent != style.Hex("#0066cc") || light.LyricsActive != style.Hex("#16171a") {
		t.Fatalf("light tokens mismatch")
	}
	if light.GhostHover != style.RGBA(0, 0, 0, 0.055) || light.LyricsPast != style.RGBA(29, 29, 31, 0.42) || light.LyricsFuture != style.RGBA(29, 29, 31, 0.48) {
		t.Fatalf("light alpha/lyrics tokens mismatch")
	}

	if mac.Type.Body != 13 || mac.Type.Small != 12 || mac.Type.Caption != 10 || mac.Spacing.XS != 3.25 || mac.Spacing.MD != 9.75 || mac.Radius.MD != 6.5 || mac.Radius.Stage != 12 {
		t.Fatalf("compact type/spacing/radius scale mismatch")
	}
	if buttonTextColor(mac, ButtonPrimary) != mac.ControlPrimaryFg || buttonTextColor(mac, ButtonGhost) == mac.Accent || buttonTextColor(mac, ButtonAccent) != mac.OnAccent {
		t.Fatalf("button color semantics mismatch")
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
