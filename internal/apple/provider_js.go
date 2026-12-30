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
func (p *Provider) OpenCloudTrack(context.Context, string, uint32, string) (nativemedia.Object, error) {
	return nil, ErrUnsupported
}
func (p *Provider) Open(context.Context, nativemedia.OpenRequest) (nativemedia.Object, error) {
	return nil, ErrUnsupported
}
