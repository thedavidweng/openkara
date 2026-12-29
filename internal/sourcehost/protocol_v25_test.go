package sourcehost

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

type testNativeBackend struct {
	name string
	data []byte
}

func (b testNativeBackend) Name() string { return b.name }

func (b testNativeBackend) Open(ctx context.Context, req nativemedia.OpenRequest) (nativemedia.Object, error) {
	return nativemedia.NewProgressiveReader(ctx, nativemedia.ProgressiveOptions{
		MemoryOnly: true,
		Meta:       nativemedia.Meta{ContentType: "audio/mp4", FileExtension: "m4a", Codec: "aac", SizeBytes: int64(len(b.data))},
	}, func(_ context.Context, write func([]byte) error) error {
		return write(b.data)
	})
}

func serveCustomRegistry(t *testing.T, manifest model.SourceManifest, source string, minMinor uint32) (*httptest.Server, string) {
	t.Helper()
	pkg := makePackage(t, manifest, source)
	sum := sha512.Sum512(pkg)
	registryID := "org.test.v25"
	mux := http.NewServeMux()
	mux.HandleFunc("/package.tgz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(pkg)
	})
	mux.HandleFunc("/registry.json", func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		doc := map[string]any{
			"format_version": 1,
			"registry_id":    registryID,
			"display_name":   "V25 Test Registry",
			"homepage":       "https://example.org",
			"packages": []any{map[string]any{
				"package_id":  manifest.PackageID,
				"source_id":   manifest.SourceID,
				"name":        manifest.Name,
				"description": manifest.Description,
				"license":     manifest.License,
				"versions": []any{map[string]any{
					"version":                manifest.Version,
					"protocol_majors":        manifest.Protocol.Majors,
					"protocol_minimum_minor": minMinor,
					"minimum_host_version":   manifest.MinimumHostVersion,
					"size":                   len(pkg),
					"integrity":              "sha512-" + base64.StdEncoding.EncodeToString(sum[:]),
					"urls":                   []string{base + "/package.tgz"},
					"resource_origins":       manifest.ResourceOrigins,
					"media_origins":          manifest.MediaOrigins,
					"capabilities":           manifest.Capabilities,
					"optional_capabilities":  manifest.OptionalCapabilities,
				}},
			}},
		}
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server, registryID
}

func TestProtocolFailClosedOnUnknownCapabilityOrHigherMinor(t *testing.T) {
	ctx := context.Background()
	src := conformanceSource("")

	t.Run("unknown required native_media backend", func(t *testing.T) {
		manifest := testManifest("fixture", "http://127.0.0.1")
		manifest.Capabilities = append(manifest.Capabilities, "native_media:unregistered")
		server, regID := serveCustomRegistry(t, manifest, src, 0)
		h := newTestHost(t)
		if _, err := h.AddRegistry(ctx, server.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, regID, manifest.PackageID, "", nil); err == nil {
			t.Fatal("expected install to fail closed on unregistered native_media backend")
		}
	})

	t.Run("broad native_media capability without backend name fails closed", func(t *testing.T) {
		manifest := testManifest("fixture", "http://127.0.0.1")
		manifest.Capabilities = append(manifest.Capabilities, "native_media")
		server, regID := serveCustomRegistry(t, manifest, src, 0)
		h := newTestHost(t)
		if _, err := h.AddRegistry(ctx, server.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, regID, manifest.PackageID, "", nil); err == nil {
			t.Fatal("expected install to fail closed on broad native_media capability")
		}
	})

	t.Run("unsupported minimum_minor fails closed", func(t *testing.T) {
		manifest := testManifest("fixture", "http://127.0.0.1")
		manifest.Protocol.MinimumMinor = protocolMinor + 1
		server, regID := serveCustomRegistry(t, manifest, src, protocolMinor+1)
		h := newTestHost(t)
		if _, err := h.AddRegistry(ctx, server.URL+"/registry.json"); err != nil {
			t.Fatal(err)
		}
		if err := h.InstallSource(ctx, regID, manifest.PackageID, "", nil); err == nil {
			t.Fatal("expected install to fail closed when minimum_minor exceeds host")
		}
	})
}

