package windows

import (
	"context"
	"fmt"
	"sync"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func windowsToolbarSVG(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`))
}

var (
	airPlayClassicSVG = windowsToolbarSVG(`<path d="M4.6 15.6a7.4 7.4 0 0 1 14.8 0"/><path d="M6.7 15.6a5.3 5.3 0 0 1 10.6 0"/><path d="M8.8 15.6a3.2 3.2 0 0 1 6.4 0"/><path fill="currentColor" stroke="none" d="M12 10.7 5.4 20h13.2Z"/>`)
	monitorToolbarSVG = windowsToolbarSVG(`<rect width="20" height="14" x="2" y="3" rx="2"/><path d="M8 21h8"/><path d="M12 17v4"/>`)
)

var airPlayNativeOverride struct {
	sync.RWMutex
	factory func() ui.PlatformView
}

// SetAirPlayNativeViewFactory installs the native AVRoutePickerView-backed
// platform view when a native module provides one. It is optional; nil keeps
// the cross-platform status/toggle button fully functional.
func SetAirPlayNativeViewFactory(factory func() ui.PlatformView) {
	airPlayNativeOverride.Lock()
	airPlayNativeOverride.factory = factory
	airPlayNativeOverride.Unlock()
}

func airPlayNativeView() ui.PlatformView {
	airPlayNativeOverride.RLock()
	factory := airPlayNativeOverride.factory
	airPlayNativeOverride.RUnlock()
	if factory != nil {
		return factory()
	}
	return platformAirPlayNativeView()
}

func airPlayLabel(state model.AirPlayState) string {
	if state.Active {
		return firstNonEmpty(stringOrNil(state.RouteName, ""), "AirPlay on")
	}
	return whenElse(func() bool { return state.Phase == model.AirPlayPhaseFailed }, "AirPlay failed", "AirPlay")
}

// AirPlayButton exposes route status and toggles lyrics audience output. The
// tiny native-view slot is the non-CGO hook for a macOS route picker; when the
// hook is absent it occupies no meaningful space.
func AirPlayButton(store *uistate.AppStore) ui.Element {
	theme := uikit.DarkTheme()
	active := func() bool { return store.AirPlayState.Get().Active }
	button := ui.ButtonBase().Label("Toggle AirPlay audience output").Tooltip(func() string { return airPlayLabel(store.AirPlayState.Get()) }).Style(
		toolbarButtonStyle(theme, active, style.TextColor(theme.Accent)),
	).OnClick(func() {
		if store.Services == nil || store.Services.AirPlay == nil {
			store.ReportError("AirPlay", fmt.Errorf("AirPlay service is unavailable"))
			return
		}
		active := store.AirPlayState.Peek().Active
		mode := whenElse(func() bool { return active }, model.AirPlayAudienceIdle, model.AirPlayAudienceLyrics)
		monitorID := nonEmptyPtr(store.ActiveMonitorID.Peek())
		runValue(store, "Set AirPlay audience mode", func(ctx context.Context) (model.AirPlayState, error) {
			return store.Services.AirPlay.SetMode(ctx, mode, monitorID)
		}, store.AirPlayState.Set)
	})
	button.Children(func() {
		if native := airPlayNativeView(); native != nil {
			ui.NativeView(native).Style(style.Width(1), style.Height(1), style.Opacity(0.01))
		}
		ui.Dynamic(func() {
			color := whenElse(func() bool { return store.AirPlayState.Get().Active }, theme.Accent, theme.TextDim)
			sfsymbols.Symbol("airplayaudio").Size(16).Color(color).Fallback(airPlayClassicSVG)
		})
	})
	return button
}
