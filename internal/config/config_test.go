package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
	if c.EffectiveMicrophoneEnabled() || c.EffectiveMicrophoneGain() != 1 || c.EffectiveMicrophoneReverb() != 0.3 || !c.EffectiveMicrophonePopFilter() || c.EffectiveMicrophoneExclusive() {
		t.Fatal("microphone defaults")
	}
	if c.EffectiveLibrarySortMode() != LibrarySortRecentlyImported {
		t.Fatal("sort default")
	}
	if c.EffectiveThemePreference() != ThemeDark {
		t.Fatal("theme default")
	}
	if c.EffectiveUIStyle() != UIStyleClassic || c.EffectiveTactileIntroSeen() {
		t.Fatal("ui style defaults")
	}
	if c.EffectiveUpdatePolicy() != UpdateNotify {
		t.Fatal("update default")
	}
	if c.EffectiveLyricsAlignment() != LyricsAlignmentCenter {
		t.Fatal("alignment default")
	}
	if !c.EffectiveLyricsRomanizationEnabled() {
		t.Fatal("romanization default")
	}
	if c.EffectiveRemoteCacheBytesLimit() != DefaultRemoteCacheBytesLimit {
		t.Fatal("cache default")
	}
}

func TestLyricsRomanizationExplicitFalseOverridesDefault(t *testing.T) {
	off := false
	c := AppConfig{LyricsRomanizationEnabled: &off}
	if c.EffectiveLyricsRomanizationEnabled() {
		t.Fatal("explicit false did not disable romanization")
	}

	dir := t.TempDir()
	manager, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Update(func(c *AppConfig) { c.LyricsRomanizationEnabled = &off }); err != nil {
		t.Fatal(err)
	}
	loaded, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loaded.Config()
	if cfg.LyricsRomanizationEnabled == nil || *cfg.LyricsRomanizationEnabled || cfg.EffectiveLyricsRomanizationEnabled() {
		t.Fatalf("explicit false did not round-trip: %+v", cfg.LyricsRomanizationEnabled)
	}
}

