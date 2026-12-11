package audio

import "errors"

var (
	errMicUnsupported          = errors.New("microphone capture is not supported on this platform")
	errMicExclusiveUnavailable = errors.New("exclusive mode is unavailable on this audio device")
)
