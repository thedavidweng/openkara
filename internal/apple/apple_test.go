//go:build !js

package apple

import (
	"context"
	"errors"
	"testing"
	"time"

	amcore "github.com/SyngUp/amcore-hiro-go"
	"github.com/SyngUp/amcore-hiro-go/account"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

func TestParseRef(t *testing.T) {
	valid := map[string]string{
		"v1:catalog:1440857781":       "catalog",
		"v1:catalog:1":                "catalog",
		"v1:library:i.xYz123":         "library",
		"v1:library:i.a.b-c_d":        "library",
		"v1:upload:abcd-1234-efgh":    "upload",
		"v1:upload:UPLOADID123456789": "upload",
	}
	for ref := range valid {
		if _, _, err := parseRef(ref); err != nil {
			t.Errorf("parseRef(%q): %v", ref, err)
		}
	}
	invalid := []string{
		"",
		"catalog:1440857781",
		"v1:catalog:",
		"v1:catalog:0",
		"v1:catalog:abc",
		"v1:catalog:0144",
		"v1:library:x123",
		"v1:library:i.",
		"v1:upload:short",
		"v1:upload:has spaces",
		"v1:radio:ra.123",
		"v1::1440857781",
		"v2:catalog:1440857781",
		"v1:catalog:1440857781:extra",
	}
	for _, ref := range invalid {
		if _, _, err := parseRef(ref); err == nil {
			t.Errorf("parseRef(%q) unexpectedly succeeded", ref)
		}
	}
}

func TestFormatRefRoundTrip(t *testing.T) {
	kind, id, err := parseRef(FormatRef("catalog", "1440857781"))
	if err != nil || kind != kindCatalog || id != "1440857781" {
		t.Fatalf("round trip: kind=%q id=%q err=%v", kind, id, err)
	}
}

func TestFormatRefPassesHostValidation(t *testing.T) {
	for _, ref := range []string{
		FormatRef("catalog", "1440857781"),
		FormatRef("library", "i.xYz123"),
		FormatRef("upload", "abcd-1234-efgh"),
	} {
		if err := nativemedia.ValidateRef(ref); err != nil {
			t.Errorf("ValidateRef(%q): %v", ref, err)
		}
	}
}

func TestQualityFor(t *testing.T) {
	if got := qualityFor(""); got != "high" {
		t.Errorf("qualityFor empty = %q, want high", got)
	}
	if got := qualityFor("lossless"); got != "lossless" {
		t.Errorf("qualityFor lossless = %q", got)
	}
}

func TestCodecName(t *testing.T) {
	for in, want := range map[string]string{
		"aac":  "aac",
		"AAC":  "aac",
		"mp4a": "aac",
		"alac": "alac",
		"ALAC": "alac",
		"ec-3": "ec-3",
	} {
		if got := codecName(in); got != want {
			t.Errorf("codecName(%q) = %q, want %q", in, got, want)
		}
	}
}

func newTestProvider(t *testing.T) *Provider {
	t.Helper()
	p, err := New(Options{
		StateDir:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Credentials: credentials.NewMemoryStore(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func TestProviderOpensEmpty(t *testing.T) {
	p := newTestProvider(t)
	if accounts := p.Accounts(); len(accounts) != 0 {
		t.Fatalf("Accounts = %v, want none", accounts)
	}
	if p.Name() != BackendName {
		t.Fatalf("Name = %q", p.Name())
	}
}

func TestOpenWithoutAccountRefusesSignIn(t *testing.T) {
	p := newTestProvider(t)
	_, err := p.Open(context.Background(), nativemedia.OpenRequest{
		SourceID: "org.openkara.applemusic-quickjs",
		Backend:  BackendName,
		Ref:      FormatRef("catalog", "1440857781"),
		Purpose:  "preview",
	})
	var refusal *nativemedia.RefusalError
	if !errors.As(err, &refusal) {
		t.Fatalf("err = %v, want typed refusal", err)
	}
	if refusal.Reason != model.ImportRefusalSignInRequired {
		t.Fatalf("reason = %q, want sign_in_required", refusal.Reason)
	}
}

func TestOpenRejectsBadRefs(t *testing.T) {
	p := newTestProvider(t)
	for _, ref := range []string{"garbage", "v1:radio:ra.1", "v1:catalog:0"} {
		if _, err := p.Open(context.Background(), nativemedia.OpenRequest{Backend: BackendName, Ref: ref}); err == nil {
			t.Errorf("Open(%q) unexpectedly succeeded", ref)
		}
	}
}

func TestRefuseResolutionMapping(t *testing.T) {
	cases := []struct {
		err    error
		reason model.ImportRefusalReason
	}{
		{amcore.ErrNoAccount, model.ImportRefusalSignInRequired},
		{amcore.ErrAccountNotFound, model.ImportRefusalSignInRequired},
		{amcore.ErrSessionExpired, model.ImportRefusalSignInRequired},
		{amcore.ErrReauthRequired, model.ImportRefusalSignInRequired},
		{amcore.ErrSubscriptionInactive, model.ImportRefusalEntitlementUnavailable},
		{amcore.ErrDeviceLimitReached, model.ImportRefusalEntitlementUnavailable},
		{amcore.ErrRegionalUnavailable, model.ImportRefusalRegionUnavailable},
	}
	for _, tc := range cases {
		mapped := refuseResolution(tc.err)
		var refusal *nativemedia.RefusalError
		if !errors.As(mapped, &refusal) {
			t.Errorf("%v: mapped error %v is not a typed refusal", tc.err, mapped)
			continue
		}
		if refusal.Reason != tc.reason {
			t.Errorf("%v: reason = %q, want %q", tc.err, refusal.Reason, tc.reason)
		}
	}
}

func TestStorageCodecRoundTrip(t *testing.T) {
	store := credentials.NewMemoryStore()
	codec := newKeychainCodec(store)
	sealed, err := codec.Seal("session.json", []byte(`{"secret":true}`))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if string(sealed) == `{"secret":true}` {
		t.Fatal("Seal returned plaintext")
	}
	if !account.IsEncryptedEnvelope(sealed) {
		t.Fatalf("Seal must emit an amcore $amdl_enc envelope so restarts do not double-seal: %q", sealed)
	}
	opened, err := codec.Open("session.json", sealed)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if string(opened) != `{"secret":true}` {
		t.Fatalf("Open = %q", opened)
	}
	if _, err := codec.Open("other-purpose", sealed); err == nil {
		t.Fatal("Open with a different purpose succeeded")
	}
	// A codec reloading the key from the same store opens prior ciphertexts.
	again := newKeychainCodec(store)
	if _, err := again.Open("session.json", sealed); err != nil {
		t.Fatalf("Open after reload: %v", err)
	}
	// Legacy double-sealed raw binary ciphertexts recover cleanly.
	aead, err := codec.aead()
	if err != nil {
		t.Fatal(err)
	}
	nonce1 := make([]byte, aead.NonceSize())
	nonce2 := make([]byte, aead.NonceSize())
	nonce2[0] = 1
	layer1 := aead.Seal(nonce1, nonce1, []byte(`{"recovered":true}`), []byte("session.json"))
	layer2 := aead.Seal(nonce2, nonce2, layer1, []byte("session.json"))
	recovered, err := again.Open("session.json", layer2)
	if err != nil || string(recovered) != `{"recovered":true}` {
		t.Fatalf("legacy double-sealed recovery = (%q, %v)", recovered, err)
	}
	// Legacy raw-binary ciphertext wrapped inside a $amdl_enc envelope recovers too.
	wrappedLegacy, err := codec.Seal("session.json", layer1)
	if err != nil {
		t.Fatalf("Seal legacy: %v", err)
	}
	recovered2, err := again.Open("session.json", wrappedLegacy)
	if err != nil || string(recovered2) != `{"recovered":true}` {
		t.Fatalf("envelope-wrapped legacy recovery = (%q, %v)", recovered2, err)
	}
}

func TestParseMusicLibraryPlist(t *testing.T) {
	okXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>pings</key><array></array>
<key>songList</key><array><dict>
<key>URL</key><string>https://cdn.example.com/audio/track.m4a</string>
<key>fileExtension</key><string>m4a</string>
</dict></array>
</dict></plist>`
	got, err := parseMusicLibraryPlist([]byte(okXML))
	if err != nil {
		t.Fatalf("parseMusicLibraryPlist ok: %v", err)
	}
	if got.URL != "https://cdn.example.com/audio/track.m4a" || got.FileExtension != "m4a" {
		t.Fatalf("got = %+v", got)
	}

	failXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>failureType</key><string>3561</string>
<key>customerMessage</key><string>MissingSagaId</string>
</dict></plist>`
	got, err = parseMusicLibraryPlist([]byte(failXML))
	if err != nil {
		t.Fatalf("parseMusicLibraryPlist fail: %v", err)
	}
	if got.URL != "" || got.FailureType != "3561" || got.CustomerMessage != "MissingSagaId" {
		t.Fatalf("fail got = %+v", got)
	}
}

func TestAccountsEmptyByDefault(t *testing.T) {
	p := newTestProvider(t)
	if id := p.defaultAccountID(); id != "" {
		t.Fatalf("defaultAccountID = %q, want empty", id)
	}
	if _, err := p.accountFor(""); err == nil {
		t.Fatal("accountFor with no accounts succeeded")
	} else {
		var refusal *nativemedia.RefusalError
		if !errors.As(err, &refusal) || refusal.Reason != model.ImportRefusalSignInRequired {
			t.Fatalf("accountFor err = %v, want sign_in_required refusal", err)
		}
	}
}

func TestDecodableCodecFailsClosed(t *testing.T) {
	for _, codec := range []string{"aac", "aac-lc", "alac", "mp3", "flac", "wav"} {
		if !decodableCodec(codec) {
			t.Errorf("decodableCodec(%q) = false, want true", codec)
		}
	}
	for _, codec := range []string{"he", "he-aac", "ec3", "ec-3", "aac-binaural", "aac-downmix", "ac3", "xhe-aac"} {
		if decodableCodec(codec) {
			t.Errorf("decodableCodec(%q) = true, want false", codec)
		}
	}
}

func TestContainerFor(t *testing.T) {
	ct, ext, container := containerFor("m4a")
	if ct != "audio/mp4" || ext != "m4a" || container != "mp4" {
		t.Errorf("m4a: got %q %q %q", ct, ext, container)
	}
	ct, ext, container = containerFor("mp3")
	if ct != "audio/mpeg" || ext != "mp3" || container != "" {
		t.Errorf("mp3: got %q %q %q", ct, ext, container)
	}
	ct, ext, _ = containerFor("flac")
	if ct != "audio/flac" || ext != "flac" {
		t.Errorf("flac: got %q %q", ct, ext)
	}
	if ct, ext, _ := containerFor(""); ct != "audio/mp4" || ext != "m4a" {
		t.Errorf("empty defaults to mp4: got %q %q", ct, ext)
	}
}

func TestFairPlayDetectionGuards(t *testing.T) {
	if !looksEncryptedFairPlay([]byte("ftypM4A moovstsdencahdrsinf")) {
		t.Fatal("expected enca+sinf to be detected as FairPlay")
	}
	if !looksEncryptedFairPlay([]byte("ftypM4A moovstsddrmsesdssinffrma")) {
		t.Fatal("expected drms+sinf to be detected as FairPlay")
	}
	if !looksEncryptedFairPlay([]byte("ftypM4V moovstsddrmisinf")) {
		t.Fatal("expected drmi+sinf to be detected as FairPlay")
	}
	if looksEncryptedFairPlay([]byte("ftypM4A moovstsdmp4aesds")) {
		t.Fatal("plain mp4a should not be flagged as FairPlay")
	}
	if looksEncryptedFairPlay([]byte("ID3\x04\x00drms-random-mp3-bytes")) {
		t.Fatal("mp3 without sinf should not be flagged as FairPlay")
	}
	for _, ct := range []string{"audio/x-m4p", "audio/m4p", "AUDIO/X-M4P; charset=binary", "video/x-m4v"} {
		if !looksProtectedContentType(ct) {
			t.Errorf("looksProtectedContentType(%q) = false, want true", ct)
		}
	}
	for _, ct := range []string{"audio/mp4", "audio/x-m4a", "audio/mpeg", "audio/flac", ""} {
		if looksProtectedContentType(ct) {
			t.Errorf("looksProtectedContentType(%q) = true, want false", ct)
		}
	}
}

func TestCloudLibraryDiskCacheRoundTripAndClear(t *testing.T) {
	stateDir := t.TempDir()
	cacheDir := t.TempDir()
	store := credentials.NewMemoryStore()

	p1, err := New(Options{StateDir: stateDir, CacheDir: cacheDir, Credentials: store})
	if err != nil {
		t.Fatalf("New p1: %v", err)
	}
	now := time.Now().Truncate(time.Second)
	p1.mu.Lock()
	p1.cloudCache["acc-1"] = cloudLibraryCacheEntry{
		diskLoaded: true,
		tracks:     []CloudTrack{{AccountID: "acc-1", CloudID: 42, Title: "Cached Song", Artist: "Artist"}},
		playlists:  []CloudPlaylist{{AccountID: "acc-1", ContainerID: 7, Name: "Favorites"}},
		plTrackIDs: map[uint32][]uint32{7: {42}},
		loaded:     now,
		plLoaded:   now,
	}
	p1.scheduleCloudCacheSaveLocked("acc-1")
	p1.mu.Unlock()
	if err := p1.Close(); err != nil {
		t.Fatalf("Close p1: %v", err)
	}

	p2, err := New(Options{StateDir: stateDir, CacheDir: cacheDir, Credentials: store})
	if err != nil {
		t.Fatalf("New p2: %v", err)
	}
	defer func() { _ = p2.Close() }()

	loaded := p2.ensureCloudCacheLoaded("acc-1")
	if len(loaded.tracks) != 1 || loaded.tracks[0].CloudID != 42 {
		t.Fatalf("reloaded tracks = %+v, want CloudID 42", loaded.tracks)
	}
	if len(loaded.playlists) != 1 || loaded.playlists[0].ContainerID != 7 {
		t.Fatalf("reloaded playlists = %+v, want ContainerID 7", loaded.playlists)
	}
	if got := loaded.plTrackIDs[7]; len(got) != 1 || got[0] != 42 {
		t.Fatalf("reloaded plTrackIDs = %+v, want [42]", got)
	}

	p2.clearCloudCache("acc-1")
	p3, err := New(Options{StateDir: stateDir, CacheDir: cacheDir, Credentials: store})
	if err != nil {
		t.Fatalf("New p3: %v", err)
	}
	defer func() { _ = p3.Close() }()
	if cleared := p3.ensureCloudCacheLoaded("acc-1"); len(cleared.tracks) != 0 || len(cleared.playlists) != 0 {
		t.Fatalf("expected cleared disk cache, got %+v", cleared)
	}
}
