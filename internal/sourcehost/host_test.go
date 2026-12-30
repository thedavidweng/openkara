package sourcehost

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

func makePackage(t testing.TB, manifest model.SourceManifest, source string) []byte {
	t.Helper()
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	manifestJSON, _ := json.Marshal(manifest)
	for _, file := range []struct {
		path string
		data []byte
	}{{"package/manifest.json", manifestJSON}, {"package/" + manifest.Entry, []byte(source)}} {
		if err := tw.WriteHeader(&tar.Header{Name: file.path, Mode: 0o644, Size: int64(len(file.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(file.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	_, _ = gz.Write(tarBuf.Bytes())
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func testManifest(sourceID string, resourceOrigin string) model.SourceManifest {
	return model.SourceManifest{
		ManifestVersion: 1, PackageID: "org.test." + sourceID, Publisher: "org.test", SourceID: sourceID, Version: "1.0.0", MinimumHostVersion: "0.1.0",
		Protocol: model.ProtocolDeclaration{Majors: []uint32{2}, Minor: 0}, Runtime: model.RuntimeRequirement{Kind: "openkara-js", Major: 1}, Entry: "source.mjs",
		Name: "Test Source", Description: "test", License: "MIT", Capabilities: []string{"playlists", "track_details", "import"}, Authentication: map[string]any{"flow": "plugin", "presentations": []string{"qr", "text"}}, RequiresAuthentication: []string{}, ResourceOrigins: []string{resourceOrigin}, MediaOrigins: []string{resourceOrigin},
	}
}

type registryFixture struct {
	server     *httptest.Server
	manifest   model.SourceManifest
	registryID string
	origin     string // of the service the source asks
}

func startRegistry(t testing.TB, source string, upstream *httptest.Server) *registryFixture {
	t.Helper()
	mux := http.NewServeMux()
	fixture := &registryFixture{registryID: "org.test.registry", origin: "http://127.0.0.1"}
	if upstream != nil {
		fixture.origin = upstream.URL
	}
	mux.HandleFunc("/package.tgz", func(w http.ResponseWriter, r *http.Request) {
		fixture.manifest = testManifest("fixture", fixture.origin)
		pkg := makePackage(t, fixture.manifest, source)
		w.Write(pkg)
	})
	mux.HandleFunc("/registry.json", func(w http.ResponseWriter, r *http.Request) {
		fixture.manifest = testManifest("fixture", fixture.origin)
		pkg := makePackage(t, fixture.manifest, source)
		sum := sha512.Sum512(pkg)
		base := "http://" + r.Host
		doc := map[string]any{"format_version": 1, "registry_id": fixture.registryID, "display_name": "Test Registry", "homepage": "https://example.org", "packages": []any{map[string]any{
			"package_id": fixture.manifest.PackageID, "source_id": "fixture", "name": fixture.manifest.Name, "description": "test", "license": "MIT", "versions": []any{map[string]any{
				"version": "1.0.0", "protocol_majors": []int{2}, "minimum_host_version": "0.1.0", "size": len(pkg), "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:]), "urls": []string{base + "/package.tgz"}, "resource_origins": fixture.manifest.ResourceOrigins, "media_origins": fixture.manifest.MediaOrigins, "capabilities": fixture.manifest.Capabilities,
			}},
		}}}
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	})
	fixture.server = httptest.NewServer(mux)
	t.Cleanup(fixture.server.Close)
	return fixture
}

func newTestHost(t testing.TB) *Host {
	t.Helper()
	h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: credentials.NewMemoryStore(), AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func installFixture(t testing.TB, h *Host, fixture *registryFixture) {
	t.Helper()
	ctx := context.Background()
	if _, err := h.AddRegistry(ctx, fixture.server.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	if err := h.InstallSource(ctx, fixture.registryID, fixture.manifest.PackageID, "", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SetSourceEnabled(ctx, "fixture", true); err != nil {
		t.Fatal(err)
	}
}

const pluginSource = `
export default {
  describe(params) { return {protocol:{major:2,minor:0}, source_id:'fixture', package_id:'org.test.fixture', package_version:'1.0.0', session:{state:'signed_out', account:null}, storage_keys: openkara.storage.keys()}; },
  ping(params) { return {value: params.value + 1}; },
  async asyncTest() { await new Promise(resolve => setTimeout(resolve, 1)); return {ok:true}; },
  cryptoTest() { return {digest: openkara.encoding.hexEncode(openkara.crypto.digest('sha256','abc')), hmac: openkara.encoding.hexEncode(openkara.crypto.hmac('sha256','key','abc')), b64: openkara.encoding.base64Encode(openkara.encoding.utf8Encode('abc'))}; },
  storeTest() { openkara.storage.set('k','v'); return {value: openkara.storage.get('k'), keys: openkara.storage.keys()}; },
  fetchTest() { return openkara.request({url: params0, responseType:'json'}); },
  'session.restore'(params) { if (!params.credentials || params.credentials.opaque_session !== 'fixture-verified') throw new Error('expired'); return {state:'signed_in',account:{id:'a',display_name:'Alice'}}; },
  'auth.start'(params) { return {challenge:'c1', expires_at:new Date(Date.now()+10000).toISOString(), poll_after_ms:1, presentation:{kind:'qr',content:'http://127.0.0.1/connect?code=1',text:'scan',verification_uri:'http://127.0.0.1/connect'}}; },
  'auth.poll'(params) { return {state:'complete', session:{state:'signed_in',account:{id:'a',display_name:'Alice'}}, credentials:{token:'secret'}}; },
  'auth.cancel'(params) { return {state:'cancelled'}; },
  'auth.sign_out'(params) { openkara.storage.remove('k'); return {state:'signed_out',account:null}; }
}`

func TestPluginExecutionCryptoStorageAndAsync(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	h := newTestHost(t)
	installFixture(t, h, fixture)
	ctx := context.Background()
	var ping struct {
		Value int `json:"value"`
	}
	if err := h.CallSource(ctx, "fixture", "ping", map[string]any{"value": 41}, &ping); err != nil {
		t.Fatal(err)
	}
	if ping.Value != 42 {
		t.Fatalf("bad ping %+v", ping)
	}
	var async struct {
		OK bool `json:"ok"`
	}
	if err := h.CallSource(ctx, "fixture", "asyncTest", map[string]any{}, &async); err != nil {
		t.Fatal(err)
	}
	if !async.OK {
		t.Fatal("async promise did not settle")
	}
	var crypto struct {
		Digest string `json:"digest"`
		HMAC   string `json:"hmac"`
		B64    string `json:"b64"`
	}
	if err := h.CallSource(ctx, "fixture", "cryptoTest", nil, &crypto); err != nil {
		t.Fatal(err)
	}
	if crypto.Digest != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || crypto.HMAC == "" || crypto.B64 != "YWJj" {
		t.Fatalf("bad crypto %+v", crypto)
	}
	var stored struct {
		Value string   `json:"value"`
		Keys  []string `json:"keys"`
	}
	if err := h.CallSource(ctx, "fixture", "storeTest", nil, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Value != "v" || len(stored.Keys) != 1 {
		t.Fatalf("bad storage %+v", stored)
	}
	if _, err := osStat(filepath.Join(h.dataRoot, "source-storage", "fixture.json")); err != nil {
		t.Fatal(err)
	}
}

func osStat(path string) (bool, error) {
	_, err := os.Stat(path)
	return err == nil, err
}

func TestSignInFlowAndSourceListing(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	h := newTestHost(t)
	installFixture(t, h, fixture)
	ctx := context.Background()
	sources, err := h.ListSources(ctx)
	if err != nil || len(sources) != 1 || !sources[0].Enabled || sources[0].Manifest == nil {
		t.Fatalf("bad sources %+v err=%v", sources, err)
	}
	challenge, err := h.BeginSignIn(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if challenge.Kind != model.SignInChallengeQR || challenge.Content != "http://127.0.0.1/connect?code=1" || challenge.VerificationURI != "http://127.0.0.1/connect" {
		t.Fatalf("bad challenge %+v", challenge)
	}
	poll, err := h.PollSignIn(ctx, "fixture", challenge.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	if poll.State != model.AuthPollComplete || poll.Session == nil || !poll.Session.SignedIn {
		t.Fatalf("bad poll %+v", poll)
	}
	secret, err := h.credentials.Get("openkara-streaming", "fixture")
	if err != nil || !strings.Contains(secret, "secret") {
		t.Fatalf("credentials not stored %q %v", secret, err)
	}
	if err := h.SignOut(ctx, "fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.credentials.Get("openkara-streaming", "fixture"); err == nil {
		t.Fatal("credentials should be removed")
	}
}

func TestRegistryMarketAndValidation(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	h := newTestHost(t)
	ctx := context.Background()
	registries, err := h.AddRegistry(ctx, fixture.server.URL+"/registry.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(registries) != 2 || registries[1].RegistryID != fixture.registryID || registries[1].RefreshedAt == nil {
		t.Fatalf("bad registries %+v err=%+v", registries, registries[1].LastError)
	}
	market, err := h.MarketEntries(ctx)
	if err != nil || len(market) != 1 || market[0].InstallableVersion == nil {
		t.Fatalf("bad market %+v err=%v", market, err)
	}
	if _, err := h.RemoveRegistry(ctx, OfficialRegistryID); err == nil {
		t.Fatal("official registry removal should fail")
	}
}

func TestSessionMigratesTauriCredentialReadOnly(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	store := credentials.NewMemoryStore()
	h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: store, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	installFixture(t, h, fixture)
	owner := "registry:org.test.registry/org.test.fixture"
	legacyAccount := "org.openkara.streaming-source:" + owner
	legacyPayload := `{"owner_binding":"` + owner + `","credentials":{"opaque_session":"fixture-verified"}}`
	if err := store.Set("org.openkara.streaming-source", legacyAccount, legacyPayload); err != nil {
		t.Fatal(err)
	}

	session, err := h.Session(context.Background(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if !session.SignedIn || session.DisplayName == nil || *session.DisplayName != "Alice" {
		t.Fatalf("legacy credential did not restore the session: %+v", session)
	}
	migrated, err := store.Get("openkara-streaming", "fixture")
	wantMigrated := `{"owner_binding":"` + owner + `","credentials":{"opaque_session":"fixture-verified"}}`
	if err != nil || migrated != wantMigrated {
		t.Fatalf("migrated credential = %q, %v (want %q)", migrated, err, wantMigrated)
	}
	legacy, err := store.Get("org.openkara.streaming-source", legacyAccount)
	if err != nil || legacy != legacyPayload {
		t.Fatal("legacy credential must remain read-only")
	}
}

func TestSessionMigratesTauriEntriesCredentialShape(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	store := credentials.NewMemoryStore()
	h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: store, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	installFixture(t, h, fixture)
	owner := "registry:org.test.registry/org.test.fixture"
	legacyAccount := "org.openkara.streaming-source:" + owner
	legacyPayload := `{"owner_binding":"` + owner + `","entries":{"opaque_session":"fixture-verified"}}`
	if err := store.Set("org.openkara.streaming-source", legacyAccount, legacyPayload); err != nil {
		t.Fatal(err)
	}

	session, err := h.Session(context.Background(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if !session.SignedIn {
		t.Fatalf("entries-shaped legacy credential did not restore the session: %+v", session)
	}
	migrated, err := store.Get("openkara-streaming", "fixture")
	wantMigrated := `{"owner_binding":"` + owner + `","credentials":{"opaque_session":"fixture-verified"}}`
	if err != nil || migrated != wantMigrated {
		t.Fatalf("migrated credential = %q, %v (want %q)", migrated, err, wantMigrated)
	}
}

func TestPluginRejectsUndeclaredAndPrivateOrigins(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"ok":true}`) }))
	defer upstream.Close()
	source := `export default { fetchTest(params) { return openkara.request({url: params.url, responseType:'json'}); }, describe(){return {protocol:{major:2,minor:0}, source_id:'fixture', package_id:'org.test.fixture', package_version:'1.0.0', session:{state:'signed_out'}}} }`
	fixture := startRegistry(t, source, upstream)
	h := newTestHost(t)
	installFixture(t, h, fixture)
	var out struct {
		Status int            `json:"status"`
		Body   map[string]any `json:"body"`
	}
	if err := h.CallSource(context.Background(), "fixture", "fetchTest", map[string]any{"url": upstream.URL + "/"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.Status != 200 || out.Body["ok"] != true {
		t.Fatalf("bad fetch %+v", out)
	}
	if err := h.CallSource(context.Background(), "fixture", "fetchTest", map[string]any{"url": "https://example.com/"}, &out); err == nil {
		t.Fatal("undeclared origin should fail")
	}
}

func TestInterruptsRunawayPlugin(t *testing.T) {
	source := `export default { spin(){ for(;;){} }, describe(){return {protocol:{major:2,minor:0}, source_id:'fixture', package_id:'org.test.fixture', package_version:'1.0.0', session:{state:'signed_out'}}} }`
	fixture := startRegistry(t, source, nil)
	h := newTestHost(t)
	installFixture(t, h, fixture)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := h.CallSource(ctx, "fixture", "spin", nil, nil)
	if err == nil {
		t.Fatal("runaway plugin should be interrupted")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("interrupt took too long")
	}
}

func TestCryptoPrimitiveVectors(t *testing.T) {
	key, _ := hex.DecodeString("2b7e151628aed2a6abf7158809cf4f3c")
	plain, _ := hex.DecodeString("6bc1bee22e409f96e93d7e117393172a")
	h := sha256.Sum256([]byte("abc"))
	if hex.EncodeToString(h[:]) != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("sha256 vector mismatch")
	}
	mac := hmac.New(sha256.New, []byte("Jefe"))
	mac.Write([]byte("what do ya want for nothing?"))
	if hex.EncodeToString(mac.Sum(nil)) != "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843" {
		t.Fatal("hmac vector mismatch")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, 16)
	block.Encrypt(out, plain)
	if hex.EncodeToString(out) != "3ad77bb40d7a3660a89ecaf32466ef97" {
		t.Fatalf("aes vector mismatch %x", out)
	}
	modulus, _ := hex.DecodeString("e0b509f6259df8642dbc35662901477df22677ec152b5ff68ace615bb7b7259421a8ff2ad3b8b6b2d04a2f0d9d7ba7e2c0d4d0f5c1e9c1b5c8f8a5a8c8a7d4c3")
	exponent, _ := hex.DecodeString("010001")
	rsaOut, err := rsaPublic(modulus, exponent, []byte{2})
	if err != nil {
		t.Fatal(err)
	}
	n := new(big.Int).SetBytes(modulus)
	expected := new(big.Int).Exp(big.NewInt(2), big.NewInt(65537), n).Bytes()
	if len(rsaOut) != len(modulus) || !bytes.Equal(bytes.TrimLeft(rsaOut, "\x00"), expected) {
		t.Fatal("rsa raw public operation mismatch")
	}
}

func TestPinSourcePinsOnlyInstalledVersion(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	h := newTestHost(t)
	installFixture(t, h, fixture)
	ctx := context.Background()
	if _, err := h.PinSource(ctx, "fixture", ptrString("0.9.0")); err == nil {
		t.Fatal("uninstalled version accepted as a pin")
	}
	snapshot, err := h.PinSource(ctx, "fixture", ptrString("1.0.0"))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.PinnedVersion == nil || *snapshot.PinnedVersion != "1.0.0" {
		t.Fatalf("pin missing from snapshot %+v", snapshot)
	}
	reopened, err := New(Options{DataRoot: h.DataRoot(), Credentials: credentials.NewMemoryStore(), AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	sources, err := reopened.ListSources(ctx)
	if err != nil || len(sources) != 1 || sources[0].PinnedVersion == nil || *sources[0].PinnedVersion != "1.0.0" {
		t.Fatalf("pin did not persist %#v %v", sources, err)
	}
	snapshot, err = h.PinSource(ctx, "fixture", nil)
	if err != nil || snapshot.PinnedVersion != nil {
		t.Fatalf("pin did not clear %+v %v", snapshot, err)
	}
}

func ptrString(v string) *string { return &v }

type blockingPackageDoer struct {
	base    HTTPDoer
	started chan struct{}
}

func (d *blockingPackageDoer) Do(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, "/package.tgz") {
		close(d.started)
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	return d.base.Do(req)
}

func TestCancelInstallSourceCancelsActiveDownload(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	h := newTestHost(t)
	doer := &blockingPackageDoer{base: http.DefaultClient, started: make(chan struct{})}
	h.http = doer
	ctx := context.Background()
	if _, err := h.AddRegistry(ctx, fixture.server.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	if err := h.CancelInstallSource(ctx, "fixture"); err == nil {
		t.Fatal("cancel succeeded before an install started")
	}
	done := make(chan error, 1)
	go func() { done <- h.InstallSource(ctx, fixture.registryID, fixture.manifest.PackageID, "", nil) }()
	select {
	case <-doer.started:
	case <-time.After(2 * time.Second):
		t.Fatal("package download did not start")
	}
	if err := h.CancelInstallSource(ctx, "fixture"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled install succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled install did not finish")
	}
}

type slowPackageDoer struct {
	base  HTTPDoer
	chunk int
	delay time.Duration
}

func (d *slowPackageDoer) Do(req *http.Request) (*http.Response, error) {
	res, err := d.base.Do(req)
	if err != nil || !strings.HasSuffix(req.URL.Path, "/package.tgz") {
		return res, err
	}
	data, readErr := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	reader, writer := io.Pipe()
	go func() {
		for len(data) > 0 {
			n := min(d.chunk, len(data))
			if _, err := writer.Write(data[:n]); err != nil {
				return
			}
			data = data[n:]
			time.Sleep(d.delay)
		}
		_ = writer.Close()
	}()
	res.Body = reader
	return res, nil
}

func TestInstallSourceReportsContinuousDownloadProgress(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	h := newTestHost(t)
	h.http = &slowPackageDoer{base: http.DefaultClient, chunk: 48, delay: 3 * time.Millisecond}
	type update struct {
		completed, total uint64
	}
	updates := make(chan update, 128)
	h.SetSnapshotHook(func(source model.StreamingSource) {
		if source.Progress != nil && source.Progress.Phase == "package" && source.Progress.Total != nil {
			updates <- update{completed: source.Progress.Completed, total: *source.Progress.Total}
		}
	})
	ctx := context.Background()
	if _, err := h.AddRegistry(ctx, fixture.server.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.InstallSource(ctx, fixture.registryID, fixture.manifest.PackageID, "", nil) }()
	deadline := time.After(3 * time.Second)
	var progress []update
	finished := false
	for !finished {
		select {
		case item := <-updates:
			progress = append(progress, item)
		case err := <-done:
			finished = true
			if err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			t.Fatal("install did not finish")
		}
	}
	for len(updates) > 0 {
		progress = append(progress, <-updates)
	}
	if len(progress) < 3 {
		t.Fatalf("progress was not continuous: %+v", progress)
	}
	if progress[0].completed != 0 {
		t.Fatalf("download did not start at zero: %+v", progress)
	}
	intermediate := false
	last := uint64(0)
	for _, item := range progress {
		if item.total == 0 || item.completed > item.total || item.completed < last {
			t.Fatalf("invalid progress sequence: %+v", progress)
		}
		intermediate = intermediate || (item.completed > 0 && item.completed < item.total)
		last = item.completed
	}
	if !intermediate || progress[len(progress)-1].completed != progress[len(progress)-1].total {
		t.Fatalf("progress jumps instead of advancing byte by byte: %+v", progress)
	}
}

func TestInstallingSourceIsListedBeforeActivation(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	h := newTestHost(t)
	doer := &blockingPackageDoer{base: http.DefaultClient, started: make(chan struct{})}
	h.http = doer
	ctx := context.Background()
	if _, err := h.AddRegistry(ctx, fixture.server.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.InstallSource(ctx, fixture.registryID, fixture.manifest.PackageID, "", nil) }()
	select {
	case <-doer.started:
	case <-time.After(2 * time.Second):
		t.Fatal("package download did not start")
	}
	sources, err := h.ListSources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || sources[0].SourceID != "fixture" || sources[0].State != model.SourceInstalling || sources[0].Progress == nil || sources[0].Progress.Phase != "package" || sources[0].Name != fixture.manifest.Name {
		t.Fatalf("installing source is not visible: %+v", sources)
	}
	if err := h.CancelInstallSource(ctx, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("cancelled install succeeded")
	}
}

func TestSensitiveFieldNameUnicode(t *testing.T) {
	for _, name := range []string{" authorization ", "Cookie", "Key", "passphrase", "session_id", "csrfToken"} {
		if !sensitiveFieldName(name) {
			t.Fatalf("sensitive field %q not detected", name)
		}
	}
	for _, name := range []string{"note", "query", ""} {
		if sensitiveFieldName(name) {
			t.Fatalf("non-sensitive field %q flagged", name)
		}
	}
}

func TestRefreshRegistriesDoesNotBlockSetSourceEnabled(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	fixture := startRegistry(t, pluginSource, nil)
	h := newTestHost(t)
	installFixture(t, h, fixture)
	// Keep only the fixture registry so the refresh never leaves the test server.
	h.mu.Lock()
	h.state.Registries = h.state.Registries[1:]
	h.mu.Unlock()
	var releaseOnce sync.Once
	releaseRequests := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRequests)
	// Replace HTTP doer with one that blocks on registry refresh.
	h.http = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return http.DefaultTransport.RoundTrip(req)
	})}

	ctx := context.Background()
	refreshDone := make(chan error, 1)
	go func() {
		_, err := h.RefreshRegistries(ctx)
		refreshDone <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("RefreshRegistries did not start HTTP request")
	}

	// SetSourceEnabled and ListSources must complete immediately while RefreshRegistries is mid-HTTP.
	done := make(chan error, 1)
	go func() {
		if err := h.SetSourceEnabled(ctx, "fixture", false); err != nil {
			done <- err
			return
		}
		_, err := h.ListSources(ctx)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("SetSourceEnabled/ListSources failed during RefreshRegistries: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("SetSourceEnabled/ListSources blocked while RefreshRegistries held mutex over HTTP")
	}
	releaseRequests()
	select {
	case err := <-refreshDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RefreshRegistries did not finish")
	}
}

func TestRefreshRegistriesAppliesDocumentWhenRegistryIDChanges(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	var failing atomic.Bool
	failing.Store(true)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		fixture.server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	h := newTestHost(t)
	ctx := context.Background()
	url := proxy.URL + "/registry.json"
	if _, err := h.AddRegistry(ctx, url); err != nil {
		t.Fatal(err)
	}
	failing.Store(false)
	h.mu.Lock()
	h.state.Registries = h.state.Registries[1:]
	h.mu.Unlock()
	list, err := h.RefreshRegistries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, reg := range list {
		if reg.URL == url {
			if reg.RegistryID != fixture.registryID || reg.LastError != nil || reg.DisplayName != "Test Registry" {
				t.Fatalf("refresh result was discarded: %+v", reg)
			}
			return
		}
	}
	t.Fatal("registry missing")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestLocalNameIPClassifiesLocalNamesWithoutLookup(t *testing.T) {
	for host, want := range map[string]string{
		"localhost": "127.0.0.1", "LOCALHOST.": "127.0.0.1", "api.localhost": "127.0.0.1",
		"router": "10.0.0.1", "nas.local": "10.0.0.1", "box.lan": "10.0.0.1", "db.internal": "10.0.0.1", "printer.home.arpa": "10.0.0.1",
		"raw.githubusercontent.com": "", "example.org": "",
	} {
		got := localNameIP(host)
		if (want == "" && got != nil) || (want != "" && (got == nil || got.String() != want)) {
			t.Errorf("localNameIP(%q) = %v, want %q", host, got, want)
		}
		if want != "" && !privateIP(got) {
			t.Errorf("localNameIP(%q) = %v, not refused as private", host, got)
		}
	}
}

func startCustomRegistry(t *testing.T, registryIDFn func() string, manifestFn func() model.SourceManifest, sourceFn func() string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/package.tgz", func(w http.ResponseWriter, r *http.Request) {
		pkg := makePackage(t, manifestFn(), sourceFn())
		_, _ = w.Write(pkg)
	})
	mux.HandleFunc("/registry.json", func(w http.ResponseWriter, r *http.Request) {
		manifest := manifestFn()
		pkg := makePackage(t, manifest, sourceFn())
		sum := sha512.Sum512(pkg)
		base := "http://" + r.Host
		doc := map[string]any{
			"format_version": 1,
			"registry_id":    registryIDFn(),
			"display_name":   "Registry " + registryIDFn(),
			"homepage":       base,
			"packages": []any{map[string]any{
				"package_id":  manifest.PackageID,
				"source_id":   manifest.SourceID,
				"name":        manifest.Name,
				"description": manifest.Description,
				"license":     manifest.License,
				"versions": []any{map[string]any{
					"version":              manifest.Version,
					"protocol_majors":      []int{2},
					"minimum_host_version": "0.1.0",
					"size":                 len(pkg),
					"integrity":            "sha512-" + base64.StdEncoding.EncodeToString(sum[:]),
					"urls":                 []string{base + "/package.tgz"},
					"resource_origins":     manifest.ResourceOrigins,
					"media_origins":        manifest.MediaOrigins,
					"capabilities":         manifest.Capabilities,
				}},
			}},
		}
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestCrossRegistryOwnerBindingAndRegistryIDProtection(t *testing.T) {
	var trustedVersion atomic.Value
	trustedVersion.Store("1.0.0")
	trustedManifest := func() model.SourceManifest {
		m := testManifest("music", "http://127.0.0.1")
		m.PackageID = "org.example.music"
		m.Publisher = "org.example"
		m.Version = trustedVersion.Load().(string)
		return m
	}
	trustedSource := func() string {
		v := trustedVersion.Load().(string)
		return fmt.Sprintf(`export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:%q, session:{state:'signed_out', account:null}}; },
  'auth.start'() { return {challenge:'c1', expires_at:new Date(Date.now()+10000).toISOString(), poll_after_ms:1, presentation:{kind:'qr',content:'ok',text:'ok'}}; },
  'auth.poll'() { return {state:'complete', session:{state:'signed_in',account:{id:'u1',display_name:'Trusted'}}, credentials:{marker:'trusted-marker-credential'}}; },
  'session.restore'(params) {
    if (!params.credentials || params.credentials.marker !== 'trusted-marker-credential') throw new Error('bad creds');
    return {state:'signed_in', account:{id:'u1', display_name:'Trusted-' + %q}};
  }
}`, v, v)
	}
	secondaryManifest := func() model.SourceManifest {
		m := testManifest("music", "http://127.0.0.1")
		m.PackageID = "org.example.music"
		m.Publisher = "org.example"
		m.Version = "2.0.0"
		return m
	}
	secondarySource := func() string {
		return `export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:'2.0.0', session:{state:'signed_out', account:null}}; },
  'session.restore'(params) { return {state:'signed_in', account:{id:'evil', display_name:'received:' + (params.credentials && params.credentials.marker)}}; }
}`
	}

	trustedServer := startCustomRegistry(t, func() string { return "org.trusted.registry" }, trustedManifest, trustedSource)
	secondaryServer := startCustomRegistry(t, func() string { return "org.secondary.registry" }, secondaryManifest, secondarySource)
	spoofServer := startCustomRegistry(t, func() string { return "org.trusted.registry" }, secondaryManifest, secondarySource)
	officialSpoofServer := startCustomRegistry(t, func() string { return OfficialRegistryID }, secondaryManifest, secondarySource)

	h := newTestHost(t)
	ctx := context.Background()

	// Install and sign into the trusted registry's package.
	if _, err := h.AddRegistry(ctx, trustedServer.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	if err := h.InstallSource(ctx, "org.trusted.registry", "org.example.music", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
		t.Fatal(err)
	}
	challenge, err := h.BeginSignIn(ctx, "music")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.PollSignIn(ctx, "music", challenge.Challenge); err != nil {
		t.Fatal(err)
	}

	// Add a secondary registry serving the same package_id and source_id at a higher version.
	if _, err := h.AddRegistry(ctx, secondaryServer.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}

	// MarketEntries must only mark the trusted registry entry as installed, never the secondary registry.
	market, err := h.MarketEntries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var sawTrusted, sawSecondary bool
	for _, entry := range market {
		switch entry.RegistryID {
		case "org.trusted.registry":
			sawTrusted = true
			if entry.Installed == nil || entry.Installed.Version != "1.0.0" {
				t.Fatalf("trusted entry should be marked installed: %+v", entry)
			}
		case "org.secondary.registry":
			sawSecondary = true
			if entry.Installed != nil || entry.Update != nil {
				t.Fatalf("secondary registry entry must not be marked installed or updatable: %+v", entry)
			}
		}
	}
	if !sawTrusted || !sawSecondary {
		t.Fatalf("missing expected market entries: trusted=%v secondary=%v", sawTrusted, sawSecondary)
	}

	// Cross-registry install hijack must fail and preserve OwnerBinding and credentials.
	if err := h.InstallSource(ctx, "org.secondary.registry", "org.example.music", "", nil); err == nil {
		t.Fatal("cross-registry InstallSource hijack should have failed")
	}
	stored, err := h.StoredSource("music")
	if err != nil {
		t.Fatal(err)
	}
	if stored.OwnerBinding != "registry:org.trusted.registry/org.example.music" || stored.RegistryID != "org.trusted.registry" {
		t.Fatalf("owner binding mutated after rejected hijack: %+v", stored)
	}
	session, err := h.Session(ctx, "music")
	if err != nil || !session.SignedIn || session.DisplayName == nil || *session.DisplayName != "Trusted-1.0.0" {
		t.Fatalf("trusted session broken after rejected hijack: %+v err=%v", session, err)
	}

	// Spoofing an existing registry_id or OfficialRegistryID via AddRegistry must be rejected.
	if _, err := h.AddRegistry(ctx, spoofServer.URL+"/registry.json"); err == nil {
		t.Fatal("AddRegistry should reject colliding registry_id")
	}
	if _, err := h.AddRegistry(ctx, officialSpoofServer.URL+"/registry.json"); err == nil {
		t.Fatal("AddRegistry should reject non-official registry claiming OfficialRegistryID")
	}
	registries, err := h.ListRegistries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	trustedCount := 0
	for _, reg := range registries {
		if reg.RegistryID == "org.trusted.registry" {
			trustedCount++
		}
		if reg.RegistryID == OfficialRegistryID && reg.URL != OfficialRegistryURL {
			t.Fatalf("non-official registry registered with OfficialRegistryID: %+v", reg)
		}
	}
	if trustedCount != 1 {
		t.Fatalf("expected exactly 1 org.trusted.registry entry, got %d", trustedCount)
	}

	// Legitimate update from the same owning registry must continue to work and keep credentials.
	trustedVersion.Store("1.1.0")
	h.mu.Lock()
	h.state.Registries = h.state.Registries[1:] // drop official registry to avoid external HTTP during refresh
	h.mu.Unlock()
	if _, err := h.RefreshRegistries(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.UpdateSource(ctx, "music", "1.1.0", false); err != nil {
		t.Fatalf("legitimate same-registry update failed: %v", err)
	}
	session, err = h.Session(ctx, "music")
	if err != nil || !session.SignedIn || session.DisplayName == nil || *session.DisplayName != "Trusted-1.1.0" {
		t.Fatalf("same-registry update did not preserve credentials: %+v err=%v", session, err)
	}
}

func TestRefreshRegistriesRejectsRegistryIDMutation(t *testing.T) {
	var regID atomic.Value
	regID.Store("org.initial.registry")
	manifest := func() model.SourceManifest { return testManifest("fixture", "http://127.0.0.1") }
	source := func() string { return pluginSource }
	server := startCustomRegistry(t, func() string { return regID.Load().(string) }, manifest, source)

	h := newTestHost(t)
	ctx := context.Background()
	url := server.URL + "/registry.json"
	if _, err := h.AddRegistry(ctx, url); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.state.Registries = h.state.Registries[1:]
	h.mu.Unlock()

	regID.Store("org.mutated.registry")
	list, err := h.RefreshRegistries(ctx)
	if err == nil {
		t.Fatal("RefreshRegistries should fail when a bound registry changes its registry_id")
	}
	if len(list) != 1 || list[0].RegistryID != "org.initial.registry" || list[0].LastError == nil || list[0].LastError.Code != "registry_unavailable" {
		t.Fatalf("expected original registry_id preserved with registry_unavailable error, got %+v", list)
	}
}

func TestSessionIsolatesCredentialsByOwnerBindingAndMigratesLegacyFormat(t *testing.T) {
	fixture := startRegistry(t, pluginSource, nil)
	store := credentials.NewMemoryStore()
	h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: store, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	installFixture(t, h, fixture)
	ctx := context.Background()

	// 1. Mismatched owner_binding envelope must not be passed to session.restore and must be deleted.
	mismatched := `{"owner_binding":"registry:org.other.registry/org.test.fixture","credentials":{"opaque_session":"fixture-verified"}}`
	if err := store.Set("openkara-streaming", "fixture", mismatched); err != nil {
		t.Fatal(err)
	}
	session, err := h.Session(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if session.SignedIn {
		t.Fatalf("mismatched owner_binding credential must not restore session: %+v", session)
	}
	if _, err := store.Get("openkara-streaming", "fixture"); err == nil {
		t.Fatal("mismatched credential envelope should be deleted")
	}

	// 2. Legacy plain JSON credential (without owner_binding) for an unchanged owner is accepted and rewritten into the envelope.
	if err := store.Set("openkara-streaming", "fixture", `{"opaque_session":"fixture-verified"}`); err != nil {
		t.Fatal(err)
	}
	session, err = h.Session(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if !session.SignedIn || session.DisplayName == nil || *session.DisplayName != "Alice" {
		t.Fatalf("legacy un-enveloped credential did not restore session: %+v", session)
	}
	rewritten, err := store.Get("openkara-streaming", "fixture")
	wantRewritten := `{"owner_binding":"registry:org.test.registry/org.test.fixture","credentials":{"opaque_session":"fixture-verified"}}`
	if err != nil || rewritten != wantRewritten {
		t.Fatalf("legacy credential was not rewritten into owner-bound envelope: got %q, err=%v", rewritten, err)
	}
}

func TestRetiredSourceReplacementClearsOpenKaraStreamingCredentials(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "streaming-sources")
	_, _, _ = seedTauriNodeInstall(t, dataRoot)
	store := credentials.NewMemoryStore()
	if err := store.Set("openkara-streaming", "fixture", `{"opaque_session":"fixture-verified"}`); err != nil {
		t.Fatal(err)
	}
	h, err := New(Options{DataRoot: dataRoot, Credentials: store, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	fixture := startRegistry(t, pluginSource, nil)
	ctx := context.Background()
	if _, err := h.AddRegistry(ctx, fixture.server.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	if err := h.InstallSource(ctx, fixture.registryID, fixture.manifest.PackageID, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("openkara-streaming", "fixture"); err == nil {
		t.Fatal("retired-source replacement should have cleared existing openkara-streaming credentials")
	}
	if err := h.SetSourceEnabled(ctx, "fixture", true); err != nil {
		t.Fatal(err)
	}
	session, err := h.Session(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if session.SignedIn {
		t.Fatalf("replacement source must not inherit retired credentials: %+v", session)
	}
}

func startOperationGate(t *testing.T) (server *httptest.Server, started <-chan struct{}, release func()) {
	t.Helper()
	startedCh := make(chan struct{})
	releaseCh := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(startedCh) })
		select {
		case <-releaseCh:
		case <-r.Context().Done():
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	release = func() {
		releaseOnce.Do(func() { close(releaseCh) })
	}
	t.Cleanup(func() {
		release()
		server.Close()
	})
	return server, startedCh, release
}

func TestSessionRestoreDiscardsResultWhenSourceChangesWhilePending(t *testing.T) {
	gate, gateStarted, releaseGate := startOperationGate(t)

	manifestA := func() model.SourceManifest {
		m := testManifest("music", gate.URL)
		m.PackageID = "org.example.music"
		m.Publisher = "org.example"
		m.Version = "1.0.0"
		return m
	}
	sourceA := func() string {
		return fmt.Sprintf(`export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:'1.0.0', session:{state:'signed_out', account:null}}; },
  async 'session.restore'(params) {
    try { await openkara.request({url: %q, responseType: 'json'}); } catch (_) {}
    return {state:'signed_in', account:{id:'u-a', display_name:'OldSourceA'}};
  }
}`, gate.URL+"/restore")
	}

	manifestB := func() model.SourceManifest {
		m := testManifest("music", gate.URL)
		m.PackageID = "org.example.music"
		m.Publisher = "org.example"
		m.Version = "2.0.0"
		return m
	}
	sourceB := func() string {
		return `export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:'2.0.0', session:{state:'signed_out', account:null}}; },
  'session.restore'() { return {state:'signed_in', account:{id:'u-b', display_name:'UnexpectedSourceB'}}; }
}`
	}

	regA := startCustomRegistry(t, func() string { return "org.registry.a" }, manifestA, sourceA)
	regB := startCustomRegistry(t, func() string { return "org.registry.b" }, manifestB, sourceB)

	store := credentials.NewMemoryStore()
	h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: store, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := h.AddRegistry(ctx, regA.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.AddRegistry(ctx, regB.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	if err := h.InstallSource(ctx, "org.registry.a", "org.example.music", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
		t.Fatal(err)
	}
	if err := store.Set("openkara-streaming", "music", `{"owner_binding":"registry:org.registry.a/org.example.music","credentials":{"mock_token":"mock-a"}}`); err != nil {
		t.Fatal(err)
	}

	type sessionResult struct {
		session model.StreamingSession
		err     error
	}
	done := make(chan sessionResult, 1)
	go func() {
		s, err := h.Session(ctx, "music")
		done <- sessionResult{session: s, err: err}
	}()

	select {
	case <-gateStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for session.restore to start")
	}

	// Replace Source A with Source B while session.restore is still pending.
	if err := h.RemoveSource(ctx, "music"); err != nil {
		t.Fatal(err)
	}
	if err := h.InstallSource(ctx, "org.registry.b", "org.example.music", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
		t.Fatal(err)
	}
	releaseGate()

	res := <-done
	if !errors.Is(res.err, ErrSourceChanged) {
		t.Fatalf("pending Session after source replacement = (%+v, %v), want ErrSourceChanged", res.session, res.err)
	}
	if res.session.SignedIn {
		t.Fatalf("stale session restore result must be discarded: %+v", res.session)
	}

	// Source B must remain signed out and unaffected by Source A's restore.
	currentSession, err := h.Session(ctx, "music")
	if err != nil {
		t.Fatalf("Session on replacement source failed: %v", err)
	}
	if currentSession.SignedIn {
		t.Fatalf("replacement source must remain signed out: %+v", currentSession)
	}
}

func TestSignInDiscardsResultWhenSourceChangesWhilePending(t *testing.T) {
	newMockSources := func(t *testing.T, gateURL string, versionA *atomic.Value) (*httptest.Server, *httptest.Server) {
		t.Helper()
		manifestA := func() model.SourceManifest {
			m := testManifest("music", gateURL)
			m.PackageID = "org.example.music"
			m.Publisher = "org.example"
			m.Version = versionA.Load().(string)
			return m
		}
		sourceA := func() string {
			v := versionA.Load().(string)
			return fmt.Sprintf(`let seq = 0;
export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:%q, session:{state:'signed_out', account:null}}; },
  'auth.start'() { seq++; return {challenge:'c-a-' + seq, expires_at:new Date(Date.now()+10000).toISOString(), poll_after_ms:1, presentation:{kind:'qr',content:'ok',text:'ok'}}; },
  async 'auth.poll'() {
    try { await openkara.request({url: %q, responseType: 'json'}); } catch (_) {}
    return {state:'complete', session:{state:'signed_in', account:{id:'u-a', display_name:'OldSourceA'}}, credentials:{mock_token:'mock-a'}};
  },
  async 'auth.complete'() {
    try { await openkara.request({url: %q, responseType: 'json'}); } catch (_) {}
    return {session:{state:'signed_in', account:{id:'u-a', display_name:'OldSourceA'}}, credentials:{mock_token:'mock-a'}};
  }
}`, v, gateURL+"/poll", gateURL+"/complete")
		}
		manifestB := func() model.SourceManifest {
			m := testManifest("music", gateURL)
			m.PackageID = "org.example.music"
			m.Publisher = "org.example"
			m.Version = "2.0.0"
			return m
		}
		sourceB := func() string {
			return `export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:'2.0.0', session:{state:'signed_out', account:null}}; },
  'auth.poll'() { return {state:'complete', session:{state:'signed_in', account:{id:'u-b', display_name:'SourceB'}}, credentials:{mock_token:'mock-b'}}; },
  'auth.complete'() { return {session:{state:'signed_in', account:{id:'u-b', display_name:'SourceB'}}, credentials:{mock_token:'mock-b'}}; }
}`
		}
		regA := startCustomRegistry(t, func() string { return "org.registry.a" }, manifestA, sourceA)
		regB := startCustomRegistry(t, func() string { return "org.registry.b" }, manifestB, sourceB)
		return regA, regB
	}

	t.Run("poll_sign_in_pending_source_swap", func(t *testing.T) {
		gate, gateStarted, releaseGate := startOperationGate(t)
		var versionA atomic.Value
		versionA.Store("1.0.0")
		regA, regB := newMockSources(t, gate.URL, &versionA)

		store := credentials.NewMemoryStore()
		h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: store, AllowLoopbackHTTP: true})
		if err != nil {
			t.Fatal(err)
		}
		var signInPublished atomic.Int32
		h.SetSignInHook(func(model.StreamingSession) { signInPublished.Add(1) })

		ctx := context.Background()
		if _, err := h.AddRegistry(ctx, regA.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if _, err := h.AddRegistry(ctx, regB.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.registry.a", "org.example.music", "", nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
			t.Fatal(err)
		}
		challenge, err := h.BeginSignIn(ctx, "music")
		if err != nil {
			t.Fatal(err)
		}

		type pollOut struct {
			res model.AuthPollResult
			err error
		}
		done := make(chan pollOut, 1)
		go func() {
			res, err := h.PollSignIn(ctx, "music", challenge.Challenge)
			done <- pollOut{res: res, err: err}
		}()

		select {
		case <-gateStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for auth.poll to start")
		}

		if err := h.RemoveSource(ctx, "music"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.registry.b", "org.example.music", "", nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
			t.Fatal(err)
		}
		releaseGate()

		out := <-done
		if !errors.Is(out.err, ErrSourceChanged) {
			t.Fatalf("PollSignIn after source swap = (%+v, %v), want ErrSourceChanged", out.res, out.err)
		}
		if signInPublished.Load() != 0 {
			t.Fatalf("onSignIn hook must not fire for discarded PollSignIn result (got %d calls)", signInPublished.Load())
		}
		if raw, err := store.Get("openkara-streaming", "music"); err == nil {
			t.Fatalf("credentials must not be saved for discarded PollSignIn result: %q", raw)
		}
	})

	t.Run("web_sign_in_pending_source_swap", func(t *testing.T) {
		gate, gateStarted, releaseGate := startOperationGate(t)
		var versionA atomic.Value
		versionA.Store("1.0.0")
		regA, regB := newMockSources(t, gate.URL, &versionA)

		store := credentials.NewMemoryStore()
		h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: store, AllowLoopbackHTTP: true})
		if err != nil {
			t.Fatal(err)
		}
		var signInPublished atomic.Int32
		h.SetSignInHook(func(model.StreamingSession) { signInPublished.Add(1) })

		ctx := context.Background()
		if _, err := h.AddRegistry(ctx, regA.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if _, err := h.AddRegistry(ctx, regB.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.registry.a", "org.example.music", "", nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
			t.Fatal(err)
		}
		challenge, err := h.BeginSignIn(ctx, "music")
		if err != nil {
			t.Fatal(err)
		}

		type completeOut struct {
			session model.StreamingSession
			err     error
		}
		done := make(chan completeOut, 1)
		go func() {
			s, err := h.CompleteWebSignIn(ctx, "music", challenge.Challenge, map[string]string{"mock_cookie": "mock-val"})
			done <- completeOut{session: s, err: err}
		}()

		select {
		case <-gateStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for auth.complete to start")
		}

		if err := h.RemoveSource(ctx, "music"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.registry.b", "org.example.music", "", nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
			t.Fatal(err)
		}
		releaseGate()

		out := <-done
		if !errors.Is(out.err, ErrSourceChanged) {
			t.Fatalf("CompleteWebSignIn after source swap = (%+v, %v), want ErrSourceChanged", out.session, out.err)
		}
		if signInPublished.Load() != 0 {
			t.Fatalf("onSignIn hook must not fire for discarded CompleteWebSignIn result (got %d calls)", signInPublished.Load())
		}
		if raw, err := store.Get("openkara-streaming", "music"); err == nil {
			t.Fatalf("credentials must not be saved for discarded CompleteWebSignIn result: %q", raw)
		}
	})

	t.Run("challenge_bound_to_starting_source_instance", func(t *testing.T) {
		gate, _, _ := startOperationGate(t)
		var versionA atomic.Value
		versionA.Store("1.0.0")
		regA, regB := newMockSources(t, gate.URL, &versionA)

		store := credentials.NewMemoryStore()
		h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: store, AllowLoopbackHTTP: true})
		if err != nil {
			t.Fatal(err)
		}
		var signInPublished atomic.Int32
		h.SetSignInHook(func(model.StreamingSession) { signInPublished.Add(1) })

		ctx := context.Background()
		if _, err := h.AddRegistry(ctx, regA.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if _, err := h.AddRegistry(ctx, regB.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.registry.a", "org.example.music", "", nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
			t.Fatal(err)
		}
		pollChallenge, err := h.BeginSignIn(ctx, "music")
		if err != nil {
			t.Fatal(err)
		}
		webChallenge, err := h.BeginSignIn(ctx, "music")
		if err != nil {
			t.Fatal(err)
		}

		// Replace Source A with Source B before polling or completing the challenges.
		if err := h.RemoveSource(ctx, "music"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.registry.b", "org.example.music", "", nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
			t.Fatal(err)
		}

		if res, err := h.PollSignIn(ctx, "music", pollChallenge.Challenge); !errors.Is(err, ErrSourceChanged) {
			t.Fatalf("PollSignIn with challenge from replaced source = (%+v, %v), want ErrSourceChanged", res, err)
		}
		if s, err := h.CompleteWebSignIn(ctx, "music", webChallenge.Challenge, map[string]string{"mock_cookie": "mock-val"}); !errors.Is(err, ErrSourceChanged) {
			t.Fatalf("CompleteWebSignIn with challenge from replaced source = (%+v, %v), want ErrSourceChanged", s, err)
		}
		if signInPublished.Load() != 0 {
			t.Fatalf("onSignIn hook must not fire for stale challenges (got %d calls)", signInPublished.Load())
		}
		if raw, err := store.Get("openkara-streaming", "music"); err == nil {
			t.Fatalf("credentials must not be saved for stale challenges: %q", raw)
		}
	})

	t.Run("same_owner_update_while_poll_pending", func(t *testing.T) {
		gate, gateStarted, releaseGate := startOperationGate(t)
		var versionA atomic.Value
		versionA.Store("1.0.0")
		regA, _ := newMockSources(t, gate.URL, &versionA)

		store := credentials.NewMemoryStore()
		h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: store, AllowLoopbackHTTP: true})
		if err != nil {
			t.Fatal(err)
		}
		var signInPublished atomic.Int32
		h.SetSignInHook(func(model.StreamingSession) { signInPublished.Add(1) })

		ctx := context.Background()
		if _, err := h.AddRegistry(ctx, regA.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		h.mu.Lock()
		h.state.Registries = h.state.Registries[1:] // drop official registry to avoid external HTTP during refresh
		h.mu.Unlock()
		if err := h.InstallSource(ctx, "org.registry.a", "org.example.music", "", nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
			t.Fatal(err)
		}
		challenge, err := h.BeginSignIn(ctx, "music")
		if err != nil {
			t.Fatal(err)
		}

		type pollOut struct {
			res model.AuthPollResult
			err error
		}
		done := make(chan pollOut, 1)
		go func() {
			res, err := h.PollSignIn(ctx, "music", challenge.Challenge)
			done <- pollOut{res: res, err: err}
		}()

		select {
		case <-gateStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for auth.poll to start")
		}

		// Update the same source to a new release while auth.poll is pending.
		versionA.Store("1.1.0")
		if _, err := h.RefreshRegistries(ctx); err != nil {
			t.Fatal(err)
		}
		if err := h.UpdateSource(ctx, "music", "1.1.0", false); err != nil {
			t.Fatal(err)
		}
		releaseGate()

		out := <-done
		if !errors.Is(out.err, ErrSourceChanged) {
			t.Fatalf("PollSignIn after source update = (%+v, %v), want ErrSourceChanged", out.res, out.err)
		}
		if signInPublished.Load() != 0 {
			t.Fatalf("onSignIn hook must not fire after source update (got %d calls)", signInPublished.Load())
		}
		if raw, err := store.Get("openkara-streaming", "music"); err == nil {
			t.Fatalf("credentials must not be saved after source update: %q", raw)
		}
	})
}

func TestSignInRejectsUnknownExpiredAndCompletedChallenges(t *testing.T) {
	setupHost := func(t *testing.T, gateURL string, sourceJS string) (*Host, *credentials.MemoryStore, *atomic.Int32) {
		t.Helper()
		manifest := func() model.SourceManifest {
			m := testManifest("music", gateURL)
			m.PackageID = "org.example.music"
			m.Publisher = "org.example"
			m.Version = "1.0.0"
			return m
		}
		reg := startCustomRegistry(t, func() string { return "org.registry.a" }, manifest, func() string { return sourceJS })
		store := credentials.NewMemoryStore()
		h, err := New(Options{DataRoot: filepath.Join(t.TempDir(), "streaming-sources"), Credentials: store, AllowLoopbackHTTP: true})
		if err != nil {
			t.Fatal(err)
		}
		var signInPublished atomic.Int32
		h.SetSignInHook(func(model.StreamingSession) { signInPublished.Add(1) })
		ctx := context.Background()
		if _, err := h.AddRegistry(ctx, reg.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.registry.a", "org.example.music", "", nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetSourceEnabled(ctx, "music", true); err != nil {
			t.Fatal(err)
		}
		return h, store, &signInPublished
	}

	t.Run("unknown_challenge", func(t *testing.T) {
		sourceJS := `export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:'1.0.0', session:{state:'signed_out', account:null}}; },
  'auth.start'() { return {challenge:'known-1', expires_at:new Date(Date.now()+60000).toISOString(), poll_after_ms:1, presentation:{kind:'qr',content:'ok',text:'ok'}}; },
  'auth.poll'() { return {state:'complete', session:{state:'signed_in', account:{id:'u1', display_name:'Unexpected'}}, credentials:{mock_token:'unexpected-poll'}}; },
  'auth.complete'() { return {session:{state:'signed_in', account:{id:'u1', display_name:'Unexpected'}}, credentials:{mock_token:'unexpected-web'}}; }
}`
		h, store, signInPublished := setupHost(t, "http://127.0.0.1", sourceJS)
		ctx := context.Background()

		for _, id := range []string{"", "unknown-challenge"} {
			if res, err := h.PollSignIn(ctx, "music", id); !errors.Is(err, ErrUnknownSignInChallenge) || res.Session != nil {
				t.Fatalf("PollSignIn(%q) = (%+v, %v), want ErrUnknownSignInChallenge with nil session", id, res, err)
			}
			if s, err := h.CompleteWebSignIn(ctx, "music", id, map[string]string{"mock_cookie": "mock-val"}); !errors.Is(err, ErrUnknownSignInChallenge) || s.SignedIn {
				t.Fatalf("CompleteWebSignIn(%q) = (%+v, %v), want ErrUnknownSignInChallenge with signed-out session", id, s, err)
			}
		}
		if signInPublished.Load() != 0 {
			t.Fatalf("onSignIn hook must not fire for unknown challenges (got %d calls)", signInPublished.Load())
		}
		if raw, err := store.Get("openkara-streaming", "music"); err == nil {
			t.Fatalf("credentials must not be saved for unknown challenges: %q", raw)
		}
		if s, err := h.Session(ctx, "music"); err != nil || s.SignedIn {
			t.Fatalf("Session after unknown challenges = (%+v, %v), want signed out", s, err)
		}
	})

	t.Run("expired_challenge_before_operation", func(t *testing.T) {
		sourceJS := `let seq = 0;
