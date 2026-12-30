//go:build !js

package apple

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/credentials"
)

const (
	musicKitCredService = "openkara-apple-musickit"
	musicKitCredAccount = "default"
)

// MusicKitStatus represents the macOS MusicKit authorization state.
type MusicKitStatus string

const (
	MusicKitNotDetermined MusicKitStatus = "not_determined"
	MusicKitDenied        MusicKitStatus = "denied"
	MusicKitRestricted    MusicKitStatus = "restricted"
	MusicKitAuthorized    MusicKitStatus = "authorized"
	MusicKitUnsupported   MusicKitStatus = "unsupported"
)

// MusicKitSession stores tokens and capabilities granted through Apple's native
// macOS MusicKit authorization flow.
type MusicKitSession struct {
	Status          MusicKitStatus `json:"status"`
	DeveloperToken  string         `json:"developer_token,omitempty"`
	UserToken       string         `json:"user_token,omitempty"`
	Storefront      string         `json:"storefront,omitempty"`
	CanPlayCatalog  bool           `json:"can_play_catalog,omitempty"`
	HasCloudLibrary bool           `json:"has_cloud_library,omitempty"`
	AuthorizedAt    time.Time      `json:"authorized_at,omitempty"`
}

// MusicKitBridge abstracts the native macOS MusicKit dynamic library for testing.
type MusicKitBridge interface {
	Available() bool
	Status() MusicKitStatus
	Authorize(ignoreCache bool) (*MusicKitSession, error)
	Refresh(ignoreCache bool) (*MusicKitSession, error)
}

func (p *Provider) bridge() MusicKitBridge {
	p.mu.Lock()
	b := p.musicKit
	p.mu.Unlock()
	if b != nil {
		return b
	}
	return defaultMusicKitBridge()
}

// MusicKitAvailable reports whether this running bundle can invoke Apple's
// native macOS MusicKit authorization sheet.
func (p *Provider) MusicKitAvailable() bool {
	if p == nil {
		return false
	}
	return p.bridge().Available()
}

// MusicKitStatus returns the current macOS MusicKit authorization state.
func (p *Provider) MusicKitStatus() MusicKitStatus {
	if p == nil {
		return MusicKitUnsupported
	}
	b := p.bridge()
	if !b.Available() {
		return MusicKitUnsupported
	}
	return b.Status()
}

// MusicKitSession returns a copy of the stored native MusicKit session, if any.
func (p *Provider) MusicKitSession() *MusicKitSession {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.mkSession == nil {
		return nil
	}
	cp := *p.mkSession
	return &cp
}

func (p *Provider) loadStoredMusicKitSession() {
	if p.creds == nil {
		return
	}
	raw, err := p.creds.Get(musicKitCredService, musicKitCredAccount)
	if err != nil || strings.TrimSpace(raw) == "" {
		return
	}
	var saved MusicKitSession
	if err := json.Unmarshal([]byte(raw), &saved); err == nil && saved.UserToken != "" {
		p.mu.Lock()
		p.mkSession = &saved
		p.mu.Unlock()
	}
}

func (p *Provider) saveMusicKitSession(sess *MusicKitSession) error {
	p.mu.Lock()
	if sess == nil {
		p.mkSession = nil
	} else {
		cp := *sess
		p.mkSession = &cp
	}
	creds := p.creds
	p.mu.Unlock()

	if creds == nil {
		return nil
	}
	if sess == nil {
		err := creds.Delete(musicKitCredService, musicKitCredAccount)
		if errors.Is(err, credentials.ErrNotFound) {
			return nil
		}
		return err
	}
	raw, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	return creds.Set(musicKitCredService, musicKitCredAccount, string(raw))
}

// AuthorizeMusicKit invokes Apple's native macOS MusicKit permission dialog and
// stores the resulting user and developer tokens in the credential vault.
func (p *Provider) AuthorizeMusicKit(ctx context.Context) (*MusicKitSession, error) {
	if err := p.checkOpen(); err != nil {
		return nil, err
	}
	b := p.bridge()
	if !b.Available() {
		return nil, ErrUnsupported
	}
	return p.runMusicKitAuth(ctx, func() (*MusicKitSession, error) {
		return b.Authorize(false)
	})
}

// RefreshMusicKit refreshes tokens when MusicKit permission is already granted.
func (p *Provider) RefreshMusicKit(ctx context.Context, ignoreCache bool) (*MusicKitSession, error) {
	if err := p.checkOpen(); err != nil {
		return nil, err
	}
	b := p.bridge()
	if !b.Available() {
		return nil, ErrUnsupported
	}
	return p.runMusicKitAuth(ctx, func() (*MusicKitSession, error) {
		return b.Refresh(ignoreCache)
	})
}

func (p *Provider) runMusicKitAuth(ctx context.Context, fn func() (*MusicKitSession, error)) (*MusicKitSession, error) {
	type result struct {
		sess *MusicKitSession
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		sess, err := fn()
		ch <- result{sess: sess, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		if r.sess == nil {
			return nil, errors.New("apple: MusicKit returned no session")
		}
		if r.sess.Status != MusicKitAuthorized {
			return r.sess, fmt.Errorf("apple: MusicKit access %s", r.sess.Status)
		}
		if strings.TrimSpace(r.sess.UserToken) == "" {
			return r.sess, errors.New("apple: MusicKit did not return a user token")
		}
		r.sess.Storefront = strings.ToLower(strings.TrimSpace(r.sess.Storefront))
		r.sess.AuthorizedAt = time.Now().UTC()
		if err := p.saveMusicKitSession(r.sess); err != nil {
			return nil, err
		}
		cp := *r.sess
		return &cp, nil
	}
}

// DisconnectMusicKit removes the stored native MusicKit session from the vault.
func (p *Provider) DisconnectMusicKit() error {
	if p == nil {
		return nil
	}
	return p.saveMusicKitSession(nil)
}

// MusicKitToken returns the active MusicKit developer + user token pair for
// official Apple Music API calls, refreshing silently when already authorized.
func (p *Provider) MusicKitToken(ctx context.Context) (*MediaToken, error) {
	if p == nil {
		return nil, nil
	}
	sess := p.MusicKitSession()
	if sess == nil && p.MusicKitAvailable() && p.MusicKitStatus() == MusicKitAuthorized {
		refreshed, err := p.RefreshMusicKit(ctx, false)
		if err == nil && refreshed != nil {
			sess = refreshed
		}
	}
	if sess == nil || strings.TrimSpace(sess.UserToken) == "" {
		return nil, nil
	}
	region := sess.Storefront
	if len(region) != 2 {
		region = "us"
	}
	return &MediaToken{
		Token:          sess.UserToken,
		DeveloperToken: sess.DeveloperToken,
		Region:         region,
		AccountID:      "musickit",
		AccountName:    "Apple Music (macOS)",
	}, nil
}
