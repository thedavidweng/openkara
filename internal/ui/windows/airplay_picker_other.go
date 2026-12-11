//go:build !darwin

package windows

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func attachAirPlayRoutePicker(ui.Element, *appstate.Store, *mygo.Window) {}
