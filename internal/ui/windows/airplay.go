package windows

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"sync"
)

var airPlayClassicSVG = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M4.6 15.6a7.4 7.4 0 0 1 14.8 0"/><path d="M6.7 15.6a5.3 5.3 0 0 1 10.6 0"/><path d="M8.8 15.6a3.2 3.2 0 0 1 6.4 0"/><path fill="currentColor" stroke="none" d="M12 10.7 5.4 20h13.2Z"/></svg>`))

var airPlayNativeOverride struct {
	sync.RWMutex
	factory func() ui.PlatformView
}

// SetAirPlayNativeViewFactory installs an optional native route-picker view.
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
	return nil
}
func airPlayLabel(state model.AirPlayState) string {
	if state.Active {
		return firstNonEmpty(stringOrNil(state.RouteName, ""), "AirPlay on")
	}
	if state.Phase == model.AirPlayPhaseFailed {
		return "AirPlay failed"
	}
	return "AirPlay"
}

// AirPlayButton exposes route status and toggles lyrics audience output.
func AirPlayButton(store *appstate.Store) ui.Element {
	theme := uikit.DarkTheme()
	active := func() bool { return store.AirPlayState.Get().Active }
	button := ui.ButtonBase().Label("Toggle AirPlay audience output").Tooltip(func() string { return airPlayLabel(store.AirPlayState.Get()) }).Style(style.Width(28), style.MinWidth(28), style.Height(28), style.MinHeight(28), style.Padding(0), style.Radius(9.75), style.BorderWidth(0), style.Background(style.Transparent), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Cursor(style.CursorPointer), style.When(active, style.TextColor(theme.Accent)), style.When(func() bool { return !active() }, style.TextColor(theme.TextDim), style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)), style.Pressed(style.Background(theme.GhostHover), style.TextColor(theme.Text)))).OnClick(func() {
		if store.Services == nil || store.Services.AirPlay == nil {
			store.ReportError("AirPlay", fmt.Errorf("AirPlay service is unavailable"))
			return
		}
		mode := model.AirPlayAudienceLyrics
		if store.AirPlayState.Peek().Active {
			mode = model.AirPlayAudienceIdle
		}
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
			color := theme.TextDim
			if store.AirPlayState.Get().Active {
				color = theme.Accent
			}
			sfsymbols.Symbol("airplayaudio").Size(16).Color(color).Fallback(airPlayClassicSVG)
		})
	})
	return button
}
