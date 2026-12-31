package config

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

const ConfigFilename = "config.json"
const TauriBundleIdentifier = "com.openkara.desktop"
const DefaultRemoteCacheBytesLimit uint64 = 2 * 1024 * 1024 * 1024

const (
	StreamingSourcesDirName = "streaming-sources"
	ModelsDirName           = "models"
	OnnxRuntimeDirName      = "onnxruntime"
	RemoteCacheDirName      = "remote-cache"
	SourceArtworkDirName    = "source-artwork"
	OfflineSongsDirName     = "offline-songs"
	AirPlayDirName          = "airplay"
)

type LibrarySortMode string

const (
	LibrarySortRecentlyImported LibrarySortMode = "recently_imported"
	LibrarySortTitleAsc         LibrarySortMode = "title_asc"
	LibrarySortArtistAsc        LibrarySortMode = "artist_asc"
)

type ThemePreference string

const (
	ThemeSystem ThemePreference = "system"
	ThemeLight  ThemePreference = "light"
	ThemeDark   ThemePreference = "dark"
)

type UIStyle string

const (
	UIStyleClassic UIStyle = "classic"
	UIStyleTactile UIStyle = "tactile"
)

type UpdatePolicy string

const (
	UpdateManual       UpdatePolicy = "manual"
	UpdateNotify       UpdatePolicy = "notify"
	UpdateAutoDownload UpdatePolicy = "auto_download"
)

type LyricsAlignment string

const (
	LyricsAlignmentCenter LyricsAlignment = "center"
	LyricsAlignmentLeft   LyricsAlignment = "left"
)

// LyricsStyle is how timed lyrics show on the stage.
type LyricsStyle string

const (
	// LyricsStyleScroll is a list that scrolls to the line being sung.
	LyricsStyleScroll LyricsStyle = "scroll"
	// LyricsStyleKaraoke is two groups of lines that hold still and take turns.
	LyricsStyleKaraoke LyricsStyle = "karaoke"
	// LyricsStyleLine is the line being sung alone, with the next one below.
	LyricsStyleLine LyricsStyle = "line"
	// LyricsStyleVideo brings each word in as it is sung, for an audience: it
	// cannot be read ahead, so only the audience display offers it.
	LyricsStyleVideo LyricsStyle = "video"
)

// LyricsStyles is every style a singer can read from, in the order menus list them.
var LyricsStyles = []LyricsStyle{LyricsStyleScroll, LyricsStyleKaraoke, LyricsStyleLine}

// LyricsToolbarPosition places the lyrics toolbar within the room the
// stage leaves it, as fractions of that room: 0, 0 is the top right corner
// and 1, 1 the bottom left, so the toolbar keeps its corner as the stage
// resizes.
type LyricsToolbarPosition struct {
	FromRight float32 `json:"from_right"`
	FromTop   float32 `json:"from_top"`
}

type WindowState struct {
	X          *int `json:"x,omitempty"`
	Y          *int `json:"y,omitempty"`
	Width      int  `json:"width,omitempty"`
	Height     int  `json:"height,omitempty"`
	Maximized  bool `json:"maximized,omitempty"`
	FullScreen bool `json:"full_screen,omitempty"`
}

