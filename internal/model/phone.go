package model

type PhoneRemoteStatus struct {
	GuestActive      bool     `json:"-"`
	GuestVisible     bool     `json:"-"`
	GuestFullControl bool     `json:"-"`
	SeparateRequests bool     `json:"separate_requests"`
	GuestUnavailable bool     `json:"-"`
	GuestURL         string   `json:"-"`
	GuestCode        string   `json:"-"`
	Enabled          bool     `json:"enabled"`
	URLs             []string `json:"urls"`
	Clients          int      `json:"clients"`
	MicActive        bool     `json:"mic_active"`
}
