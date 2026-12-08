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

type WindowState struct {
	X          *int `json:"x,omitempty"`
	Y          *int `json:"y,omitempty"`
	Width      int  `json:"width,omitempty"`
	Height     int  `json:"height,omitempty"`
	Maximized  bool `json:"maximized,omitempty"`
	FullScreen bool `json:"full_screen,omitempty"`
}

type AppConfig struct {
	LibraryPath                         *string                   `json:"library_path,omitempty"`
	Libraries                           []model.RegisteredLibrary `json:"libraries,omitempty"`
	ActiveLibraryID                     *string                   `json:"active_library_id,omitempty"`
	StemMode                            *model.StemMode           `json:"stem_mode,omitempty"`
	Language                            *string                   `json:"language,omitempty"`
	HideBatchSeparate                   *bool                     `json:"hide_batch_separate,omitempty"`
	CoverArtBackdrop                    *bool                     `json:"cover_art_backdrop,omitempty"`
	LyricsBlurInactive                  *bool                     `json:"lyrics_blur_inactive,omitempty"`
	LyricsAlignment                     *LyricsAlignment          `json:"lyrics_alignment,omitempty"`
	LyricsRomanizationEnabled           *bool                     `json:"lyrics_romanization_enabled,omitempty"`
	HideUpgradeAll                      *bool                     `json:"hide_upgrade_all,omitempty"`
	ModelVariant                        *model.ModelVariant       `json:"model_variant,omitempty"`
	LyricsFontStep                      *int8                     `json:"lyrics_font_step,omitempty"`
	ExecutionProvider                   *model.ExecutionProvider  `json:"execution_provider,omitempty"`
	EqEnabled                           *bool                     `json:"eq_enabled,omitempty"`
	EqGainsDB                           *[5]float32               `json:"eq_gains_db,omitempty"`
	CrossfadeEnabled                    *bool                     `json:"crossfade_enabled,omitempty"`
	CrossfadeDurationMS                 *uint32                   `json:"crossfade_duration_ms,omitempty"`
	OutputDeviceID                      *string                   `json:"output_device_id,omitempty"`
	LibrarySortMode                     *LibrarySortMode          `json:"library_sort_mode,omitempty"`
	ThemePreference                     *ThemePreference          `json:"theme_preference,omitempty"`
	UpdatePolicy                        *UpdatePolicy             `json:"update_policy,omitempty"`
	YoutubeSourceEnabled                *bool                     `json:"youtube_source_enabled,omitempty"`
	RemoteCacheBytesLimit               *uint64                   `json:"remote_cache_bytes_limit,omitempty"`
	PendingMirrorRestore                bool                      `json:"pending_mirror_restore,omitempty"`
	PendingMirrorRestoreActiveLibraryID *string                   `json:"pending_mirror_restore_active_library_id,omitempty"`
	WindowState                         *WindowState              `json:"window_state,omitempty"`
}

func boolv(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

func (c *AppConfig) EffectiveStemMode() model.StemMode {
	if c.StemMode == nil {
		return model.StemModeFour
	}
	return *c.StemMode
}
func (c *AppConfig) EffectiveModelVariant() model.ModelVariant {
	if c.ModelVariant == nil {
		return model.ModelVariantHtdemucs
	}
	return *c.ModelVariant
}
func (c *AppConfig) EffectiveLyricsFontStep() int8 {
	if c.LyricsFontStep == nil {
		return 0
	}
	return min(2, max(-2, *c.LyricsFontStep))
}
func (c *AppConfig) EffectiveEqEnabled() bool            { return boolv(c.EqEnabled, false) }
func (c *AppConfig) EffectiveYoutubeSourceEnabled() bool { return boolv(c.YoutubeSourceEnabled, false) }
func (c *AppConfig) EffectiveHideBatchSeparate() bool    { return boolv(c.HideBatchSeparate, false) }
func (c *AppConfig) EffectiveCoverArtBackdrop() bool     { return boolv(c.CoverArtBackdrop, true) }
func (c *AppConfig) EffectiveLyricsBlurInactive() bool   { return boolv(c.LyricsBlurInactive, false) }
func (c *AppConfig) EffectiveLyricsRomanizationEnabled() bool {
	return boolv(c.LyricsRomanizationEnabled, false)
}
func (c *AppConfig) EffectiveHideUpgradeAll() bool { return boolv(c.HideUpgradeAll, false) }
func (c *AppConfig) EffectiveLyricsAlignment() LyricsAlignment {
	if c.LyricsAlignment == nil {
		return LyricsAlignmentCenter
	}
	return *c.LyricsAlignment
}
func (c *AppConfig) EffectiveEqGainsDB() [5]float32 {
	var gains [5]float32
	if c.EqGainsDB != nil {
		gains = *c.EqGainsDB
	}
	for i, gain := range gains {
		if math.IsNaN(float64(gain)) || math.IsInf(float64(gain), 0) {
			gain = 0
		}
		gains[i] = float32(math.Max(-12, math.Min(12, float64(gain))))
	}
	return gains
}
func (c *AppConfig) EffectiveCrossfadeEnabled() bool { return boolv(c.CrossfadeEnabled, false) }
func (c *AppConfig) EffectiveCrossfadeDurationMS() uint32 {
	if c.CrossfadeDurationMS == nil {
		return 3000
	}
	return min(uint32(10000), max(uint32(500), *c.CrossfadeDurationMS))
}
func (c *AppConfig) EffectiveLibrarySortMode() LibrarySortMode {
	if c.LibrarySortMode == nil {
		return LibrarySortRecentlyImported
	}
	return *c.LibrarySortMode
}
func (c *AppConfig) EffectiveThemePreference() ThemePreference {
	if c.ThemePreference == nil {
		return ThemeDark
	}
	return *c.ThemePreference
}
func (c *AppConfig) EffectiveUpdatePolicy() UpdatePolicy {
	if c.UpdatePolicy == nil {
		return UpdateNotify
	}
	return *c.UpdatePolicy
}
func (c *AppConfig) EffectiveRemoteCacheBytesLimit() uint64 {
	if c.RemoteCacheBytesLimit == nil {
		return DefaultRemoteCacheBytesLimit
	}
	return *c.RemoteCacheBytesLimit
}

func DefaultExecutionProvider() model.ExecutionProvider {
	if runtime.GOOS == "windows" || (runtime.GOOS == "darwin" && runtime.GOARCH == "arm64") {
		return model.ExecutionProviderWebGPU
	}
	return model.ExecutionProviderCPU
}

func AvailableExecutionProviders() []model.ExecutionProvider {
	if runtime.GOOS == "windows" || (runtime.GOOS == "darwin" && runtime.GOARCH == "arm64") {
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
	fn(&m.cfg)
	return saveLocked(m.dir, &m.cfg)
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
	if err := writeAtomically(filepath.Join(dir, ConfigFilename), append(data, '\n')); err != nil {
		return err
	}
	*cfg = copy
	return nil
}

func writeAtomically(path string, contents []byte) error {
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
	sum := sha256Hex(path)
	return "library-" + sum
}

func sha256Hex(value string) string {
	// small indirection keeps LibraryIDForPath beside config migration logic
	h := sha256Sum([]byte(value))
	return fmt.Sprintf("%x", h)
}

func sha256Sum(b []byte) [32]byte {
	return sha256.Sum256(b)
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

func CacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "OpenKara"), nil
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