func TestClamping(t *testing.T) {
	step := int8(20)
	duration := uint32(50)
	microphoneGain := float32(99)
	microphoneReverb := float32(-1)
	c := AppConfig{
		LyricsFontStep:      &step,
		CrossfadeDurationMS: &duration,
		EqGainsDB:           &[5]float32{99, -99, float32(0.5), 12, -12},
		MicrophoneGain:      &microphoneGain,
		MicrophoneReverb:    &microphoneReverb,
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
	if c.EffectiveMicrophoneGain() != 4 || c.EffectiveMicrophoneReverb() != 0 {
		t.Fatal("microphone clamp")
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

func TestFailedUpdateLeavesMemoryUnchanged(t *testing.T) {
	dir := t.TempDir()
	manager, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := manager.Update(func(c *AppConfig) { c.DismissedBanners = append(c.DismissedBanners, "runtime_required") }); err == nil {
		t.Fatal("update unexpectedly saved into a file")
	}
	if got := manager.Config().DismissedBanners; len(got) != 0 {
		t.Fatalf("failed update left dismissed banners in memory: %+v", got)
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

func TestAppDataDirUsesTauriBundleIdentifier(t *testing.T) {
	dir, err := AppDataDir()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dir) != TauriBundleIdentifier {
		t.Fatalf("app data dir = %q", dir)
	}
	if runtime.GOOS == "darwin" {
		home, _ := os.UserHomeDir()
		want := filepath.Join(home, "Library", "Application Support", TauriBundleIdentifier)
		if dir != want {
			t.Fatalf("macOS app data dir = %q, want %q", dir, want)
		}
	}
}

func TestLinuxAppDataDirPrefersTauriDataHomeWithConfigCompatibility(t *testing.T) {
	home := t.TempDir()
	dataHome := filepath.Join(home, "data")
	configHome := filepath.Join(home, "config")
	env := map[string]string{"XDG_DATA_HOME": dataHome, "XDG_CONFIG_HOME": configHome}
	getenv := func(key string) string { return env[key] }
	want := filepath.Join(dataHome, TauriBundleIdentifier)
	if got := linuxAppDataDir(home, getenv); got != want {
		t.Fatalf("fresh linux dir = %q, want %q", got, want)
	}

	legacy := filepath.Join(configHome, TauriBundleIdentifier)
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, ConfigFilename), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := linuxAppDataDir(home, getenv); got != legacy {
		t.Fatalf("compatible linux dir = %q, want %q", got, legacy)
	}

	canonical := filepath.Join(dataHome, TauriBundleIdentifier)
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(canonical, ConfigFilename), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := linuxAppDataDir(home, getenv); got != canonical {
		t.Fatalf("canonical linux dir = %q, want %q", got, canonical)
	}
}

func TestTauriConfigSchemaRoundTrip(t *testing.T) {
	dir := t.TempDir()
	raw := `{
	  "active_library_id":"library-local",
	  "libraries":[{"kind":"local","id":"library-local","display_name":"Local","root_path":"/tmp/library"}],
	  "stem_mode":"two_stem",
	  "language":"zh-CN",
	  "hide_batch_separate":true,
	  "cover_art_backdrop":false,
	  "lyrics_blur_inactive":true,
	  "hide_upgrade_all":true,
	  "model_variant":"htdemucs_ft",
	  "lyrics_font_step":1,
	  "execution_provider":"xnnpack",
	  "eq_enabled":true,
	  "eq_gains_db":[1,2,3,4,5],
	  "crossfade_enabled":true,
	  "crossfade_duration_ms":2500,
	  "library_sort_mode":"title_asc",
	  "theme_preference":"system",
	  "ui_style":"tactile",
	  "tactile_intro_seen":true,
	  "update_policy":"auto_download",
	  "youtube_source_enabled":true,
	  "remote_cache_bytes_limit":12345,
	  "pending_mirror_restore":true,
	  "pending_mirror_restore_active_library_id":"library-local"
	}`
	if err := os.WriteFile(filepath.Join(dir, ConfigFilename), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := manager.Config()
	if cfg.ActiveLibraryID == nil || *cfg.ActiveLibraryID != "library-local" || len(cfg.Libraries) != 1 {
		t.Fatalf("registry not preserved: %+v", cfg)
	}
	if !cfg.EffectiveLyricsBlurInactive() || !cfg.EffectiveHideBatchSeparate() || !cfg.EffectiveHideUpgradeAll() || !cfg.EffectiveYoutubeSourceEnabled() {
		t.Fatalf("boolean preferences not preserved: %+v", cfg)
	}
	if cfg.EffectiveLyricsFontStep() != 1 || cfg.EffectiveCrossfadeDurationMS() != 2500 || cfg.EffectiveLibrarySortMode() != LibrarySortTitleAsc || cfg.EffectiveThemePreference() != ThemeSystem || cfg.EffectiveUIStyle() != UIStyleTactile || !cfg.EffectiveTactileIntroSeen() {
		t.Fatalf("scalar preferences not preserved: %+v", cfg)
	}
	if err := manager.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ConfigFilename))
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"active_library_id", "libraries", "stem_mode", "language", "hide_batch_separate", "cover_art_backdrop",
		"lyrics_blur_inactive", "hide_upgrade_all", "model_variant", "lyrics_font_step", "execution_provider",
		"eq_enabled", "eq_gains_db", "crossfade_enabled", "crossfade_duration_ms", "library_sort_mode",
		"theme_preference", "update_policy", "youtube_source_enabled", "remote_cache_bytes_limit",
		"pending_mirror_restore", "pending_mirror_restore_active_library_id",
	} {
		if _, ok := saved[key]; !ok {
			t.Errorf("saved config missing %s: %s", key, data)
		}
	}
}

func TestWebDAVPasswordNeverPersisted(t *testing.T) {
	dir := t.TempDir()
	manager, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	provider := model.RemoteProviderWebDAV
	password := "ultra-secret-webdav-password"
	libraryID := "library-webdav"
	err = manager.Update(func(c *AppConfig) {
		c.Libraries = []model.RegisteredLibrary{{
			Kind: model.LibraryKindRemote, ID: libraryID, DisplayName: "WebDAV", Provider: &provider,
			ConnectionConfig: &model.RemoteConnectionConfig{
				Type: model.RemoteProviderWebDAV, ServerURL: "https://dav.example.test", OAuthClientID: "user",
				AppKey: password, WebDAVPassword: password, CredentialKey: libraryID,
			},
		}}
		c.ActiveLibraryID = &libraryID
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ConfigFilename))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), password) {
		t.Fatalf("config persists plaintext WebDAV password: %s", data)
	}
	var saved struct {
		Libraries []struct {
			ConnectionConfig map[string]any `json:"connection_config"`
		} `json:"libraries"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Libraries) != 1 {
		t.Fatalf("saved libraries missing: %s", data)
	}
	connection := saved.Libraries[0].ConnectionConfig
	if _, ok := connection["app_key"]; ok {
		t.Fatalf("webdav app_key persisted: %s", data)
	}
	if got := connection["credential_key"]; got != libraryID {
		t.Fatalf("credential_key = %#v in %s", got, data)
	}
}

func TestLyricsSourcesKeepUserOrderAndAddNewOnes(t *testing.T) {
	cfg := AppConfig{LyricsSources: []LyricsSourcePreference{{ID: "lrcapi", Enabled: true}, {ID: "retired", Enabled: true}, {ID: "amll"}, {ID: "lrcapi"}}}
	want := []LyricsSourcePreference{{ID: "lrcapi", Enabled: true}, {ID: "amll"}, {ID: "streaming", Enabled: true}, {ID: "lrclib", Enabled: true}, {ID: "musixmatch"}}
	if got := cfg.EffectiveLyricsSources(); !slices.Equal(got, want) {
		t.Fatalf("sources = %v, want %v", got, want)
	}
}
