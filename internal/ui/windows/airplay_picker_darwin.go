package windows

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/airplay"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

// attachAirPlayRoutePicker keeps AVRoutePickerView exactly over the drawn
// button. The native view is the button's real click target, as on main.
func attachAirPlayRoutePicker(button ui.Element, store *appstate.Store, win *mygo.Window) {
	if win == nil || store.Services == nil || store.Services.AirPlay == nil {
		return
	}
	service := store.Services.AirPlay
	handle := win.NativeHandle()
	sync := func() {
		bounds := button.Bounds()
		mounted := bounds.W > 0.5 && bounds.H > 0.5
		service.SyncRoutePicker(handle, airplay.PickerFrame{
			X: float64(bounds.X), Y: float64(bounds.Y), W: float64(bounds.W), H: float64(bounds.H),
		}, mounted)
	}
	ui.Effect(func() {
		_ = ui.Current().Size().Get()
		sync()
	})
	ui.OnFrame(func(ui.Frame) bool {
		sync()
		bounds := button.Bounds()
		return bounds.W <= 0.5 || bounds.H <= 0.5
	})
	ui.OnCleanup(func() { service.SyncRoutePicker(handle, airplay.PickerFrame{}, false) })
}
