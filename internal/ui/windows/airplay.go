package windows

import (
	"context"
	"fmt"
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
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
	button := uikit.Button(theme, func() string { return airPlayLabel(store.AirPlayState.Get()) }, uikit.ButtonOptions{
		Variant:   uikit.ButtonSecondary,
		Size:      uikit.ButtonSmall,
		Icon:      uikit.IconAirPlay,
		Tooltip:   "Toggle AirPlay audience output",
		AriaLabel: "Toggle AirPlay audience output",
		OnClick: func() {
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
		},
	})
	button.Children(func() {
		if native := airPlayNativeView(); native != nil {
			ui.NativeView(native).Style(style.Width(1), style.Height(1), style.Opacity(0.01))
		}
	})
	return button
}
