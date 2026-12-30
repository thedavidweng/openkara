//go:build darwin

package apple

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const musicKitDylibEnv = "OPENKARA_MUSICKIT_DYLIB"

type darwinMusicKitBridge struct {
	mu        sync.Mutex
	loaded    bool
	loadErr   error
	statusFn  func() int32
	authFn    func(ignoreCache int32) uintptr
	refreshFn func(ignoreCache int32) uintptr
	freeFn    func(ptr uintptr)
}

var (
	sharedMusicKitBridgeOnce sync.Once
	sharedMusicKitBridge     MusicKitBridge
)

func defaultMusicKitBridge() MusicKitBridge {
	sharedMusicKitBridgeOnce.Do(func() {
		sharedMusicKitBridge = &darwinMusicKitBridge{}
	})
	return sharedMusicKitBridge
}

func musicKitDylibPath() (path string, override bool) {
	if env := strings.TrimSpace(os.Getenv(musicKitDylibEnv)); env != "" {
		if st, err := os.Stat(env); err == nil && !st.IsDir() {
			return env, true
		}
	}
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		candidate := filepath.Join(filepath.Dir(exe), "..", "Resources", "musickit", "libopenkara_musickit.dylib")
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, false
		}
	}
	return "", false
}

func macOSBundleProvisionedForMusicKit() bool {
	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		return false
	}
	clsNSBundle := objc.GetClass("NSBundle")
	clsNSString := objc.GetClass("NSString")
	if clsNSBundle == 0 || clsNSString == 0 {
		return false
	}
	mainBundle := objc.ID(clsNSBundle).Send(objc.RegisterName("mainBundle"))
	if mainBundle == 0 {
		return false
	}
	usageKey := objc.ID(clsNSString).Send(objc.RegisterName("stringWithUTF8String:"), "NSAppleMusicUsageDescription")
	if mainBundle.Send(objc.RegisterName("objectForInfoDictionaryKey:"), usageKey) == 0 {
		return false
	}
	bundlePathID := mainBundle.Send(objc.RegisterName("bundlePath"))
	bundlePath := darwinGoStringFromNS(bundlePathID)
	if bundlePath == "" {
		return false
	}
	profilePath := filepath.Join(bundlePath, "Contents", "embedded.provisionprofile")
	st, err := os.Stat(profilePath)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func darwinNativePointer(address uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&address))
}

func darwinGoStringFromC(ptr uintptr) string {
	if ptr == 0 {
		return ""
	}
	var length int
	for *(*byte)(darwinNativePointer(ptr + uintptr(length))) != 0 {
		length++
		if length > 1<<20 {
			break
		}
	}
	return string(unsafe.Slice((*byte)(darwinNativePointer(ptr)), length))
}

func darwinGoStringFromNS(id objc.ID) string {
	if id == 0 {
		return ""
	}
	ptr := uintptr(id.Send(objc.RegisterName("UTF8String")))
	return darwinGoStringFromC(ptr)
}

func (b *darwinMusicKitBridge) Available() bool {
	path, override := musicKitDylibPath()
	if path == "" {
		return false
	}
	if !override && !macOSBundleProvisionedForMusicKit() {
		return false
	}
	return b.ensureLoaded(path) == nil
}

func (b *darwinMusicKitBridge) ensureLoaded(path string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.loaded {
		return b.loadErr
	}
	b.loaded = true
	handle, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		b.loadErr = fmt.Errorf("apple: load MusicKit bridge: %w", err)
		return b.loadErr
	}
	purego.RegisterLibFunc(&b.statusFn, handle, "openkara_musickit_status")
	purego.RegisterLibFunc(&b.authFn, handle, "openkara_musickit_authorize")
	purego.RegisterLibFunc(&b.refreshFn, handle, "openkara_musickit_refresh")
	purego.RegisterLibFunc(&b.freeFn, handle, "openkara_musickit_free")
	return nil
}

func (b *darwinMusicKitBridge) Status() MusicKitStatus {
	path, _ := musicKitDylibPath()
	if path == "" || b.ensureLoaded(path) != nil {
		return MusicKitUnsupported
	}
	switch b.statusFn() {
	case 0:
		return MusicKitNotDetermined
	case 1:
		return MusicKitDenied
	case 2:
		return MusicKitRestricted
	case 3:
		return MusicKitAuthorized
	default:
		return MusicKitNotDetermined
	}
}

type rawMusicKitPayload struct {
	Status          string `json:"status"`
	DeveloperToken  string `json:"developer_token"`
	UserToken       string `json:"user_token"`
	Storefront      string `json:"storefront"`
	CanPlayCatalog  bool   `json:"can_play_catalog"`
	HasCloudLibrary bool   `json:"has_cloud_library"`
	Error           string `json:"error"`
}

func parseMusicKitPayload(raw string) (*MusicKitSession, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("apple: empty MusicKit bridge response")
	}
	var payload rawMusicKitPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, fmt.Errorf("apple: decode MusicKit bridge response: %w", err)
	}
	sess := &MusicKitSession{
		Status:          MusicKitStatus(payload.Status),
		DeveloperToken:  strings.TrimSpace(payload.DeveloperToken),
		UserToken:       strings.TrimSpace(payload.UserToken),
		Storefront:      strings.ToLower(strings.TrimSpace(payload.Storefront)),
		CanPlayCatalog:  payload.CanPlayCatalog,
		HasCloudLibrary: payload.HasCloudLibrary,
	}
	if payload.Error != "" {
		return sess, fmt.Errorf("apple: MusicKit: %s", payload.Error)
	}
	return sess, nil
}

func (b *darwinMusicKitBridge) callAuth(fn func(int32) uintptr, ignoreCache bool) (*MusicKitSession, error) {
	flag := int32(0)
	if ignoreCache {
		flag = 1
	}
	ptr := fn(flag)
	if ptr == 0 {
		return nil, errors.New("apple: MusicKit bridge returned null")
	}
	defer b.freeFn(ptr)
	return parseMusicKitPayload(darwinGoStringFromC(ptr))
}

func (b *darwinMusicKitBridge) Authorize(ignoreCache bool) (*MusicKitSession, error) {
	if !b.Available() {
		return nil, ErrUnsupported
	}
	return b.callAuth(b.authFn, ignoreCache)
}

func (b *darwinMusicKitBridge) Refresh(ignoreCache bool) (*MusicKitSession, error) {
	if !b.Available() {
		return nil, ErrUnsupported
	}
	return b.callAuth(b.refreshFn, ignoreCache)
}
