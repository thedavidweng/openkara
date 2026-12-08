package airplay

import (
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

type RoutePickerBounds struct {
	LeftPX   float64 `json:"leftPx"`
	TopPX    float64 `json:"topPx"`
	WidthPX  float64 `json:"widthPx"`
	HeightPX float64 `json:"heightPx"`
}

type RoutePickerConfig struct {
	StreamRoot  string             `json:"streamRoot"`
	PlaylistURL string             `json:"playlistUrl"`
	Bounds      *RoutePickerBounds `json:"bounds,omitempty"`
}

type BridgeWordToken struct {
	TimeMS uint64  `json:"timeMs"`
	Text   string  `json:"text"`
	Roman  *string `json:"roman,omitempty"`
}

type BridgeLyricLine struct {
	TimeMS uint64            `json:"timeMs"`
	Text   string            `json:"text"`
	Words  []BridgeWordToken `json:"words,omitempty"`
}

type AudienceSceneConfig struct {
	LyricsSongID     *string                        `json:"lyricsSongId"`
	Lines            []BridgeLyricLine              `json:"lines"`
	Messages         model.AirPlayAudienceMessages  `json:"messages"`
	Viewport         model.AirPlayViewport          `json:"viewport"`
	PresentationSpec model.AudiencePresentationSpec `json:"presentationSpec"`
}

type AudienceRuntime struct {
	Mode                   model.AirPlayAudienceMode `json:"mode"`
	SongID                 *string                   `json:"songId"`
	IsPlaying              bool                      `json:"isPlaying"`
	PositionMS             uint64                    `json:"positionMs"`
	AdjustedMS             int64                     `json:"adjustedMs"`
	IsPlainText            bool                      `json:"isPlainText"`
	LyricsMatchCurrentSong bool                      `json:"lyricsMatchCurrentSong"`
	ActiveLineIndex        int                       `json:"activeLineIndex"`
	IsLoading              bool                      `json:"isLoading"`
	StreamGeneration       uint64                    `json:"streamGeneration"`
	PlainTextPage          model.PlainTextPageState  `json:"plainTextPage"`
}

// NativeBridge is the platform integration seam. The Go service is fully
// functional without CGO; production native code can replace this bridge and
// tests can substitute a fake without build tags beyond the two small files in
// this package.
type NativeBridge interface {
	SyncRoutePicker(config RoutePickerConfig) error
	SyncAudienceConfig(config AudienceSceneConfig) error
	SyncAudienceRuntime(runtime AudienceRuntime, cdgRGBA []byte) error
	ShowAudienceWindow(monitorID *string) error
	CloseAudienceWindow() error
	ListMonitors() []model.MonitorInfo
	StepPlainTextPage(direction int) bool
	SupportsPlainTextPaging() bool
}

type noopNativeBridge struct{}

func (noopNativeBridge) SyncRoutePicker(RoutePickerConfig) error           { return nil }
func (noopNativeBridge) SyncAudienceConfig(AudienceSceneConfig) error      { return nil }
func (noopNativeBridge) SyncAudienceRuntime(AudienceRuntime, []byte) error { return nil }
func (noopNativeBridge) ShowAudienceWindow(*string) error                  { return nil }
func (noopNativeBridge) CloseAudienceWindow() error                        { return nil }
func (noopNativeBridge) StepPlainTextPage(int) bool                        { return true }
func (noopNativeBridge) SupportsPlainTextPaging() bool                     { return true }
func (noopNativeBridge) ListMonitors() []model.MonitorInfo {
	return []model.MonitorInfo{{
		ID: "primary", Label: "Primary Display", Index: 0,
		Width: 1920, Height: 1080, ScaleFactor: 1, Primary: true, Internal: true,
	}}
}

var nativeBridgeState = struct {
	sync.RWMutex
	bridge NativeBridge
}{bridge: platformBridge()}

func activeNativeBridge() NativeBridge {
	nativeBridgeState.RLock()
	defer nativeBridgeState.RUnlock()
	return nativeBridgeState.bridge
}

// RegisterNativeBridge installs a platform implementation. Passing nil restores
// the pure-Go no-op bridge. It is intentionally small and dependency-free so
// tests and cross-compilation never require CGO.
func RegisterNativeBridge(bridge NativeBridge) {
	nativeBridgeState.Lock()
	defer nativeBridgeState.Unlock()
	if bridge == nil {
		bridge = platformBridge()
	}
	nativeBridgeState.bridge = bridge
}