type AppConfig struct {
	GuestFullControl                    bool                      `json:"guest_full_control,omitempty"`
	GuestSources                        *[]string                 `json:"guest_sources,omitempty"`
	GuestMicrophone                     *model.GuestMicrophone    `json:"guest_microphone,omitempty"`
	GuestQRVisible                      bool                      `json:"guest_qr_visible,omitempty"`
	PhoneSeparateRequests               *bool                     `json:"phone_separate_requests,omitempty"`
	LibraryPath                         *string                   `json:"library_path,omitempty"`
	Libraries                           []model.RegisteredLibrary `json:"libraries,omitempty"`
	ActiveLibraryID                     *string                   `json:"active_library_id,omitempty"`
	StemMode                            *model.StemMode           `json:"stem_mode,omitempty"`
	Language                            *string                   `json:"language,omitempty"`
	InterfaceZoom                       *float32                  `json:"interface_zoom,omitempty"`
	LetterShortcuts                     *bool                     `json:"letter_shortcuts,omitempty"`
	HideBatchSeparate                   *bool                     `json:"hide_batch_separate,omitempty"`
	CoverArtBackdrop                    *bool                     `json:"cover_art_backdrop,omitempty"`
	LyricsBlurInactive                  *bool                     `json:"lyrics_blur_inactive,omitempty"`
	LyricsAlignment                     *LyricsAlignment          `json:"lyrics_alignment,omitempty"`
	LyricsStyle                         *LyricsStyle              `json:"lyrics_style,omitempty"`
	AudienceLyricsStyle                 *LyricsStyle              `json:"audience_lyrics_style,omitempty"`
	LyricsRomanizationEnabled           *bool                     `json:"lyrics_romanization_enabled,omitempty"`
	HideUpgradeAll                      *bool                     `json:"hide_upgrade_all,omitempty"`
	ModelVariant                        *model.ModelVariant       `json:"model_variant,omitempty"`
	LyricsFontStep                      *int8                     `json:"lyrics_font_step,omitempty"`
	LyricsToolbarPosition               *LyricsToolbarPosition    `json:"lyrics_toolbar_position,omitempty"`
	LyricsSources                       []LyricsSourcePreference  `json:"lyrics_sources,omitempty"`
	ExecutionProvider                   *model.ExecutionProvider  `json:"execution_provider,omitempty"`
	EqEnabled                           *bool                     `json:"eq_enabled,omitempty"`
	EqGainsDB                           *[5]float32               `json:"eq_gains_db,omitempty"`
	CrossfadeEnabled                    *bool                     `json:"crossfade_enabled,omitempty"`
	CrossfadeDurationMS                 *uint32                   `json:"crossfade_duration_ms,omitempty"`
	OutputDeviceID                      *string                   `json:"output_device_id,omitempty"`
	MicrophoneEnabled                   *bool                     `json:"microphone_enabled,omitempty"`
	MicrophoneDeviceID                  *string                   `json:"microphone_device_id,omitempty"`
	MicrophoneGain                      *float32                  `json:"microphone_gain,omitempty"`
	MicrophoneReverb                    *float32                  `json:"microphone_reverb,omitempty"`
	MicrophonePopFilter                 *bool                     `json:"microphone_pop_filter,omitempty"`
	MicrophoneExclusive                 *bool                     `json:"microphone_exclusive,omitempty"`
	LibrarySortMode                     *LibrarySortMode          `json:"library_sort_mode,omitempty"`
	ThemePreference                     *ThemePreference          `json:"theme_preference,omitempty"`
	UIStyle                             *UIStyle                  `json:"ui_style,omitempty"`
	TactileIntroSeen                    *bool                     `json:"tactile_intro_seen,omitempty"`
	StreamingPreviewImportHintSeen      *bool                     `json:"streaming_preview_import_hint_seen,omitempty"`
	UpdatePolicy                        *UpdatePolicy             `json:"update_policy,omitempty"`
	YoutubeSourceEnabled                *bool                     `json:"youtube_source_enabled,omitempty"`
	ITunesSourceEnabled                 *bool                     `json:"itunes_source_enabled,omitempty"`
	ITunesLibraryPath                   *string                   `json:"itunes_library_path,omitempty"`
	ReportPlaybackActivity              *bool                     `json:"report_playback_activity,omitempty"`
	StreamingAudioQuality               *string                   `json:"streaming_audio_quality,omitempty"`
	RemoteCacheBytesLimit               *uint64                   `json:"remote_cache_bytes_limit,omitempty"`
	StreamingSourcesICloud              bool                      `json:"streaming_sources_icloud,omitempty"`
	PendingMirrorRestore                bool                      `json:"pending_mirror_restore,omitempty"`
	PendingMirrorRestoreActiveLibraryID *string                   `json:"pending_mirror_restore_active_library_id,omitempty"`
	WindowState                         *WindowState              `json:"window_state,omitempty"`
	DismissedBanners                    []string                  `json:"dismissed_banners,omitempty"`
}

// LyricsSourcePreference is an online lyrics source in the user's order.
type LyricsSourcePreference struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// defaultLyricsSources leaves Musixmatch off because it needs the user's key.
var defaultLyricsSources = []LyricsSourcePreference{
	{ID: "streaming", Enabled: true}, {ID: "amll", Enabled: true}, {ID: "lrclib", Enabled: true}, {ID: "musixmatch"}, {ID: "lrcapi", Enabled: true},
}

func valOr[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}

func (c *AppConfig) EffectiveStemMode() model.StemMode { return valOr(c.StemMode, model.StemModeFour) }
func (c *AppConfig) EffectiveModelVariant() model.ModelVariant {
	return valOr(c.ModelVariant, model.ModelVariantHtdemucs)
}
func (c *AppConfig) EffectiveLyricsFontStep() int8 {
	return min(2, max(-2, valOr(c.LyricsFontStep, 0)))
}
func (c *AppConfig) EffectiveLyricsToolbarPosition() LyricsToolbarPosition {
	return valOr(c.LyricsToolbarPosition, LyricsToolbarPosition{})
}

