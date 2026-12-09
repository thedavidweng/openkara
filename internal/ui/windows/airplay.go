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
		if state.RouteName != nil && *state.RouteName != "" {
			return *state.RouteName
		}
		return "AirPlay on"
	}
	if state.Phase == model.AirPlayPhaseFailed {
		return "AirPlay failed"
	}
	return "AirPlay"
}

// AirPlayButton exposes route status and toggles lyrics audience output. The
// tiny native-view slot is the non-CGO hook for a macOS route picker; when the
// hook is absent it occupies no meaningful space.
func AirPlayButton(store *uistate.AppStore) ui.Element {
	theme := uikit.DarkTheme()
	button := ui.ButtonBase().Label("Toggle AirPlay audience output").Tooltip(func() string { return airPlayLabel(store.AirPlayState.Get()) }).Style(
		style.Width(28), style.MinWidth(28), style.Height(28), style.MinHeight(28),
		style.Padding(0), style.Gap(0), style.Radius(9.75), style.BorderWidth(0), style.Background(style.Transparent),
		style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Cursor(style.CursorPointer),
		style.Dynamic(func() style.Attr {
			if store.AirPlayState.Get().Active {
				return style.Of(style.TextColor(theme.Accent))
			}
			return style.Of(
				style.TextColor(theme.TextDim),
				style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
				style.Pressed(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
			)
		}),
	).OnClick(func() {
		if store.Services == nil || store.Services.AirPlay == nil {
			store.ReportError("AirPlay", fmt.Errorf("AirPlay service is unavailable"))
			return
		}
		active := store.AirPlayState.Peek().Active
		mode := model.AirPlayAudienceLyrics
		if active {
			mode = model.AirPlayAudienceIdle
		}
		var monitorID *string
		if selected := store.ActiveMonitorID.Peek(); selected != "" {
			monitorID = &selected
		}
		store.RunValue("Set AirPlay audience mode", func(ctx context.Context) (any, error) {
			return store.Services.AirPlay.SetMode(ctx, mode, monitorID)
		}, func(value any) {
			if state, ok := value.(model.AirPlayState); ok {
				store.AirPlayState.Set(state)
			}
		})
	})
	button.Children(func() {
		if native := airPlayNativeView(); native != nil {
			ui.NativeView(native).Style(style.Width(1), style.Height(1), style.Opacity(0.01))
		}
		ui.Dynamic(func() {
			color := theme.TextDim
			if store.AirPlayState.Get().Active {
				color = theme.Accent
			}
			sfsymbols.Symbol("airplayaudio").Size(16).Color(color).Fallback(airPlayClassicSVG)
		})
	})
	return button
}
