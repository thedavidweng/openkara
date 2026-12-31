//go:build !js

package apple

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	amcore "github.com/SyngUp/amcore-hiro-go"
	"github.com/SyngUp/amcore-hiro-go/amsdk"

	"github.com/thedavidweng/openkara/internal/credentials"
)

// Options configure the native Apple account provider. StateDir persists the
// sealed account sessions; CacheDir holds key, manifest and media caches.
type Options struct {
	StateDir    string
	CacheDir    string
	Credentials credentials.Store
	HTTPClient  *http.Client
	MusicKit    MusicKitBridge
}

// Provider owns the native Apple account manager and implements the "apple"
// native media backend. Accounts sign in with their Apple ID and password
// through the manager; credentials and provisioning state never leave the
// sealed state directory.
type Provider struct {
	client   *amsdk.Client
	creds    credentials.Store
	musicKit MusicKitBridge
	cacheDir string

	mu              sync.Mutex
	closed          bool
	cloudCache      map[string]cloudLibraryCacheEntry
	cloudGen        map[string]uint64
	cloudSaveTimers map[string]*time.Timer
	cloudDirty      map[string]bool
	cloudSaveMu     sync.Mutex
	cloudSaveWG     sync.WaitGroup
	daapSessions    map[string]cachedDAAPSession
	flights         map[string]*inFlightCall
	mkSession       *MusicKitSession
}

// New opens the account manager, loading any stored accounts. It never starts
// a login or contacts Apple by itself.
func New(opts Options) (*Provider, error) {
	if opts.StateDir == "" {
		return nil, errors.New("apple: state directory is required")
	}
	managerOpts := amcore.ManagerOptions{
		HTTPClient:   opts.HTTPClient,
		StorageCodec: newKeychainCodec(opts.Credentials),
	}
	if opts.CacheDir != "" {
		managerOpts.KeyCacheDir = opts.CacheDir + "-keys"
	}
	client, err := amsdk.Open(amsdk.Config{
		StateDir:       opts.StateDir,
		CacheDir:       opts.CacheDir,
		ManagerOptions: managerOpts,
	})
	if err != nil {
		return nil, fmt.Errorf("apple: open account manager: %w", err)
	}
	p := &Provider{
		client:          client,
		creds:           opts.Credentials,
		musicKit:        opts.MusicKit,
		cacheDir:        opts.CacheDir,
		cloudCache:      map[string]cloudLibraryCacheEntry{},
		cloudGen:        map[string]uint64{},
		cloudSaveTimers: map[string]*time.Timer{},
		cloudDirty:      map[string]bool{},
		daapSessions:    map[string]cachedDAAPSession{},
		flights:         map[string]*inFlightCall{},
	}
	p.loadStoredMusicKitSession()
	return p, nil
}

// Close shuts down sessions and the account manager.
func (p *Provider) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()
	p.flushCloudCaches()
	return p.client.Close()
}

func (p *Provider) checkOpen() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("apple: provider closed")
	}
	return nil
}

// Name is the native media backend name.
func (p *Provider) Name() string { return BackendName }

func accountOf(info amcore.AccountInfo) Account {
	return Account{
		ID:      info.ID,
		Name:    info.Name,
		Region:  info.Region,
		DSID:    info.DSID,
		Ready:   info.Ready,
		Locked:  info.Locked,
		Default: info.Default,
	}
}

// Accounts lists the stored accounts in their manager order.
func (p *Provider) Accounts() []Account {
	if err := p.checkOpen(); err != nil {
		return nil
	}
	infos := p.client.Manager().Accounts()
	accounts := make([]Account, 0, len(infos))
	for _, info := range infos {
		accounts = append(accounts, accountOf(info))
	}
	return accounts
}

// defaultAccountID is the account media resolution uses when a request does
// not name one: the manager's default, or the only account.
func (p *Provider) defaultAccountID() string {
	for _, account := range p.Accounts() {
		if account.Default {
			return account.ID
		}
	}
	return ""
}

// RemoveAccount signs the account out and deletes its stored session.
func (p *Provider) RemoveAccount(selector string) error {
	if err := p.checkOpen(); err != nil {
		return err
	}
	resolvedID := selector
	if _, info, err := p.client.Manager().Account(selector); err == nil && info.ID != "" {
		resolvedID = info.ID
	}
	err := p.client.Manager().RemoveAccount(selector)
	if err == nil {
		p.clearCloudCache(resolvedID)
		if selector != resolvedID {
			p.clearCloudCache(selector)
		}
	}
	return err
}

// SetDefaultAccount chooses the account media resolution falls back to.
func (p *Provider) SetDefaultAccount(selector string) error {
	if err := p.checkOpen(); err != nil {
		return err
	}
	return p.client.Manager().SetDefault(selector)
}

// StartLogin authenticates an Apple ID with its password. It blocks on the
// network and device provisioning; callers run it off the UI goroutine. The
// password is handed to the account manager and never stored by OpenKara.
func (p *Provider) StartLogin(ctx context.Context, username, password string) (LoginResult, error) {
	if err := p.checkOpen(); err != nil {
		return LoginResult{}, err
	}
	result, err := p.client.Manager().StartLogin(ctx, username, password)
	if err != nil {
		return LoginResult{}, err
	}
	return loginResultOf(result), nil
}

// SubmitTwoFactor continues a login Apple challenged with a verification code.
func (p *Provider) SubmitTwoFactor(ctx context.Context, loginID, code string) (LoginResult, error) {
	if err := p.checkOpen(); err != nil {
		return LoginResult{}, err
	}
	result, err := p.client.Manager().SubmitTwoFactor(ctx, loginID, code)
	if err != nil {
		return LoginResult{}, err
	}
	return loginResultOf(result), nil
}

// CancelLogin abandons a pending login challenge.
func (p *Provider) CancelLogin(loginID string) {
	p.client.Manager().CancelLogin(loginID)
}

func loginResultOf(result amcore.LoginResult) LoginResult {
	out := LoginResult{Status: result.Status, LoginID: result.LoginID}
	if result.Account != nil {
		account := accountOf(*result.Account)
		out.Account = &account
	}
	return out
}

// SubscriptionStatus asks Apple for the account's Apple Music membership
// state. The result distinguishes active, expired, inactive and unknown.
func (p *Provider) SubscriptionStatus(ctx context.Context, selector string) (Subscription, error) {
	if err := p.checkOpen(); err != nil {
		return Subscription{}, err
	}
	status, err := p.client.Manager().SubscriptionStatus(ctx, selector)
	if err != nil {
		return Subscription{}, err
	}
	return Subscription{
		Active:    status.Active,
		State:     status.State,
		ExpiresAt: status.ExpiresAt,
		IsFamily:  status.IsFamily,
		Reason:    status.Reason,
	}, nil
}

// MediaUserToken mints or refreshes the account's media-user-token. The token
// authorizes Apple Music Web API metadata calls; it cannot decrypt media and
// is safe to hand to the plugin sandbox.
func (p *Provider) MediaUserToken(ctx context.Context, selector string) (MediaToken, error) {
	if err := p.checkOpen(); err != nil {
		return MediaToken{}, err
	}
	token, err := p.client.Manager().MediaUserToken(ctx, selector, false)
	if err != nil {
		return MediaToken{}, err
	}
	return MediaToken{
		Token:       token.MusicToken,
		Region:      token.Region,
		AccountID:   token.AccountID,
		AccountName: token.AccountName,
	}, nil
}
