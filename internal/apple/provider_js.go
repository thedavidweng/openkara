//go:build js

package apple

import (
	"context"

	"github.com/thedavidweng/openkara/internal/nativemedia"
)

// Options are accepted for parity with the native build.
type Options struct {
	StateDir    string
	CacheDir    string
	Credentials any
	HTTPClient  any
}

// Provider is the browser-build stub: the native Apple backend needs account
// provisioning and media decryption that the browser sandbox does not carry.
type Provider struct{}

// New reports the backend as unsupported in browser builds.
func New(Options) (*Provider, error) { return nil, ErrUnsupported }

func (p *Provider) Close() error                   { return nil }
func (p *Provider) Name() string                   { return BackendName }
func (p *Provider) Accounts() []Account            { return nil }
func (p *Provider) RemoveAccount(string) error     { return ErrUnsupported }
func (p *Provider) SetDefaultAccount(string) error { return ErrUnsupported }
func (p *Provider) CancelLogin(string)             {}
func (p *Provider) StartLogin(context.Context, string, string) (LoginResult, error) {
	return LoginResult{}, ErrUnsupported
}
func (p *Provider) SubmitTwoFactor(context.Context, string, string) (LoginResult, error) {
	return LoginResult{}, ErrUnsupported
}
func (p *Provider) SubscriptionStatus(context.Context, string) (Subscription, error) {
	return Subscription{}, ErrUnsupported
}
func (p *Provider) MediaUserToken(context.Context, string) (MediaToken, error) {
	return MediaToken{}, ErrUnsupported
}
func (p *Provider) CloudLibraryTracks(context.Context, string, bool) ([]CloudTrack, error) {
	return nil, ErrUnsupported
}
func (p *Provider) CloudLibraryPlaylists(context.Context, string, bool) ([]CloudPlaylist, error) {
	return nil, ErrUnsupported
}
func (p *Provider) CloudPlaylistTrackIDs(context.Context, string, uint32) ([]uint32, error) {
	return nil, ErrUnsupported
}
func (p *Provider) OpenCloudTrack(context.Context, string, uint32, string) (nativemedia.Object, error) {
	return nil, ErrUnsupported
}

// MusicKitStatus represents the macOS MusicKit authorization state.
type MusicKitStatus string

const (
	MusicKitNotDetermined MusicKitStatus = "not_determined"
	MusicKitDenied        MusicKitStatus = "denied"
	MusicKitRestricted    MusicKitStatus = "restricted"
	MusicKitAuthorized    MusicKitStatus = "authorized"
	MusicKitUnsupported   MusicKitStatus = "unsupported"
)

// MusicKitSession is accepted for parity with native builds.
type MusicKitSession struct {
	Status          MusicKitStatus `json:"status"`
	DeveloperToken  string         `json:"developer_token,omitempty"`
	UserToken       string         `json:"user_token,omitempty"`
	Storefront      string         `json:"storefront,omitempty"`
	CanPlayCatalog  bool           `json:"can_play_catalog,omitempty"`
	HasCloudLibrary bool           `json:"has_cloud_library,omitempty"`
}

func (p *Provider) MusicKitAvailable() bool           { return false }
func (p *Provider) MusicKitStatus() MusicKitStatus    { return MusicKitUnsupported }
func (p *Provider) MusicKitSession() *MusicKitSession { return nil }
func (p *Provider) AuthorizeMusicKit(context.Context) (*MusicKitSession, error) {
	return nil, ErrUnsupported
}
func (p *Provider) RefreshMusicKit(context.Context, bool) (*MusicKitSession, error) {
	return nil, ErrUnsupported
}
func (p *Provider) DisconnectMusicKit() error { return ErrUnsupported }
func (p *Provider) MusicKitToken(context.Context) (*MediaToken, error) {
	return nil, nil
}
func (p *Provider) Open(context.Context, nativemedia.OpenRequest) (nativemedia.Object, error) {
	return nil, ErrUnsupported
}
