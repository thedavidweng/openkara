package model

type PhoneRemoteStatus struct {
	Enabled   bool     `json:"enabled"`
	URLs      []string `json:"urls"`
	Clients   int      `json:"clients"`
	MicActive bool     `json:"mic_active"`
}
