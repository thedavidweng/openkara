package settings

import (
	"slices"
	"testing"

	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/lyrics"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func TestLyricsSourcesOrderAndSwitchesPersist(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), Config: cfg}, func(fn func()) { fn() })
	store.SettingsTab.Set(appstate.SettingsTabOnlineSources)
	tester := openSettings(t, store)
	click := func(name string) {
		t.Helper()
		if err := tester.Click(name); err != nil {
			t.Fatal(err)
		}
		frame(t, tester)
	}
	enabled := func() []string {
		saved := cfg.Config()
		return saved.EnabledLyricsSources()
	}

	if tester.HasText("Streaming source") {
		t.Fatal("the streaming row shows without a streaming source")
	}
	click("Move LRCLIB up")
	click("LrcAPI")
	// The hidden streaming row keeps its place.
	if want := []string{lyrics.SourceStreaming, lyrics.SourceLRCLIB, lyrics.SourceAMLL}; !slices.Equal(enabled(), want) {
		t.Fatalf("enabled sources = %v, want %v", enabled(), want)
	}

	click("Musixmatch")
	if slices.Contains(enabled(), lyrics.SourceMusixmatch) || !tester.HasText("Paste the API key from your Musixmatch developer account.") {
		t.Fatalf("Musixmatch turned on without a key: %v", tester.Texts())
	}
}