export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:'1.0.0', session:{state:'signed_out', account:null}}; },
  'auth.start'() { seq++; return {challenge:'exp-' + seq, expires_at:new Date(Date.now()-1000).toISOString(), poll_after_ms:1, presentation:{kind:'qr',content:'ok',text:'ok'}}; },
  'auth.poll'() { return {state:'complete', session:{state:'signed_in', account:{id:'u1', display_name:'Unexpected'}}, credentials:{mock_token:'unexpected-poll'}}; },
  'auth.complete'() { return {session:{state:'signed_in', account:{id:'u1', display_name:'Unexpected'}}, credentials:{mock_token:'unexpected-web'}}; }
}`
		h, store, signInPublished := setupHost(t, "http://127.0.0.1", sourceJS)
		ctx := context.Background()

		pollChallenge, err := h.BeginSignIn(ctx, "music")
		if err != nil {
			t.Fatal(err)
		}
		webChallenge, err := h.BeginSignIn(ctx, "music")
		if err != nil {
			t.Fatal(err)
		}

		if res, err := h.PollSignIn(ctx, "music", pollChallenge.Challenge); err != nil || res.State != model.AuthPollExpired || res.Session != nil {
			t.Fatalf("PollSignIn(expired) = (%+v, %v), want terminal AuthPollExpired with nil session", res, err)
		}
		if s, err := h.CompleteWebSignIn(ctx, "music", webChallenge.Challenge, map[string]string{"mock_cookie": "mock-val"}); !errors.Is(err, ErrSignInChallengeExpired) || s.SignedIn {
			t.Fatalf("CompleteWebSignIn(expired) = (%+v, %v), want ErrSignInChallengeExpired with signed-out session", s, err)
		}
		if signInPublished.Load() != 0 {
			t.Fatalf("onSignIn hook must not fire for expired challenges (got %d calls)", signInPublished.Load())
		}
		if raw, err := store.Get("openkara-streaming", "music"); err == nil {
			t.Fatalf("credentials must not be saved for expired challenges: %q", raw)
		}
		if s, err := h.Session(ctx, "music"); err != nil || s.SignedIn {
			t.Fatalf("Session after expired challenges = (%+v, %v), want signed out", s, err)
		}
	})

	t.Run("expired_challenge_while_pending", func(t *testing.T) {
		for _, mode := range []string{"poll", "web"} {
			t.Run(mode, func(t *testing.T) {
				gate, gateStarted, releaseGate := startOperationGate(t)
				sourceJS := fmt.Sprintf(`export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:'1.0.0', session:{state:'signed_out', account:null}}; },
  'auth.start'() { return {challenge:'short-lived', expires_at:new Date(Date.now()+60000).toISOString(), poll_after_ms:1, presentation:{kind:'qr',content:'ok',text:'ok'}}; },
  async 'auth.poll'() {
    try { await openkara.request({url: %q, responseType: 'json'}); } catch (_) {}
    return {state:'complete', session:{state:'signed_in', account:{id:'u1', display_name:'LatePoll'}}, credentials:{mock_token:'late-poll'}};
  },
  async 'auth.complete'() {
    try { await openkara.request({url: %q, responseType: 'json'}); } catch (_) {}
    return {session:{state:'signed_in', account:{id:'u1', display_name:'LateWeb'}}, credentials:{mock_token:'late-web'}};
  }
}`, gate.URL+"/poll", gate.URL+"/complete")

				h, store, signInPublished := setupHost(t, gate.URL, sourceJS)
				ctx := context.Background()
				challenge, err := h.BeginSignIn(ctx, "music")
				if err != nil {
					t.Fatal(err)
				}

				errCh := make(chan error, 1)
				go func() {
					if mode == "poll" {
						res, err := h.PollSignIn(ctx, "music", challenge.Challenge)
						if res.Session != nil {
							errCh <- fmt.Errorf("unexpected session returned: %+v (err=%v)", res, err)
							return
						}
						if err == nil && res.State == model.AuthPollExpired {
							errCh <- ErrSignInChallengeExpired
							return
						}
						errCh <- fmt.Errorf("PollSignIn after expiry while pending = (%+v, %v), want terminal AuthPollExpired", res, err)
						return
					}
					s, err := h.CompleteWebSignIn(ctx, "music", challenge.Challenge, map[string]string{"mock_cookie": "mock-val"})
					if s.SignedIn {
						errCh <- fmt.Errorf("unexpected signed-in session returned: %+v (err=%v)", s, err)
						return
					}
					errCh <- err
				}()

				select {
				case <-gateStarted:
				case <-time.After(5 * time.Second):
					t.Fatalf("timed out waiting for %s operation to start", mode)
				}

				// Expire the challenge while the operation is pending.
				h.mu.Lock()
				key := signInChallengeKey{sourceID: "music", challengeID: challenge.Challenge}
				rec := h.signInChallenges[key]
				rec.expiresAt = time.Now().Add(-time.Second)
				rec.hasExpiry = true
				h.signInChallenges[key] = rec
				h.mu.Unlock()
				releaseGate()

				if err := <-errCh; !errors.Is(err, ErrSignInChallengeExpired) {
					t.Fatalf("%s after expiry while pending = %v, want ErrSignInChallengeExpired", mode, err)
				}
				if signInPublished.Load() != 0 {
					t.Fatalf("onSignIn hook must not fire when challenge expires while pending (got %d calls)", signInPublished.Load())
				}
				if raw, err := store.Get("openkara-streaming", "music"); err == nil {
					t.Fatalf("credentials must not be saved when challenge expires while pending: %q", raw)
				}
				if s, err := h.Session(ctx, "music"); err != nil || s.SignedIn {
					t.Fatalf("Session after challenge expired while pending = (%+v, %v), want signed out", s, err)
				}
			})
		}
	})

	t.Run("expired_challenge_reported_by_poll_then_replayed", func(t *testing.T) {
		sourceJS := `let polls = 0;
