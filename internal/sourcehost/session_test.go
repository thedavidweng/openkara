package sourcehost

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

// signedInSource serves search only while its engine holds a session. The
// first failures restores fail with the given error code.
func signedInSource(code string, failures int) string {
	source := strings.Replace(pluginSource, "ping(params) { return {value: params.value + 1}; },", `
  search() { if (!this.signedIn) throw Object.assign(new Error('no session'), {code:'authentication_required'}); return {items:[]}; },
  revoked() { throw Object.assign(new Error('revoked'), {code:'session_expired'}); },`, 1)
	return strings.Replace(source, "'session.restore'(params) {", `'session.restore'(params) {
    const tries = Number(openkara.storage.get('tries') ?? 0);
    openkara.storage.set('tries', String(tries + 1));
    if (tries < `+string(rune('0'+failures))+`) throw Object.assign(new Error('restore failed'), {code:'`+code+`'});
    this.signedIn = true;`, 1)
}

func newSignedInHost(t *testing.T, source string) (*Host, chan model.StreamingSession) {
	t.Helper()
	fixture := startRegistry(t, source, nil)
	store := credentials.NewMemoryStore()
	h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: store, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	installFixture(t, h, fixture)
	if err := store.Set("openkara-streaming", "fixture", `{"opaque_session":"fixture-verified"}`); err != nil {
		t.Fatal(err)
	}
	published := make(chan model.StreamingSession, 8)
	h.SetSignInHook(func(session model.StreamingSession) { published <- session })
	return h, published
}

func TestIdleStopKeepsTheSignIn(t *testing.T) {
	h, _ := newSignedInHost(t, signedInSource("", 0))
	ctx := context.Background()
	if session, err := h.Session(ctx, "fixture"); err != nil || !session.SignedIn {
		t.Fatalf("session = %+v, err = %v", session, err)
	}
	h.mu.RLock()
	first := h.runtimes["fixture"]
	h.mu.RUnlock()
	first.lastUsed.Store(time.Now().Add(-2 * sourceIdleTimeout).UnixNano())
	first.idleExpired()
	<-first.runFinished
	if err := h.CallSource(ctx, "fixture", "search", nil, nil); err != nil {
		t.Fatalf("search after an idle stop: %v", err)
	}
}

func TestNetworkFailureKeepsTheSignIn(t *testing.T) {
	h, published := newSignedInHost(t, signedInSource("network", 2))
	ctx := context.Background()
	if session, err := h.Session(ctx, "fixture"); err != nil || !session.SignedIn {
		t.Fatalf("offline session = %+v, err = %v", session, err)
	}
	if err := h.CallSource(ctx, "fixture", "search", nil, nil); protocolErrorCode(t, err) != "network" {
		t.Fatalf("offline search err = %v", err)
	}
	if err := h.CallSource(ctx, "fixture", "search", nil, nil); err != nil {
		t.Fatalf("search back online: %v", err)
	}
	if session := <-published; !session.SignedIn || session.DisplayName == nil || *session.DisplayName != "Alice" {
		t.Fatalf("published session = %+v", session)
	}
}

func TestRejectedSignInIsPublishedAsExpired(t *testing.T) {
	h, published := newSignedInHost(t, signedInSource("session_expired", 1))
	ctx := context.Background()
	if err := h.CallSource(ctx, "fixture", "search", nil, nil); protocolErrorCode(t, err) != "authentication_required" {
		t.Fatalf("err = %v", err)
	}
	if session := <-published; !session.Expired {
		t.Fatalf("published session after a rejected restore = %+v", session)
	}
	if err := h.CallSource(ctx, "fixture", "revoked", nil, nil); protocolErrorCode(t, err) != "session_expired" {
		t.Fatalf("err = %v", err)
	}
	if session := <-published; !session.Expired {
		t.Fatalf("published session after a revoked call = %+v", session)
	}
}