func TestProtocolNegotiationOffersHostCapabilitiesAndOptionalCapabilitiesPass(t *testing.T) {
	ctx := context.Background()
	src := `let seenOffer = null;
export default {
  describe(offer) {
    seenOffer = offer;
    return {protocol:{major:2,minor:5}, source_id:'fixture', package_id:'org.test.fixture', package_version:'1.0.0', session:{state:'signed_out',account:null}};
  },
  offer() { return seenOffer; }
}`
	manifest := testManifest("fixture", "http://127.0.0.1")
	manifest.Protocol.Minor = 5
	manifest.Protocol.MinimumMinor = 5
	manifest.Capabilities = append(manifest.Capabilities, "native_media:fixture", "playback_events")
	manifest.OptionalCapabilities = []string{"native_media:future_backend"}

	server, regID := serveCustomRegistry(t, manifest, src, 5)
	h := newTestHost(t)
	if err := h.RegisterNativeMedia(testNativeBackend{name: "fixture", data: []byte("audio-bytes")}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.AddRegistry(ctx, server.URL+"/registry.json"); err != nil {
		t.Fatal(err)
	}
	if err := h.InstallSource(ctx, regID, manifest.PackageID, "", nil); err != nil {
		t.Fatalf("install failed: %v", err)
	}
	if err := h.SetSourceEnabled(ctx, "fixture", true); err != nil {
		t.Fatal(err)
	}

	var offer struct {
		ProtocolMinor    uint32   `json:"protocol_minor"`
		HostCapabilities []string `json:"host_capabilities"`
	}
	if err := h.CallSource(ctx, "fixture", "offer", nil, &offer); err != nil {
		t.Fatal(err)
	}
	if offer.ProtocolMinor != protocolMinor {
		t.Fatalf("offer.ProtocolMinor = %d, want %d", offer.ProtocolMinor, protocolMinor)
	}
	foundNative := false
	for _, capName := range offer.HostCapabilities {
		if capName == "native_media:fixture" {
			foundNative = true
		}
	}
	if !foundNative {
		t.Fatalf("host_capabilities missing native_media:fixture: %v", offer.HostCapabilities)
	}

	// Authorized native backend opens cleanly.
	obj, err := h.OpenNativeMedia(ctx, nativemedia.OpenRequest{SourceID: "fixture", Backend: "fixture", Ref: "track:1"})
	if err != nil {
		t.Fatalf("OpenNativeMedia: %v", err)
	}
	defer obj.Close()
	got, err := io.ReadAll(obj)
	if err != nil || string(got) != "audio-bytes" {
		t.Fatalf("read native media = (%q, %v)", got, err)
	}

	// Undeclared backend is rejected even if registered on host.
	if err := h.RegisterNativeMedia(testNativeBackend{name: "other", data: []byte("secret")}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.OpenNativeMedia(ctx, nativemedia.OpenRequest{SourceID: "fixture", Backend: "other", Ref: "track:1"}); err == nil {
		t.Fatal("expected undeclared native media backend to be rejected")
	}
}

func TestValidateExtensionsAndIdentities(t *testing.T) {
	validExt := map[string]json.RawMessage{
		"org.openkara.applemusic": json.RawMessage(`{"catalog_id":"1440857781","library_id":"i.xxx","cloud_status":"matched"}`),
	}
	if err := ValidateExtensions(validExt); err != nil {
		t.Fatalf("expected valid extension, got %v", err)
	}

	badExts := []map[string]json.RawMessage{
		{"applemusic": json.RawMessage(`{}`)},
		{"org.openkara.applemusic": json.RawMessage(`{"media_user_token":"secret"}`)},
		{"org.openkara.applemusic": json.RawMessage(`{"note":"https://cdn.example/a?X-Amz-Signature=deadbeef"}`)},
		{"org.openkara.applemusic": json.RawMessage(`{"big":"` + strings.Repeat("x", MaxExtensionBytes) + `"}`)},
	}
	for i, ext := range badExts {
		if err := ValidateExtensions(ext); err == nil {
			t.Fatalf("case %d: expected extension validation error", i)
		}
	}

	storefront := "jp"
	if err := ValidateTrackIdentities([]model.TrackIdentity{
		{Kind: "catalog", Value: "1440857781", Storefront: &storefront},
		{Kind: "library", Value: "i.abc123"},
		{Kind: "org.openkara.applemusic", Value: "ulid-99"},
	}); err != nil {
		t.Fatalf("expected valid identities, got %v", err)
	}
	for _, bad := range []model.TrackIdentity{
		{Kind: "bad", Value: "1"},
		{Kind: "catalog", Value: "https://example.com/track"},
		{Kind: "library", Value: "media-user-token=abc"},
	} {
		if err := ValidateTrackIdentities([]model.TrackIdentity{bad}); err == nil {
			t.Fatalf("expected identity %+v to fail validation", bad)
		}
	}
}