// EffectiveLyricsSources returns every known source once. Sources that a newer
// version added follow the ones the user has already ordered.
func (c *AppConfig) EffectiveLyricsSources() []LyricsSourcePreference {
	out := make([]LyricsSourcePreference, 0, len(defaultLyricsSources))
	has := func(list []LyricsSourcePreference, id string) bool {
		return slices.ContainsFunc(list, func(p LyricsSourcePreference) bool { return p.ID == id })
	}
	for _, p := range c.LyricsSources {
		if has(defaultLyricsSources, p.ID) && !has(out, p.ID) {
			out = append(out, p)
		}
	}
	for _, p := range defaultLyricsSources {
		if !has(out, p.ID) {
			out = append(out, p)
		}
	}
	return out
}

func (c *AppConfig) EnabledLyricsSources() []string {
	out := []string{}
	for _, p := range c.EffectiveLyricsSources() {
		if p.Enabled {
			out = append(out, p.ID)
		}
	}
	return out
}

func (c *AppConfig) EffectiveGuestSources() []string {
	return valOr(c.GuestSources, []string{model.GuestSourceLibrary})
}
func (c *AppConfig) EffectiveGuestMicrophone() model.GuestMicrophone {
	return valOr(c.GuestMicrophone, model.GuestMicrophoneAsk)
}
func (c *AppConfig) EffectivePhoneSeparateRequests() bool {
	return valOr(c.PhoneSeparateRequests, true)
}
func (c *AppConfig) EffectiveEqEnabled() bool            { return valOr(c.EqEnabled, false) }
func (c *AppConfig) EffectiveYoutubeSourceEnabled() bool { return valOr(c.YoutubeSourceEnabled, false) }
func (c *AppConfig) EffectiveITunesSourceEnabled() bool  { return valOr(c.ITunesSourceEnabled, false) }
func (c *AppConfig) EffectiveReportPlaybackActivity() bool {
	return valOr(c.ReportPlaybackActivity, true)
}
func (c *AppConfig) EffectiveStreamingAudioQuality() string {
	switch q := valOr(c.StreamingAudioQuality, "high"); q {
	case "efficient", "high", "lossless", "hires":
		return q
	default:
		return "high"
	}
}
func (c *AppConfig) EffectiveInterfaceZoom() float32   { return valOr(c.InterfaceZoom, 1) }
func (c *AppConfig) EffectiveLetterShortcuts() bool    { return valOr(c.LetterShortcuts, true) }
func (c *AppConfig) EffectiveHideBatchSeparate() bool  { return valOr(c.HideBatchSeparate, false) }
func (c *AppConfig) EffectiveCoverArtBackdrop() bool   { return valOr(c.CoverArtBackdrop, true) }
func (c *AppConfig) EffectiveLyricsBlurInactive() bool { return valOr(c.LyricsBlurInactive, false) }
func (c *AppConfig) EffectiveLyricsRomanizationEnabled() bool {
	return valOr(c.LyricsRomanizationEnabled, true)
}
func (c *AppConfig) EffectiveHideUpgradeAll() bool { return valOr(c.HideUpgradeAll, false) }
func (c *AppConfig) EffectiveLyricsAlignment() LyricsAlignment {
	return valOr(c.LyricsAlignment, LyricsAlignmentCenter)
}

// AudienceLyricsStyleOverride is empty when the audience display follows the
// main window.
func (c *AppConfig) AudienceLyricsStyleOverride() LyricsStyle {
	return valOr(c.AudienceLyricsStyle, "")
}
func (c *AppConfig) EffectiveLyricsStyle() LyricsStyle {
	return valOr(c.LyricsStyle, LyricsStyleScroll)
}
func (c *AppConfig) EffectiveEqGainsDB() [5]float32 {
	gains := valOr(c.EqGainsDB, [5]float32{})
	for i, gain := range gains {
		if math.IsNaN(float64(gain)) || math.IsInf(float64(gain), 0) {
			gain = 0
		}
		gains[i] = float32(math.Max(-12, math.Min(12, float64(gain))))
	}
	return gains
}
func (c *AppConfig) EffectiveCrossfadeEnabled() bool { return valOr(c.CrossfadeEnabled, false) }
func (c *AppConfig) EffectiveCrossfadeDurationMS() uint32 {
	return min(uint32(10000), max(uint32(500), valOr(c.CrossfadeDurationMS, 3000)))
}
func (c *AppConfig) EffectiveMicrophoneEnabled() bool { return valOr(c.MicrophoneEnabled, false) }
func (c *AppConfig) EffectiveMicrophoneGain() float32 {
	gain := valOr(c.MicrophoneGain, 1)
	if math.IsNaN(float64(gain)) || math.IsInf(float64(gain), 0) {
		return 1
	}
	return float32(math.Max(0, math.Min(4, float64(gain))))
}
func (c *AppConfig) EffectiveMicrophoneReverb() float32 {
	amount := valOr(c.MicrophoneReverb, 0.3)
	if math.IsNaN(float64(amount)) || math.IsInf(float64(amount), 0) {
		return 0.3
	}
	return float32(math.Max(0, math.Min(1, float64(amount))))
}
func (c *AppConfig) EffectiveMicrophonePopFilter() bool { return valOr(c.MicrophonePopFilter, true) }
func (c *AppConfig) EffectiveMicrophoneExclusive() bool { return valOr(c.MicrophoneExclusive, false) }