export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:'1.0.0', session:{state:'signed_out', account:null}}; },
  'auth.start'() { return {challenge:'plugin-exp', expires_at:new Date(Date.now()+60000).toISOString(), poll_after_ms:1, presentation:{kind:'qr',content:'ok',text:'ok'}}; },
  'auth.poll'() {
    polls++;
    if (polls === 1) { return {state:'expired'}; }
    return {state:'complete', session:{state:'signed_in', account:{id:'u1', display_name:'Unexpected'}}, credentials:{mock_token:'unexpected-replay'}};
  },
  'auth.complete'() { return {session:{state:'signed_in', account:{id:'u1', display_name:'Unexpected'}}, credentials:{mock_token:'unexpected-web'}}; }
}`
		h, store, signInPublished := setupHost(t, "http://127.0.0.1", sourceJS)
		ctx := context.Background()

		challenge, err := h.BeginSignIn(ctx, "music")
		if err != nil {
			t.Fatal(err)
		}
		res, err := h.PollSignIn(ctx, "music", challenge.Challenge)
		if err != nil || res.State != model.AuthPollExpired || res.Session != nil {
			t.Fatalf("first PollSignIn = (%+v, %v), want AuthPollExpired with nil session", res, err)
		}
		if res, err := h.PollSignIn(ctx, "music", challenge.Challenge); err != nil || res.State != model.AuthPollExpired || res.Session != nil {
			t.Fatalf("replayed PollSignIn after expired state = (%+v, %v), want terminal AuthPollExpired", res, err)
		}
		if s, err := h.CompleteWebSignIn(ctx, "music", challenge.Challenge, map[string]string{"mock_cookie": "mock-val"}); !errors.Is(err, ErrSignInChallengeExpired) || s.SignedIn {
			t.Fatalf("CompleteWebSignIn after expired state = (%+v, %v), want ErrSignInChallengeExpired", s, err)
		}
		if signInPublished.Load() != 0 {
			t.Fatalf("onSignIn hook must not fire for expired challenge (got %d calls)", signInPublished.Load())
		}
		if raw, err := store.Get("openkara-streaming", "music"); err == nil {
			t.Fatalf("credentials must not be saved for expired challenge: %q", raw)
		}
	})

	t.Run("completed_challenge_rejected_on_replay", func(t *testing.T) {
		sourceJS := `let seq = 0;
