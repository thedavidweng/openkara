//go:build darwin

package airplay

import (
	"encoding/json"
	"fmt"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Darwin keeps the default bridge pure Go. If the packaged native helper is
// present, LoadNativeBridgeLibrary binds its exported symbols through purego;
// no CGO toolchain or import is required at compile time.
type darwinBridge struct {
	noopNativeBridge
}

func platformBridge() NativeBridge { return darwinBridge{} }

func (bridge darwinBridge) SyncAudienceRuntime(runtime AudienceRuntime, cdgRGBA []byte) error {
	scene, err := json.Marshal(runtime)
	if err != nil {
		return err
	}
	if callDarwinAudienceRuntime(scene, cdgRGBA) {
		return nil
	}
	return bridge.noopNativeBridge.SyncAudienceRuntime(runtime, cdgRGBA)
}

var darwinSyncAudienceRuntime func(sceneJSON unsafe.Pointer, cdgRGBA unsafe.Pointer, cdgLen uintptr)

// LoadNativeBridgeLibrary is the purego hook point for the production macOS
// helper. The helper is optional: failure leaves the no-op bridge intact and is
// reported to the caller rather than making the package unusable in tests.
func LoadNativeBridgeLibrary(path string) error {
	handle, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return fmt.Errorf("load airplay native bridge: %w", err)
	}
	purego.RegisterLibFunc(&darwinSyncAudienceRuntime, handle, "ok_airplay_sync_audience_runtime")
	return nil
}

func callDarwinAudienceRuntime(sceneJSON []byte, cdgRGBA []byte) bool {
	if darwinSyncAudienceRuntime == nil {
		return false
	}
	scene := append(append([]byte(nil), sceneJSON...), 0)
	var scenePtr unsafe.Pointer
	if len(scene) > 0 {
		scenePtr = unsafe.Pointer(&scene[0])
	}
	var framePtr unsafe.Pointer
	if len(cdgRGBA) > 0 {
		framePtr = unsafe.Pointer(&cdgRGBA[0])
	}
	darwinSyncAudienceRuntime(scenePtr, framePtr, uintptr(len(cdgRGBA)))
	return true
}
