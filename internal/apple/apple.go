// Package apple integrates native Apple Music accounts into OpenKara: Apple ID
// sign-in with two-factor verification, multi-account session storage, and the
// "apple" native media backend that decrypts member audio for playback and
// import. The native implementation is built only on non-browser platforms;
// the browser build carries a stub that reports the backend as unsupported.
package apple

import (
	"errors"
	"time"
)

// BackendName is the native media backend plugins reference as
// "native_media:apple" and media refs resolve through.
const BackendName = "apple"

// ErrUnsupported reports that the native Apple backend is not part of this build.
var ErrUnsupported = errors.New("apple: native backend unsupported on this platform")

// Account is one stored Apple Music account as the UI presents it.
type Account struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Region  string `json:"region"`
	DSID    string `json:"dsid,omitempty"`
	Ready   bool   `json:"ready"`
	Locked  bool   `json:"locked,omitempty"`
	Default bool   `json:"default,omitempty"`
}

// LoginResult is the outcome of one sign-in step: either the account is
// signed in, or Apple asks for a two-factor code to submit with the LoginID.
type LoginResult struct {
	Status  string   `json:"status"` // "logged_in" or "needs_2fa"
	LoginID string   `json:"login_id,omitempty"`
	Account *Account `json:"account,omitempty"`
}

// Subscription is the Apple Music membership state of one account.
type Subscription struct {
	Active    *bool      `json:"active"`
	State     string     `json:"state"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	IsFamily  bool       `json:"is_family,omitempty"`
	Reason    string     `json:"reason,omitempty"`
}

// MediaToken is a media-user-token derived from a native account, usable by
// the Apple Music plugin for catalog, library and lyrics API calls. It never
// exposes native session credentials.
type MediaToken struct {
	Token          string `json:"token"`
	DeveloperToken string `json:"developer_token,omitempty"`
	Region         string `json:"region"`
	AccountID      string `json:"account_id"`
	AccountName    string `json:"account_name"`
}

// CloudTrack is one song from an account's iTunes / iCloud Music Library
// (MZDaap), available even when the account has no Apple Music subscription.
type CloudTrack struct {
	AccountID   string `json:"account_id"`
	AccountName string `json:"account_name"`
	Region      string `json:"region"`
	CloudID     uint32 `json:"cloud_id"`
	UniversalID string `json:"universal_id,omitempty"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	Year        uint16 `json:"year,omitempty"`
	DurationMS  uint32 `json:"duration_ms,omitempty"`
	FileSize    uint32 `json:"file_size,omitempty"`
	Format      string `json:"format,omitempty"`
	BitRateKbps uint16 `json:"bitrate_kbps,omitempty"`
	MatchStatus uint8  `json:"match_status,omitempty"`
	Available   uint8  `json:"available,omitempty"`
}

// CloudPlaylist is one user or smart playlist from an account's iTunes /
// iCloud Music Library (MZDaap containers).
type CloudPlaylist struct {
	AccountID   string `json:"account_id"`
	AccountName string `json:"account_name"`
	ContainerID uint32 `json:"container_id"`
	Name        string `json:"name"`
	TrackCount  uint32 `json:"track_count"`
	Smart       bool   `json:"smart,omitempty"`
	SpecialKind uint8  `json:"special_kind,omitempty"`
}
