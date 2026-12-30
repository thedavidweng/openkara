//go:build !js

package apple

import (
	"context"
	"errors"
	"testing"

	"github.com/thedavidweng/openkara/internal/credentials"
)

type fakeMusicKitBridge struct {
	available bool
	status    MusicKitStatus
	authRes   *MusicKitSession
	authErr   error
	refRes    *MusicKitSession
	refErr    error
	refCalls  int
}

func (f *fakeMusicKitBridge) Available() bool        { return f.available }
func (f *fakeMusicKitBridge) Status() MusicKitStatus { return f.status }
func (f *fakeMusicKitBridge) Authorize(bool) (*MusicKitSession, error) {
	if f.authErr != nil {
		return nil, f.authErr
	}
	if f.authRes == nil {
		return nil, nil
	}
	cp := *f.authRes
	return &cp, nil
}
func (f *fakeMusicKitBridge) Refresh(bool) (*MusicKitSession, error) {
	f.refCalls++
	if f.refErr != nil {
		return nil, f.refErr
	}
	if f.refRes == nil {
		return nil, nil
	}
	cp := *f.refRes
	return &cp, nil
}

func TestMusicKitAuthorizePersistAndDisconnect(t *testing.T) {
	store := credentials.NewMemoryStore()
	stateDir := t.TempDir()
	bridge := &fakeMusicKitBridge{
		available: true,
		status:    MusicKitNotDetermined,
		authRes: &MusicKitSession{
			Status:          MusicKitAuthorized,
			DeveloperToken:  "dev.jwt.token",
			UserToken:       "user-music-token",
			Storefront:      "JP",
			CanPlayCatalog:  true,
			HasCloudLibrary: true,
		},
	}
	p, err := New(Options{StateDir: stateDir, Credentials: store, MusicKit: bridge})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer p.Close()

	if !p.MusicKitAvailable() {
		t.Fatal("MusicKitAvailable = false, want true")
	}
	if p.MusicKitSession() != nil {
		t.Fatal("expected nil session before authorization")
	}

	sess, err := p.AuthorizeMusicKit(context.Background())
	if err != nil {
		t.Fatalf("AuthorizeMusicKit: %v", err)
	}
	if sess.Storefront != "jp" || sess.UserToken != "user-music-token" || sess.DeveloperToken != "dev.jwt.token" {
		t.Fatalf("unexpected session: %+v", sess)
	}

	// Reloading from the same vault restores the persisted MusicKit session.
	p2, err := New(Options{StateDir: stateDir, Credentials: store, MusicKit: bridge})
	if err != nil {
		t.Fatalf("New reload: %v", err)
	}
	defer p2.Close()

	tok, err := p2.MusicKitToken(context.Background())
	if err != nil || tok == nil {
		t.Fatalf("MusicKitToken = (%+v, %v)", tok, err)
	}
	if tok.Token != "user-music-token" || tok.DeveloperToken != "dev.jwt.token" || tok.Region != "jp" {
		t.Fatalf("unexpected token: %+v", tok)
	}

	if err := p2.DisconnectMusicKit(); err != nil {
		t.Fatalf("DisconnectMusicKit: %v", err)
	}
	if p2.MusicKitSession() != nil {
		t.Fatal("session still present after DisconnectMusicKit")
	}
}

func TestMusicKitDeniedAndUnsupportedFailClosed(t *testing.T) {
	store := credentials.NewMemoryStore()
	deniedBridge := &fakeMusicKitBridge{
		available: true,
		status:    MusicKitDenied,
		authRes:   &MusicKitSession{Status: MusicKitDenied},
	}
	p, err := New(Options{StateDir: t.TempDir(), Credentials: store, MusicKit: deniedBridge})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer p.Close()

	if _, err := p.AuthorizeMusicKit(context.Background()); err == nil {
		t.Fatal("expected error when MusicKit authorization is denied")
	}
	if p.MusicKitSession() != nil {
		t.Fatal("denied authorization must not persist a session")
	}

	unavailBridge := &fakeMusicKitBridge{available: false}
	p2, err := New(Options{StateDir: t.TempDir(), Credentials: store, MusicKit: unavailBridge})
	if err != nil {
		t.Fatalf("New unavailable: %v", err)
	}
	defer p2.Close()
	if _, err := p2.AuthorizeMusicKit(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
}

func TestMusicKitSilentRefreshWhenAlreadyAuthorized(t *testing.T) {
	bridge := &fakeMusicKitBridge{
		available: true,
		status:    MusicKitAuthorized,
		refRes: &MusicKitSession{
			Status:         MusicKitAuthorized,
			DeveloperToken: "fresh-dev",
			UserToken:      "fresh-user",
			Storefront:     "us",
		},
	}
	p, err := New(Options{StateDir: t.TempDir(), Credentials: credentials.NewMemoryStore(), MusicKit: bridge})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer p.Close()

	tok, err := p.MusicKitToken(context.Background())
	if err != nil || tok == nil {
		t.Fatalf("MusicKitToken = (%+v, %v)", tok, err)
	}
	if bridge.refCalls != 1 || tok.Token != "fresh-user" || tok.DeveloperToken != "fresh-dev" {
		t.Fatalf("refresh calls=%d tok=%+v", bridge.refCalls, tok)
	}
}
