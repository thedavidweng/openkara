package sourcehost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

const nativeMediaCapabilityPrefix = "native_media:"

var coreCapabilities = map[string]bool{
	"search":          true,
	"liked_tracks":    true,
	"playlists":       true,
	"playlist_tracks": true,
	"track_details":   true,
	"preview":         true,
	"import":          true,
	"offline":         true,
	"lyrics":          true,
	"similar_tracks":  true,
	"like_tracks":     true,
	"playback_events": true,
	"media_resolve":   true,
	"resolve_video":   true,
	"video":           true,
}

// BuiltinSource is a host-native music source (such as the built-in iTunes
// Library) that participates in the same catalog, sign-in, and media pipelines
// as installed plugin sources without coming from a registry.
type BuiltinSource interface {
	SourceID() string
	Descriptor(ctx context.Context) model.StreamingSource
	SetEnabled(ctx context.Context, enabled bool) error
	Call(ctx context.Context, method string, params any, out any) error
	Session(ctx context.Context) (model.StreamingSession, error)
	BeginSignIn(ctx context.Context) (model.SignInChallenge, error)
	CompleteWebSignIn(ctx context.Context, challengeID string, cookieCredentials map[string]string) (model.StreamingSession, error)
	CancelSignIn(ctx context.Context, challengeID string) error
	SignOut(ctx context.Context) error
}

func (h *Host) RegisterBuiltin(source BuiltinSource) error {
	if source == nil || !validSourceID(source.SourceID()) {
		return errors.New("sourcehost: invalid built-in source")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	id := source.SourceID()
	if _, exists := h.builtins[id]; exists {
		return fmt.Errorf("sourcehost: built-in source %q already registered", id)
	}
	h.builtins[id] = source
	return nil
}

func (h *Host) builtinFor(sourceID string) BuiltinSource {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.builtins[sourceID]
}

func (h *Host) NativeMedia() *nativemedia.Registry {
	return h.nativeMedia
}

func (h *Host) RegisterNativeMedia(backend nativemedia.Backend) error {
	return h.nativeMedia.Register(backend)
}

func (h *Host) supportedCapability(capability string) bool {
	if coreCapabilities[capability] {
		return true
	}
	if strings.HasPrefix(capability, nativeMediaCapabilityPrefix) {
		backend := strings.TrimPrefix(capability, nativeMediaCapabilityPrefix)
		return nativemedia.ValidBackendName(backend) && h.nativeMedia != nil && h.nativeMedia.Has(backend)
	}
	return false
}

func (h *Host) allCapabilitiesSupported(capabilities []string) bool {
	for _, capability := range capabilities {
		if !h.supportedCapability(capability) {
			return false
		}
	}
	return true
}

func (h *Host) hostCapabilities() []string {
	caps := make([]string, 0, len(coreCapabilities)+4)
	for capName := range coreCapabilities {
		caps = append(caps, capName)
	}
	if h.nativeMedia != nil {
		for _, backend := range h.nativeMedia.Names() {
			caps = append(caps, nativeMediaCapabilityPrefix+backend)
		}
	}
	slices.Sort(caps)
	return caps
}

func manifestDeclaresCapability(manifest *model.SourceManifest, capability string) bool {
	if manifest == nil {
		return false
	}
	return slices.Contains(manifest.Capabilities, capability) || slices.Contains(manifest.OptionalCapabilities, capability)
}

// SourceAllowsNativeBackend checks that sourceID is enabled, its manifest
// explicitly declares exact capability native_media:<backend>, and the host
// registered that backend at startup.
func (h *Host) SourceAllowsNativeBackend(sourceID, backend string) bool {
	if !nativemedia.ValidBackendName(backend) || h.nativeMedia == nil || !h.nativeMedia.Has(backend) {
		return false
	}
	needed := nativeMediaCapabilityPrefix + backend
	if builtin := h.builtinFor(sourceID); builtin != nil {
		desc := builtin.Descriptor(context.Background())
		return desc.Enabled && manifestDeclaresCapability(desc.Manifest, needed)
	}
	h.mu.RLock()
	stored, ok := h.state.Sources[sourceID]
	h.mu.RUnlock()
	if !ok || !stored.Enabled || stored.Active == nil {
		return false
	}
	return manifestDeclaresCapability(&stored.Active.Manifest, needed)
}

// OpenNativeMedia opens a host-registered native media backend after enforcing
// that the requesting source explicitly declared exact capability access.
func (h *Host) OpenNativeMedia(ctx context.Context, req nativemedia.OpenRequest) (nativemedia.Object, error) {
	if !h.SourceAllowsNativeBackend(req.SourceID, req.Backend) {
		return nil, newProtocolError("unsupported_operation", fmt.Sprintf("Source %q is not authorized for native media backend %q.", req.SourceID, req.Backend))
	}
	return h.nativeMedia.Open(ctx, req)
}