func (c *AppConfig) EffectiveLibrarySortMode() LibrarySortMode {
	return valOr(c.LibrarySortMode, LibrarySortRecentlyImported)
}
func (c *AppConfig) EffectiveThemePreference() ThemePreference {
	return valOr(c.ThemePreference, ThemeDark)
}
func (c *AppConfig) EffectiveUIStyle() UIStyle       { return valOr(c.UIStyle, UIStyleClassic) }
func (c *AppConfig) EffectiveTactileIntroSeen() bool { return valOr(c.TactileIntroSeen, false) }
func (c *AppConfig) EffectiveStreamingPreviewImportHintSeen() bool {
	return valOr(c.StreamingPreviewImportHintSeen, false)
}
func (c *AppConfig) EffectiveUpdatePolicy() UpdatePolicy { return valOr(c.UpdatePolicy, UpdateNotify) }
func (c *AppConfig) EffectiveRemoteCacheBytesLimit() uint64 {
	return valOr(c.RemoteCacheBytesLimit, DefaultRemoteCacheBytesLimit)
}

func webGPUAvailable() bool {
	return runtime.GOOS == "windows" || (runtime.GOOS == "darwin" && runtime.GOARCH == "arm64")
}

func DefaultExecutionProvider() model.ExecutionProvider {
	if webGPUAvailable() {
		return model.ExecutionProviderWebGPU
	}
	return model.ExecutionProviderCPU
}

func AvailableExecutionProviders() []model.ExecutionProvider {
	if webGPUAvailable() {
		return []model.ExecutionProvider{model.ExecutionProviderCPU, model.ExecutionProviderWebGPU}
	}
	return []model.ExecutionProvider{model.ExecutionProviderCPU}
}

func (c *AppConfig) EffectiveExecutionProvider() model.ExecutionProvider {
	if c.ExecutionProvider != nil {
		for _, provider := range AvailableExecutionProviders() {
			if *c.ExecutionProvider == provider {
				return provider
			}
		}
	}
	return DefaultExecutionProvider()
}

func (c *AppConfig) NormalizeForSave() {
	if len(c.Libraries) > 0 {
		c.LibraryPath = nil
	}
	if c.ExecutionProvider != nil && *c.ExecutionProvider == "" {
		c.ExecutionProvider = nil
	}
	activeValid := false
	if c.ActiveLibraryID != nil {
		for _, library := range c.Libraries {
			if library.ID == *c.ActiveLibraryID {
				activeValid = true
				break
			}
		}
	}
	if !activeValid {
		c.ActiveLibraryID = nil
		if len(c.Libraries) > 0 {
			c.ActiveLibraryID = &c.Libraries[0].ID
		}
	}
}

func (c *AppConfig) ActiveLibrary() *model.RegisteredLibrary {
	for i := range c.Libraries {
		if c.ActiveLibraryID != nil && c.Libraries[i].ID == *c.ActiveLibraryID {
			return &c.Libraries[i]
		}
	}
	if len(c.Libraries) > 0 {
		return &c.Libraries[0]
	}
	return nil
}

func cloneConfig(c AppConfig) AppConfig {
	c.Libraries = append([]model.RegisteredLibrary(nil), c.Libraries...)
	c.DismissedBanners = append([]string(nil), c.DismissedBanners...)
	c.LyricsSources = append([]LyricsSourcePreference(nil), c.LyricsSources...)
	for i := range c.Libraries {
		if c.Libraries[i].ConnectionConfig != nil {
			connection := *c.Libraries[i].ConnectionConfig
			c.Libraries[i].ConnectionConfig = &connection
		}
	}
	return c
}