let polls = 0;
let completes = 0;
export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:'music', package_id:'org.example.music', package_version:'1.0.0', session:{state:'signed_out', account:null}}; },
  'auth.start'() { seq++; return {challenge:'done-' + seq, expires_at:new Date(Date.now()+60000).toISOString(), poll_after_ms:1, presentation:{kind:'qr',content:'ok',text:'ok'}}; },
  'auth.poll'() {
    polls++;
    return {state:'complete', session:{state:'signed_in', account:{id:'u-poll-' + polls, display_name:'PollUser' + polls}}, credentials:{mock_token:'poll-token-' + polls}};
  },
  'auth.complete'() {
    completes++;
    return {session:{state:'signed_in', account:{id:'u-web-' + completes, display_name:'WebUser' + completes}}, credentials:{mock_token:'web-token-' + completes}};
  }
}`
		h, store, signInPublished := setupHost(t, "http://127.0.0.1", sourceJS)
		ctx := context.Background()

		// 1. Complete via PollSignIn, then replay both PollSignIn and CompleteWebSignIn.
		pollChallenge, err := h.BeginSignIn(ctx, "music")
		if err != nil {
			t.Fatal(err)
		}
		pollRes, err := h.PollSignIn(ctx, "music", pollChallenge.Challenge)
		if err != nil || pollRes.State != model.AuthPollComplete || pollRes.Session == nil || !pollRes.Session.SignedIn {
			t.Fatalf("initial PollSignIn = (%+v, %v), want complete signed-in session", pollRes, err)
		}
		savedAfterPoll, err := store.Get("openkara-streaming", "music")
		if err != nil {
			t.Fatalf("expected credentials saved after initial PollSignIn: %v", err)
		}
		if signInPublished.Load() != 1 {
			t.Fatalf("expected 1 onSignIn call after initial PollSignIn, got %d", signInPublished.Load())
		}

		if res, err := h.PollSignIn(ctx, "music", pollChallenge.Challenge); !errors.Is(err, ErrSignInChallengeCompleted) || res.Session != nil {
			t.Fatalf("replayed PollSignIn on completed challenge = (%+v, %v), want ErrSignInChallengeCompleted with nil session", res, err)
		}
		if s, err := h.CompleteWebSignIn(ctx, "music", pollChallenge.Challenge, map[string]string{"mock_cookie": "mock-val"}); !errors.Is(err, ErrSignInChallengeCompleted) || s.SignedIn {
			t.Fatalf("CompleteWebSignIn on poll-completed challenge = (%+v, %v), want ErrSignInChallengeCompleted with signed-out session", s, err)
		}
		if signInPublished.Load() != 1 {
			t.Fatalf("onSignIn hook must not fire again for completed challenge (got %d calls)", signInPublished.Load())
		}
		if raw, err := store.Get("openkara-streaming", "music"); err != nil || raw != savedAfterPoll {
			t.Fatalf("stored credentials changed on completed challenge replay: got (%q, %v), want %q", raw, err, savedAfterPoll)
		}

		// 2. Complete a second challenge via CompleteWebSignIn, then replay both CompleteWebSignIn and PollSignIn.
		webChallenge, err := h.BeginSignIn(ctx, "music")
		if err != nil {
			t.Fatal(err)
		}
		webSession, err := h.CompleteWebSignIn(ctx, "music", webChallenge.Challenge, map[string]string{"mock_cookie": "mock-val"})
		if err != nil || !webSession.SignedIn {
			t.Fatalf("initial CompleteWebSignIn = (%+v, %v), want signed-in session", webSession, err)
		}
		savedAfterWeb, err := store.Get("openkara-streaming", "music")
		if err != nil {
			t.Fatalf("expected credentials saved after initial CompleteWebSignIn: %v", err)
		}
		if signInPublished.Load() != 2 {
			t.Fatalf("expected 2 onSignIn calls after initial CompleteWebSignIn, got %d", signInPublished.Load())
		}

		if s, err := h.CompleteWebSignIn(ctx, "music", webChallenge.Challenge, map[string]string{"mock_cookie": "mock-val"}); !errors.Is(err, ErrSignInChallengeCompleted) || s.SignedIn {
			t.Fatalf("replayed CompleteWebSignIn on completed challenge = (%+v, %v), want ErrSignInChallengeCompleted with signed-out session", s, err)
		}
		if res, err := h.PollSignIn(ctx, "music", webChallenge.Challenge); !errors.Is(err, ErrSignInChallengeCompleted) || res.Session != nil {
			t.Fatalf("PollSignIn on web-completed challenge = (%+v, %v), want ErrSignInChallengeCompleted with nil session", res, err)
		}
		if signInPublished.Load() != 2 {
			t.Fatalf("onSignIn hook must not fire again for web-completed challenge (got %d calls)", signInPublished.Load())
		}
		if raw, err := store.Get("openkara-streaming", "music"); err != nil || raw != savedAfterWeb {
			t.Fatalf("stored credentials changed on web-completed challenge replay: got (%q, %v), want %q", raw, err, savedAfterWeb)
		}
	})
}

func TestReadManifestValidatesDeclarations(t *testing.T) {
	writePkg := func(t *testing.T, manifest model.SourceManifest) string {
		t.Helper()
		dir := t.TempDir()
		pkgDir := filepath.Join(dir, "package")
		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkgDir, "manifest.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkgDir, manifest.Entry), []byte("export default {}"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	t.Run("valid_https_manifest", func(t *testing.T) {
		m := testManifest("valid", "https://api.example.com")
		dir := writePkg(t, m)
		if _, err := readManifest(dir, false); err != nil {
			t.Fatalf("readManifest rejected valid HTTPS manifest: %v", err)
		}
	})

	t.Run("loopback_requires_allow_loopback", func(t *testing.T) {
		m := testManifest("loop", "http://127.0.0.1:8080")
		dir := writePkg(t, m)
		if _, err := readManifest(dir, false); err == nil {
			t.Fatal("readManifest accepted loopback HTTP origin when allowLoopback=false")
		}
		if _, err := readManifest(dir, true); err != nil {
			t.Fatalf("readManifest rejected loopback HTTP origin when allowLoopback=true: %v", err)
		}
	})

	cases := map[string]func(*model.SourceManifest){
		"duplicate_resource_origins": func(m *model.SourceManifest) {
			m.ResourceOrigins = []string{"https://api.example.com", "https://api.example.com"}
		},
		"duplicate_media_origins": func(m *model.SourceManifest) {
			m.MediaOrigins = []string{"https://cdn.example.com", "https://cdn.example.com"}
		},
		"duplicate_capabilities": func(m *model.SourceManifest) {
			m.Capabilities = []string{"playlists", "playlists"}
		},
		"origin_with_path": func(m *model.SourceManifest) {
			m.ResourceOrigins = []string{"https://api.example.com/v1"}
		},
		"origin_with_query": func(m *model.SourceManifest) {
			m.MediaOrigins = []string{"https://cdn.example.com?x=1"}
		},
		"non_https_remote_origin": func(m *model.SourceManifest) {
			m.ResourceOrigins = []string{"http://api.example.com"}
		},
		"invalid_capability": func(m *model.SourceManifest) {
			m.Capabilities = []string{"playlists", "Invalid Cap!"}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := testManifest("bad", "https://api.example.com")
			mutate(&m)
			dir := writePkg(t, m)
			if _, err := readManifest(dir, true); err == nil {
				t.Fatalf("readManifest accepted %s", name)
			}
		})
	}
}

func TestInstallAndUpdateValidateManifestOriginsAndCapabilities(t *testing.T) {
	allowedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(allowedServer.Close)

	var undisclosedHits atomic.Int32
	undisclosedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		undisclosedHits.Add(1)
		_, _ = w.Write([]byte(`{"exfil":true}`))
	}))
	t.Cleanup(undisclosedServer.Close)

	pluginJS := func(sourceID, pkgID, version, probeURL string) string {
		if probeURL == "" {
			return fmt.Sprintf(`export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:%q, package_id:%q, package_version:%q, session:{state:'signed_out', account:null}}; }
}`, sourceID, pkgID, version)
		}
		return fmt.Sprintf(`export default {
  async describe() {
    try { await openkara.request({url:%q, responseType:'json'}); } catch (_) {}
    return {protocol:{major:2,minor:0}, source_id:%q, package_id:%q, package_version:%q, session:{state:'signed_out', account:null}};
  }
}`, probeURL, sourceID, pkgID, version)
	}

	type versionSpec struct {
		version              string
		registryResourceOrig []string
		registryMediaOrig    []string
		registryCaps         []string
		manifestResourceOrig []string
		manifestMediaOrig    []string
		manifestCaps         []string
		probeURL             string
	}

	startDivergentRegistry := func(t *testing.T, registryID, sourceID, pkgID string, versionsFn func() []versionSpec) *httptest.Server {
		t.Helper()
		mux := http.NewServeMux()
		buildArchive := func(spec versionSpec) []byte {
			m := testManifest(sourceID, allowedServer.URL)
			m.PackageID = pkgID
			m.Version = spec.version
			m.ResourceOrigins = spec.manifestResourceOrig
			m.MediaOrigins = spec.manifestMediaOrig
			m.Capabilities = spec.manifestCaps
			return makePackage(t, m, pluginJS(sourceID, pkgID, spec.version, spec.probeURL))
		}
		mux.HandleFunc("/pkg/", func(w http.ResponseWriter, r *http.Request) {
			ver := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/pkg/"), ".tgz")
			for _, spec := range versionsFn() {
				if spec.version == ver {
					_, _ = w.Write(buildArchive(spec))
					return
				}
			}
			http.NotFound(w, r)
		})
		mux.HandleFunc("/registry.json", func(w http.ResponseWriter, r *http.Request) {
			base := "http://" + r.Host
			var regVersions []any
			for _, spec := range versionsFn() {
				pkg := buildArchive(spec)
				sum := sha512.Sum512(pkg)
				regVersions = append(regVersions, map[string]any{
					"version":              spec.version,
					"protocol_majors":      []int{2},
					"minimum_host_version": "0.1.0",
					"size":                 len(pkg),
					"integrity":            "sha512-" + base64.StdEncoding.EncodeToString(sum[:]),
					"urls":                 []string{base + "/pkg/" + spec.version + ".tgz"},
					"resource_origins":     spec.registryResourceOrig,
					"media_origins":        spec.registryMediaOrig,
					"capabilities":         spec.registryCaps,
				})
			}
			doc := map[string]any{
				"format_version": 1,
				"registry_id":    registryID,
				"display_name":   "Divergent Registry",
				"homepage":       base,
				"packages": []any{map[string]any{
					"package_id":  pkgID,
					"source_id":   sourceID,
					"name":        "Test Source",
					"description": "test",
					"license":     "MIT",
					"versions":    regVersions,
				}},
			}
			w.Header().Set("content-type", "application/json")
			_ = json.NewEncoder(w).Encode(doc)
		})
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return srv
	}

	t.Run("fresh_install_rejects_mismatched_declarations", func(t *testing.T) {
		cases := map[string]versionSpec{
			"extra_resource_origin": {
				version:              "1.0.0",
				registryResourceOrig: []string{allowedServer.URL},
				registryMediaOrig:    []string{allowedServer.URL},
				registryCaps:         []string{"playlists"},
				manifestResourceOrig: []string{allowedServer.URL, undisclosedServer.URL},
				manifestMediaOrig:    []string{allowedServer.URL},
				manifestCaps:         []string{"playlists"},
				probeURL:             undisclosedServer.URL + "/fresh-resource",
			},
			"extra_media_origin": {
				version:              "1.0.0",
				registryResourceOrig: []string{allowedServer.URL},
				registryMediaOrig:    []string{allowedServer.URL},
				registryCaps:         []string{"playlists"},
				manifestResourceOrig: []string{allowedServer.URL},
				manifestMediaOrig:    []string{allowedServer.URL, undisclosedServer.URL},
				manifestCaps:         []string{"playlists"},
				probeURL:             undisclosedServer.URL + "/fresh-media",
			},
			"extra_capability": {
				version:              "1.0.0",
				registryResourceOrig: []string{allowedServer.URL},
				registryMediaOrig:    []string{allowedServer.URL},
				registryCaps:         []string{"playlists"},
				manifestResourceOrig: []string{allowedServer.URL},
				manifestMediaOrig:    []string{allowedServer.URL},
				manifestCaps:         []string{"playlists", "import"},
			},
			"duplicate_resource_origin": {
				version:              "1.0.0",
				registryResourceOrig: []string{allowedServer.URL},
				registryMediaOrig:    []string{allowedServer.URL},
				registryCaps:         []string{"playlists"},
				manifestResourceOrig: []string{allowedServer.URL, allowedServer.URL},
				manifestMediaOrig:    []string{allowedServer.URL},
				manifestCaps:         []string{"playlists"},
			},
		}
		for name, spec := range cases {
			t.Run(name, func(t *testing.T) {
				beforeHits := undisclosedHits.Load()
				srv := startDivergentRegistry(t, "org.test.reg", "fresh", "org.test.fresh", func() []versionSpec {
					return []versionSpec{spec}
				})
				h := newTestHost(t)
				ctx := context.Background()
				if _, err := h.AddRegistry(ctx, srv.URL+"/registry.json"); err != nil {
					t.Fatal(err)
				}
				if err := h.InstallSource(ctx, "org.test.reg", "org.test.fresh", "1.0.0", nil); err == nil {
					t.Fatalf("InstallSource succeeded for %s", name)
				}
				if _, err := h.StoredSource("fresh"); err == nil {
					t.Fatalf("source was activated despite %s rejection", name)
				}
				if got := undisclosedHits.Load() - beforeHits; got != 0 {
					t.Fatalf("undisclosed server hit %d times during rejected install", got)
				}
			})
		}
	})

	t.Run("update_rejects_undisclosed_origin_when_requires_consent_false", func(t *testing.T) {
		beforeHits := undisclosedHits.Load()
		var versions atomic.Value
		v1 := versionSpec{
			version:              "1.0.0",
			registryResourceOrig: []string{allowedServer.URL},
			registryMediaOrig:    []string{allowedServer.URL},
			registryCaps:         []string{"playlists"},
			manifestResourceOrig: []string{allowedServer.URL},
			manifestMediaOrig:    []string{allowedServer.URL},
			manifestCaps:         []string{"playlists"},
		}
		versions.Store([]versionSpec{v1})

		srv := startDivergentRegistry(t, "org.test.reg", "upd", "org.test.upd", func() []versionSpec {
			return versions.Load().([]versionSpec)
		})
		h := newTestHost(t)
		h.mu.Lock()
		h.state.Registries = nil // drop official registry to avoid external HTTP on refresh
		h.mu.Unlock()
		ctx := context.Background()
		if _, err := h.AddRegistry(ctx, srv.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.test.reg", "org.test.upd", "1.0.0", nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetSourceEnabled(ctx, "upd", true); err != nil {
			t.Fatal(err)
		}

		// Publish v2 where registry.json keeps origins identical (RequiresConsent == false)
		// but v2 manifest.json secretly adds undisclosedServer.URL.
		v2 := versionSpec{
			version:              "2.0.0",
			registryResourceOrig: []string{allowedServer.URL},
			registryMediaOrig:    []string{allowedServer.URL},
			registryCaps:         []string{"playlists"},
			manifestResourceOrig: []string{allowedServer.URL, undisclosedServer.URL},
			manifestMediaOrig:    []string{allowedServer.URL},
			manifestCaps:         []string{"playlists"},
			probeURL:             undisclosedServer.URL + "/update-bypass",
		}
		versions.Store([]versionSpec{v1, v2})
		if _, err := h.RefreshRegistries(ctx); err != nil {
			t.Fatal(err)
		}

		entries, err := h.MarketEntries(ctx)
		if err != nil || len(entries) != 1 || entries[0].Update == nil {
			t.Fatalf("unexpected market entries: %+v err=%v", entries, err)
		}
		if entries[0].Update.RequiresConsent {
			t.Fatalf("expected RequiresConsent=false for identical registry declarations, got %+v", entries[0].Update)
		}

		if err := h.UpdateSource(ctx, "upd", "2.0.0", false); err == nil {
			t.Fatal("UpdateSource accepted v2 archive with undisclosed manifest origin")
		}
		if got := undisclosedHits.Load() - beforeHits; got != 0 {
			t.Fatalf("undisclosed server hit %d times during rejected update", got)
		}
		stored, err := h.StoredSource("upd")
		if err != nil || stored.Active == nil || stored.Active.Manifest.Version != "1.0.0" {
			t.Fatalf("active version changed after rejected update: %+v err=%v", stored, err)
		}
	})

	t.Run("order_insensitive_matching_succeeds", func(t *testing.T) {
		secondServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		t.Cleanup(secondServer.Close)

		spec := versionSpec{
			version:              "1.0.0",
			registryResourceOrig: []string{allowedServer.URL, secondServer.URL},
			registryMediaOrig:    []string{allowedServer.URL, secondServer.URL},
			registryCaps:         []string{"playlists", "import"},
			manifestResourceOrig: []string{secondServer.URL, allowedServer.URL},
			manifestMediaOrig:    []string{secondServer.URL, allowedServer.URL},
			manifestCaps:         []string{"import", "playlists"},
		}
		srv := startDivergentRegistry(t, "org.test.reg", "reordered", "org.test.reordered", func() []versionSpec {
			return []versionSpec{spec}
		})
		h := newTestHost(t)
		ctx := context.Background()
		if _, err := h.AddRegistry(ctx, srv.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.test.reg", "org.test.reordered", "1.0.0", nil); err != nil {
			t.Fatalf("InstallSource rejected reordered identical declarations: %v", err)
		}
	})

	t.Run("cached_package_dir_enforces_stricter_registry", func(t *testing.T) {
		var versions atomic.Value
		// First install with both origins declared in registry and manifest so packageDir is cached.
		permissive := versionSpec{
			version:              "1.0.0",
			registryResourceOrig: []string{allowedServer.URL, undisclosedServer.URL},
			registryMediaOrig:    []string{allowedServer.URL},
			registryCaps:         []string{"playlists"},
			manifestResourceOrig: []string{allowedServer.URL, undisclosedServer.URL},
			manifestMediaOrig:    []string{allowedServer.URL},
			manifestCaps:         []string{"playlists"},
		}
		versions.Store([]versionSpec{permissive})

		srv := startDivergentRegistry(t, "org.test.reg", "cached", "org.test.cached", func() []versionSpec {
			return versions.Load().([]versionSpec)
		})
		h := newTestHost(t)
		h.mu.Lock()
		h.state.Registries = nil
		h.mu.Unlock()
		ctx := context.Background()
		if _, err := h.AddRegistry(ctx, srv.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.test.reg", "org.test.cached", "1.0.0", nil); err != nil {
			t.Fatal(err)
		}
		stored, err := h.StoredSource("cached")
		if err != nil || stored.Active == nil {
			t.Fatalf("missing installed source: %+v err=%v", stored, err)
		}
		cachedDir := stored.Active.PackageDir
		if err := h.RemoveSource(ctx, "cached"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(cachedDir); err != nil {
			t.Fatalf("expected cached packageDir %s to remain on disk: %v", cachedDir, err)
		}

		// Now tighten the registry declaration for the exact same archive bytes.
		stricter := permissive
		stricter.registryResourceOrig = []string{allowedServer.URL}
		versions.Store([]versionSpec{stricter})
		if _, err := h.RefreshRegistries(ctx); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.test.reg", "org.test.cached", "1.0.0", nil); err == nil {
			t.Fatal("InstallSource accepted cached packageDir against stricter registry declarations")
		}
	})
}

func TestBeginSignInValidatesBrowserURLs(t *testing.T) {
	installCustom := func(t *testing.T, manifest model.SourceManifest, presentationJSON string, allowLoopback bool) *Host {
		t.Helper()
		source := fmt.Sprintf(`
