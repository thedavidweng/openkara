//go:build linux && (android || (!amd64 && !arm64))

package audio

import "github.com/thedavidweng/openkara/internal/model"

func micCaptureSupported() bool { return false }

func listMicInputDevices() []model.MicrophoneDevice { return nil }

func openMicInput(deviceID string, exclusive bool, push func([]float32)) (micInputHandle, int, string, error) {
	return nil, 0, "", errMicUnsupported
}

func openMicOutput(render func([]float32), _ bool) (micOutputHandle, error) {
	return nil, errMicUnsupported
}
