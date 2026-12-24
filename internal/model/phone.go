package model

// GuestMicrophone is how guest phones may become the microphone.
type GuestMicrophone string

const (
	GuestMicrophoneOff   GuestMicrophone = "off"
	GuestMicrophoneAsk   GuestMicrophone = "ask"
	GuestMicrophoneAllow GuestMicrophone = "allow"
)

// Where guests may request songs from, besides the ids of online sources.
const (
	GuestSourceLibrary = "library"
	GuestSourceYouTube = "youtube"
)

// GuestMicRequest is a guest asking the host to use the microphone.
type GuestMicRequest struct {
	ID, Name string
}

type PhoneRemoteStatus struct {
	GuestActive      bool              `json:"-"`
	GuestVisible     bool              `json:"-"`
	GuestFullControl bool              `json:"-"`
	GuestSources     []string          `json:"-"`
	GuestMicrophone  GuestMicrophone   `json:"-"`
	MicRequests      []GuestMicRequest `json:"-"`
	SeparateRequests bool              `json:"separate_requests"`
	GuestUnavailable bool              `json:"-"`
	GuestURL         string            `json:"-"`
	GuestCode        string            `json:"-"`
	Enabled          bool              `json:"enabled"`
	URLs             []string          `json:"urls"`
	Clients          int               `json:"clients"`
	MicActive        bool              `json:"mic_active"`
}
