package model

type MicrophonePermission string

const (
	MicrophonePermissionUnknown       MicrophonePermission = "unknown"
	MicrophonePermissionNotDetermined MicrophonePermission = "not_determined"
	MicrophonePermissionDenied        MicrophonePermission = "denied"
	MicrophonePermissionGranted       MicrophonePermission = "granted"
	MicrophonePermissionNotRequired   MicrophonePermission = "not_required"
)

type MicrophoneDevice struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Default bool   `json:"default"`
}

// MicrophonePhone is one singing phone. Level is on top of the shared gain.
type MicrophonePhone struct {
	Slot  int     `json:"slot"`
	Name  string  `json:"name"`
	Level float32 `json:"level"`
}

type MicrophoneState struct {
	Supported         bool                 `json:"supported"`
	Permission        MicrophonePermission `json:"permission"`
	Enabled           bool                 `json:"enabled"`
	Running           bool                 `json:"running"`
	DeviceID          string               `json:"device_id"`
	DeviceName        string               `json:"device_name"`
	Devices           []MicrophoneDevice   `json:"devices"`
	Gain              float32              `json:"gain"`
	Reverb            float32              `json:"reverb"`
	PopFilter         bool                 `json:"pop_filter"`
	Exclusive         bool                 `json:"exclusive"`
	ExclusiveFallback bool                 `json:"exclusive_fallback,omitempty"`
	Phones            []MicrophonePhone    `json:"phones,omitempty"`
	Error             ErrorCode            `json:"error,omitempty"`
}