func scrubWebDAVSecrets(c *AppConfig) {
	for i := range c.Libraries {
		library := &c.Libraries[i]
		connection := library.ConnectionConfig
		if connection == nil {
			continue
		}
		webdav := connection.Type == model.RemoteProviderWebDAV || (library.Provider != nil && *library.Provider == model.RemoteProviderWebDAV)
		if !webdav {
			continue
		}
		connection.WebDAVPassword = ""
		connection.AppKey = ""
	}
}

type Manager struct {
	dir string
	mu  sync.RWMutex
	cfg AppConfig
}

func Open(dir string) (*Manager, error) {
	cfg, err := Load(dir)
	if err != nil {
		return nil, err
	}
	return &Manager{dir: dir, cfg: cfg}, nil
}

func (m *Manager) Dir() string { return m.dir }
func (m *Manager) Config() AppConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneConfig(m.cfg)
}
func (m *Manager) Update(fn func(*AppConfig)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := cloneConfig(m.cfg)
	fn(&next)
	if err := saveLocked(m.dir, &next); err != nil {
		return err
	}
	m.cfg = next
	return nil
}
func (m *Manager) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return saveLocked(m.dir, &m.cfg)
}

func Load(dir string) (AppConfig, error) {
	var cfg AppConfig
	data, err := os.ReadFile(filepath.Join(dir, ConfigFilename))
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		quarantineCorrupt(filepath.Join(dir, ConfigFilename))
		return AppConfig{}, nil
	}
	migrateLegacyLibraryPath(&cfg)
	cfg.NormalizeForSave()
	return cfg, nil
}

func saveLocked(dir string, cfg *AppConfig) error {
	copy := cloneConfig(*cfg)
	copy.NormalizeForSave()
	scrubWebDAVSecrets(&copy)
	data, err := json.MarshalIndent(copy, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := WriteFileAtomically(filepath.Join(dir, ConfigFilename), append(data, '\n')); err != nil {
		return err
	}
	*cfg = copy
	return nil
}

// WriteFileAtomically replaces path with contents, or leaves it as it was.
func WriteFileAtomically(path string, contents []byte) error {
	tmp := fmt.Sprintf("%s.tmp.%d.%d", path, os.Getpid(), time.Now().UnixNano())
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err = f.Write(contents); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func quarantineCorrupt(path string) {
	backup := fmt.Sprintf("%s.corrupt-%d", path, time.Now().UnixMilli())
	_ = os.Rename(path, backup)
}

func migrateLegacyLibraryPath(c *AppConfig) {
	if len(c.Libraries) != 0 || c.LibraryPath == nil || *c.LibraryPath == "" {
		return
	}
	root := *c.LibraryPath
	name := filepath.Base(filepath.Clean(root))
	if name == "." || name == string(filepath.Separator) || name == "" {
		name = "OpenKara Library"
	}
	id := LibraryIDForPath(root)
	c.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: id, DisplayName: name, RootPath: root}}
}

func LibraryIDForPath(path string) string {
	return fmt.Sprintf("library-%x", sha256.Sum256([]byte(path)))
}

func AppDataDir() (string, error) {
	if runtime.GOOS != "linux" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(base, TauriBundleIdentifier), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return linuxAppDataDir(home, os.Getenv), nil
}

func linuxAppDataDir(home string, getenv func(string) string) string {
	dataHome := xdgBase(getenv("XDG_DATA_HOME"), home, ".local", "share")
	canonical := filepath.Join(dataHome, TauriBundleIdentifier)
	if _, err := os.Stat(filepath.Join(canonical, ConfigFilename)); err == nil {
		return canonical
	}
	configHome := xdgBase(getenv("XDG_CONFIG_HOME"), home, ".config")
	compatible := filepath.Join(configHome, TauriBundleIdentifier)
	if _, err := os.Stat(filepath.Join(compatible, ConfigFilename)); err == nil {
		return compatible
	}
	return canonical
}

func xdgBase(value, home string, fallback ...string) string {
	if value != "" && filepath.IsAbs(value) {
		return value
	}
	parts := append([]string{home}, fallback...)
	return filepath.Join(parts...)
}

func LogDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Logs", "OpenKara"), nil
	case "windows":
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(base, "OpenKara", "Logs"), nil
	default:
		if base := os.Getenv("XDG_STATE_HOME"); base != "" {
			return filepath.Join(base, "OpenKara"), nil
		}
		return filepath.Join(home, ".local", "state", "OpenKara"), nil
	}
}