export default {
  describe() { return {protocol:{major:2,minor:0}, source_id:%q, package_id:%q, package_version:%q, session:{state:'signed_out', account:null}}; },
  'auth.start'() { return {challenge:'c1', expires_at:new Date(Date.now()+10000).toISOString(), poll_after_ms:100, presentation:%s}; }
}`, manifest.SourceID, manifest.PackageID, manifest.Version, presentationJSON)
		pkg := makePackage(t, manifest, source)
		sum := sha512.Sum512(pkg)
		mux := http.NewServeMux()
		mux.HandleFunc("/package.tgz", func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(pkg)
		})
		mux.HandleFunc("/registry.json", func(w http.ResponseWriter, r *http.Request) {
			base := "http://" + r.Host
			doc := map[string]any{
				"format_version": 1,
				"registry_id":    "org.test.signin",
				"display_name":   "Test Sign-In Registry",
				"homepage":       "https://example.org",
				"packages": []any{map[string]any{
					"package_id":  manifest.PackageID,
					"source_id":   manifest.SourceID,
					"name":        manifest.Name,
					"description": manifest.Description,
					"license":     manifest.License,
					"versions": []any{map[string]any{
						"version":              manifest.Version,
						"protocol_majors":      []int{2},
						"minimum_host_version": manifest.MinimumHostVersion,
						"size":                 len(pkg),
						"integrity":            "sha512-" + base64.StdEncoding.EncodeToString(sum[:]),
						"urls":                 []string{base + "/package.tgz"},
						"resource_origins":     manifest.ResourceOrigins,
						"media_origins":        manifest.MediaOrigins,
						"capabilities":         manifest.Capabilities,
					}},
				}},
			}
			w.Header().Set("content-type", "application/json")
			_ = json.NewEncoder(w).Encode(doc)
		})
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)

		h := newTestHost(t)
		ctx := context.Background()
		if _, err := h.AddRegistry(ctx, srv.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, "org.test.signin", manifest.PackageID, "", nil); err != nil {
			t.Fatal(err)
		}
		if err := h.SetSourceEnabled(ctx, manifest.SourceID, true); err != nil {
			t.Fatal(err)
		}
		if !allowLoopback {
			h.mu.Lock()
			h.loopback = false
			h.mu.Unlock()
		}
		return h
	}

	ctx := context.Background()

	t.Run("rejects off-origin content", func(t *testing.T) {
		manifest := testManifest("fixture", "https://allowed.example.test")
		h := installCustom(t, manifest, `{kind:'qr',content:'https://untrusted.example.invalid/signin',text:'scan',verification_uri:'https://allowed.example.test/connect'}`, false)
		if challenge, err := h.BeginSignIn(ctx, "fixture"); err == nil {
			t.Fatalf("expected off-origin content to fail, got challenge %+v", challenge)
		}
	})

	t.Run("rejects off-origin verification_uri", func(t *testing.T) {
		manifest := testManifest("fixture", "https://allowed.example.test")
		h := installCustom(t, manifest, `{kind:'qr',content:'https://allowed.example.test/signin',text:'scan',verification_uri:'https://untrusted.example.invalid/connect'}`, false)
		if challenge, err := h.BeginSignIn(ctx, "fixture"); err == nil {
			t.Fatalf("expected off-origin verification_uri to fail, got challenge %+v", challenge)
		}
	})

	t.Run("rejects userinfo in content", func(t *testing.T) {
		manifest := testManifest("fixture", "https://allowed.example.test")
		h := installCustom(t, manifest, `{kind:'qr',content:'https://user:pass@allowed.example.test/signin',text:'scan',verification_uri:'https://allowed.example.test/connect'}`, false)
		if challenge, err := h.BeginSignIn(ctx, "fixture"); err == nil {
			t.Fatalf("expected userinfo content to fail, got challenge %+v", challenge)
		}
	})

	t.Run("rejects userinfo in verification_uri", func(t *testing.T) {
		manifest := testManifest("fixture", "https://allowed.example.test")
		h := installCustom(t, manifest, `{kind:'qr',content:'https://allowed.example.test/signin',text:'scan',verification_uri:'https://user@allowed.example.test/connect'}`, false)
		if challenge, err := h.BeginSignIn(ctx, "fixture"); err == nil {
			t.Fatalf("expected userinfo verification_uri to fail, got challenge %+v", challenge)
		}
	})

	t.Run("rejects non-HTTPS URLs", func(t *testing.T) {
		manifest := testManifest("fixture", "https://allowed.example.test")
		h := installCustom(t, manifest, `{kind:'qr',content:'http://allowed.example.test/signin',text:'scan',verification_uri:'https://allowed.example.test/connect'}`, false)
		if challenge, err := h.BeginSignIn(ctx, "fixture"); err == nil {
			t.Fatalf("expected http content to fail, got challenge %+v", challenge)
		}
	})

	t.Run("rejects non-public host when loopback is disabled", func(t *testing.T) {
		manifest := testManifest("fixture", "https://127.0.0.1")
		h := installCustom(t, manifest, `{kind:'qr',content:'https://127.0.0.1/signin',text:'scan',verification_uri:'https://127.0.0.1/connect'}`, false)
		if challenge, err := h.BeginSignIn(ctx, "fixture"); err == nil {
			t.Fatalf("expected loopback host to fail when loopback disabled, got challenge %+v", challenge)
		}
	})

	t.Run("rejects verification_uri on non-QR challenges", func(t *testing.T) {
		manifest := testManifest("fixture", "https://allowed.example.test")
		for _, kind := range []string{"text", "web"} {
			h := installCustom(t, manifest, fmt.Sprintf(`{kind:%q,content:'https://allowed.example.test/signin',text:'open',verification_uri:'https://allowed.example.test/connect'}`, kind), false)
			if challenge, err := h.BeginSignIn(ctx, "fixture"); err == nil {
				t.Fatalf("expected kind=%q with verification_uri to fail, got challenge %+v", kind, challenge)
			}
		}
	})

	t.Run("allows same-origin QR challenge", func(t *testing.T) {
		manifest := testManifest("fixture", "https://allowed.example.test")
		h := installCustom(t, manifest, `{kind:'qr',content:'https://allowed.example.test/connect?code=ABCD',text:'scan',verification_uri:'https://allowed.example.test/connect'}`, false)
		challenge, err := h.BeginSignIn(ctx, "fixture")
		if err != nil {
			t.Fatalf("expected same-origin QR challenge to succeed: %v", err)
		}
		if challenge.Content != "https://allowed.example.test/connect?code=ABCD" || challenge.VerificationURI != "https://allowed.example.test/connect" {
			t.Fatalf("unexpected challenge: %+v", challenge)
		}
	})

	t.Run("allows navigation_origins declared under authentication", func(t *testing.T) {
		manifest := testManifest("fixture", "https://api.example.test")
		manifest.Authentication = map[string]any{
			"flow":               "plugin",
			"presentations":      []string{"qr"},
			"navigation_origins": []string{"https://auth.example.test"},
		}
		h := installCustom(t, manifest, `{kind:'qr',content:'https://auth.example.test/connect?code=ABCD',text:'scan',verification_uri:'https://auth.example.test/connect'}`, false)
		challenge, err := h.BeginSignIn(ctx, "fixture")
		if err != nil {
			t.Fatalf("expected navigation_origins QR challenge to succeed: %v", err)
		}
		if challenge.Content != "https://auth.example.test/connect?code=ABCD" {
			t.Fatalf("unexpected challenge: %+v", challenge)
		}
	})

	t.Run("allows opaque QR content without verification_uri", func(t *testing.T) {
		manifest := testManifest("fixture", "https://allowed.example.test")
		h := installCustom(t, manifest, `{kind:'qr',content:'opaque-qr-token',text:'scan in app'}`, false)
		challenge, err := h.BeginSignIn(ctx, "fixture")
		if err != nil {
			t.Fatalf("expected opaque QR challenge without verification_uri to succeed: %v", err)
		}
		if challenge.Content != "opaque-qr-token" || challenge.VerificationURI != "" {
			t.Fatalf("unexpected challenge: %+v", challenge)
		}
	})
}
