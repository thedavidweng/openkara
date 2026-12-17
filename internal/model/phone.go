package model

type PhoneRemoteStatus struct {
	GuestFullControl bool     `json:"-"`
	GuestUnavailable bool     `json:"-"`
	GuestURL         string   `json:"-"`
	Enabled          bool     `json:"enabled"`
	URLs             []string `json:"urls"`
	Clients          int      `json:"clients"`
	MicActive        bool     `json:"mic_active"`
}
