//go:build darwin

package windows

import "github.com/egoist/mygo/ui"

// platformAirPlayNativeView is the macOS hook point. A native module can
// install AVRoutePickerView through SetAirPlayNativeViewFactory without cgo.
func platformAirPlayNativeView() ui.PlatformView { return nil }
