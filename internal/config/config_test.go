package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func ptr[T any](v T) *T { return &v }

func TestDefaults(t *testing.T) {
	var c AppConfig
	if c.EffectiveStemMode() != model.StemModeFour {
		t.Fatal("stem default")
	}
	if c.EffectiveModelVariant() != model.ModelVariantHtdemucs {
		t.Fatal("model default")
	}
	if c.EffectiveLyricsFontStep() != 0 {
		t.Fatal("font default")
	}
	if c.EffectiveEqEnabled() || c.EffectiveEqGainsDB() != [5]float32{} {
		t.Fatal("eq default")
	}
	if c.EffectiveCrossfadeEnabled() || c.EffectiveCrossfadeDurationMS() != 3000 {
		t.Fatal("crossfade default")
	}
	if c.EffectiveLibrarySortMode() != LibrarySortRecentlyImported {
		t.Fatal("sort default")
	}
	if c.EffectiveThemePreference() != ThemeDark {
		t.Fatal("theme default")
	}
	if c.EffectiveUpdatePolicy() != UpdateNotify {
		t.Fatal("update default")
	}
	if c.EffectiveLyricsAlignment() != LyricsAlignmentCenter {
		t.Fatal("alignment default")
	}
	if c.EffectiveRemoteCacheBytesLimit() != DefaultRemoteCacheBytesLimit {
		t.Fatal("cache default")
	}
}

func TestClamping(t *testing.T) {
	step := int8(20)
	duration := uint32(50)
	c := AppConfig{
		LyricsFontStep:      &step,
		CrossfadeDurationMS: &duration,
		EqGainsDB:           &[5]float32{99, -99, float32(0.5), 12, -12},
	}
	if c.EffectiveLyricsFontStep() != 2 {
		t.Fatal("font clamp")
	}
	if c.EffectiveCrossfadeDurationMS() != 500 {
		t.Fatal("duration min")
	}
	want := [5]float32{12, -12, 0.5, 12, -12}
	if c.EffectiveEqGainsDB() != want {
		t.Fatalf("eq clamp: %#v", c.EffectiveEqGainsDB())
	}
}

func TestSaveLoadRoundTripAndAtomicCleanup(t *testing.T) {
	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	mode := model.StemModeTwo
	language := "zh-CN"
	alignment := LyricsAlignmentLeft
	roman := true
	device := "default"
	window := &WindowState{Width: 1200, Height: 800, Maximized: true}
	err = m.Update(func(c *AppConfig) {
		c.StemMode = &mode
		c.Language = &language
		c.LyricsAlignment = &alignment
		c.LyricsRomanizationEnabled = &roman
		c.OutputDeviceID = &device
		c.WindowState = window
	})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Config()
	if cfg.StemMode == nil || *cfg.StemMode != mode {
		t.Fatal("stem roundtrip")
	}
	if cfg.Language == nil || *cfg.Language != language {
		t.Fatal("language roundtrip")
	}
	if cfg.LyricsAlignment == nil || *cfg.LyricsAlignment != alignment {
		t.Fatal("alignment roundtrip")
	}
	if !cfg.EffectiveLyricsRomanizationEnabled() {
		t.Fatal("romanization roundtrip")
	}
	if cfg.OutputDeviceID == nil || *cfg.OutputDeviceID != device {
		t.Fatal("output roundtrip")
	}
	if cfg.WindowState == nil || cfg.WindowState.Width != 1200 || !cfg.WindowState.Maximized {
		t.Fatal("window roundtrip")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp.") {
			t.Fatalf("temp file left behind: %s", entry.Name())
		}
	}
}

func TestCorruptConfigIsQuarantined(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ConfigFilename)
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EffectiveStemMode() != model.StemModeFour {
		t.Fatal("defaults after corrupt")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("corrupt file still active")
	}
	entries, _ := os.ReadDir(dir)
	found := false
	for _, entry := range entries {
		found = found || strings.HasPrefix(entry.Name(), ConfigFilename+".corrupt-")
	}
	if !found {
		t.Fatal("missing corrupt backup")
	}
}

func TestLegacyLibraryMigrationAndActiveRepair(t *testing.T) {
	dir := t.TempDir()
	raw := `{"library_path":"/tmp/Music","active_library_id":"missing","execution_provider":"directml"}`
	if err := os.WriteFile(filepath.Join(dir, ConfigFilename), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LibraryPath != nil {
		t.Fatal("legacy path not cleared")
	}
	if len(cfg.Libraries) != 1 || cfg.Libraries[0].Kind != model.LibraryKindLocal {
		t.Fatal("legacy migration")
	}
	if cfg.ActiveLibraryID == nil || *cfg.ActiveLibraryID != cfg.Libraries[0].ID {
		t.Fatal("active repair")
	}
	if cfg.ExecutionProvider == nil || *cfg.ExecutionProvider != model.ExecutionProviderWebGPU {
		t.Fatal("directml alias")
	}
}

func TestExecutionProviderPlatformDefault(t *testing.T) {
	var c AppConfig
	got := c.EffectiveExecutionProvider()
	if runtime.GOOS == "windows" || (runtime.GOOS == "darwin" && runtime.GOARCH == "arm64") {
		if got != model.ExecutionProviderWebGPU {
			t.Fatalf("want webgpu, got %s", got)
		}
	} else if got != model.ExecutionProviderCPU {
		t.Fatalf("want cpu, got %s", got)
	}
}

func TestStandardDirs(t *testing.T) {
	for name, fn := range map[string]func() (string, error){"app": AppDataDir, "cache": CacheDir, "log": LogDir} {
		dir, err := fn()
		if err != nil || dir == "" {
			t.Fatalf("%s dir: %v %q", name, err, dir)
		}
	}
}
