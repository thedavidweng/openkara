//go:build !darwin

package windows

import "github.com/egoist/mygo/ui"

func platformAirPlayNativeView() ui.PlatformView { return nil }
