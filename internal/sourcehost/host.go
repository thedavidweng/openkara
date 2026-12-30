package sourcehost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type Options struct {
	DataRoot    string
	HTTP        HTTPDoer
	Credentials credentials.Store
	NativeMedia *nativemedia.Registry
	// AllowLoopbackHTTP is for tests and development registries. Remote HTTP is otherwise rejected.
	AllowLoopbackHTTP bool
}

type installingPackage struct {
	RegistryID string
	Package    registryPackage
}

var (
	ErrSourceChanged            = errors.New("source changed while operation was pending")
	ErrUnknownSignInChallenge   = errors.New("unknown sign-in challenge")
	ErrSignInChallengeExpired   = errors.New("sign-in challenge expired")
	ErrSignInChallengeCompleted = errors.New("sign-in challenge already completed")
)

var (
	registryIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
	sourceIDPattern   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	capabilityPattern = regexp.MustCompile(`^[a-z0-9_]{1,32}(:[a-z0-9_.-]{1,32})?$`)
	licensePattern    = regexp.MustCompile(`^[A-Za-z0-9 .:+()\-]{1,256}$`)
	semverPattern     = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-.*)?$`)
)

type sourceIdentity struct {
	generation   uint64
	ownerBinding string
	registryID   string
	packageDir   string
	archiveSHA   string
	version      string
	packageID    string
}

type sourceInstance struct {
	sourceID   string
	generation uint64
	stored     storedSource
	runtime    *pluginRuntime
}

func (i sourceInstance) identity() sourceIdentity {
	id := sourceIdentity{
		generation:   i.generation,
		ownerBinding: i.stored.OwnerBinding,
		registryID:   i.stored.RegistryID,
	}
	if i.stored.Active != nil {
		id.packageDir = i.stored.Active.PackageDir
		id.archiveSHA = i.stored.Active.ArchiveSHA256
		id.version = i.stored.Active.Manifest.Version
		id.packageID = i.stored.Active.Manifest.PackageID
	}
	return id
}

type Host struct {
	mu sync.RWMutex
	// snapMu guards snapshots, the copy-on-mutation instance records keyed
	// by source generation; it is a leaf lock never held across h.mu.
	snapMu    sync.Mutex
	snapshots map[string]instanceSnapshot
	// refreshing holds a token while a registry refresh runs, so an older
	// snapshot never overwrites a newer refresh's result. Network work stays
	// outside mu.
	refreshing         chan struct{}
	dataRoot           string
	http               HTTPDoer
	mediaTransport     *http.Transport
	credentials        credentials.Store
	nativeMedia        *nativemedia.Registry
	builtins           map[string]BuiltinSource
	onSignIn           func(model.StreamingSession)
	onSnapshot         func(model.StreamingSource)
	accounts           AccountObserver
	loopback           bool
	local              HTTPDoer // for a registry that a source author serves on this computer
	state              hostState
	runtimes           map[string]*pluginRuntime
	sourceGenerations  map[string]uint64
	signInChallenges   map[signInChallengeKey]signInChallengeRecord
	installCancels     map[string]context.CancelFunc
	installingPackages map[string]installingPackage
	installProgress    map[string]model.InstallProgress
	// failedInstalls holds the version whose last install failed, by source.
	failedInstalls map[string]string
	relocating     bool
}

func New(opts Options) (*Host, error) {
	if opts.DataRoot == "" {
		return nil, errors.New("sourcehost: DataRoot is required")
	}
	if opts.Credentials == nil {
		opts.Credentials = credentials.NewMemoryStore()
	}
	if opts.NativeMedia == nil {
		opts.NativeMedia = nativemedia.NewRegistry()
	}
	allowLoopback := func() bool { return opts.AllowLoopbackHTTP }
	mediaTransport := newSecureTransport(allowLoopback)
	if opts.HTTP == nil {
		opts.HTTP = newSecureHTTPClient(mediaTransport, 10*time.Second, nil, false, allowLoopback)
	} else if standard, ok := opts.HTTP.(*http.Client); ok {
		opts.HTTP = WrapSecureHTTPClient(standard, allowLoopback)
	}
	h := &Host{refreshing: make(chan struct{}, 1), dataRoot: opts.DataRoot, http: opts.HTTP, mediaTransport: mediaTransport, credentials: opts.Credentials, nativeMedia: opts.NativeMedia, builtins: map[string]BuiltinSource{}, loopback: opts.AllowLoopbackHTTP, local: newSecureHTTPClient(nil, 10*time.Second, nil, false, func() bool { return true }), runtimes: map[string]*pluginRuntime{}, sourceGenerations: map[string]uint64{}, snapshots: map[string]instanceSnapshot{}, signInChallenges: map[signInChallengeKey]signInChallengeRecord{}, installCancels: map[string]context.CancelFunc{}, installingPackages: map[string]installingPackage{}, installProgress: map[string]model.InstallProgress{}, failedInstalls: map[string]string{}}
	for _, dir := range []string{"packages", "source-storage"} {
		if err := os.MkdirAll(filepath.Join(opts.DataRoot, dir), 0o755); err != nil {
			return nil, err
		}
	}
	if err := h.load(); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *Host) SetSignInHook(hook func(model.StreamingSession)) {
	h.mu.Lock()
	h.onSignIn = hook
	h.mu.Unlock()
}

// AccountObserver learns which account a source serves. It hears of a session
// only when the source has checked it, not when the service was unreachable.
type AccountObserver interface {
	ObserveSession(model.StreamingSession)
	SourceRemoved(sourceID string)
}

// SetAccountObserver must be called before the host serves any source.
func (h *Host) SetAccountObserver(observer AccountObserver) { h.accounts = observer }

func (h *Host) observeSession(session model.StreamingSession) {
	if h.accounts != nil {
		h.accounts.ObserveSession(session)
	}
}

func (h *Host) SetSnapshotHook(hook func(model.StreamingSource)) { h.onSnapshot = hook }

func (h *Host) publishSignIn(session model.StreamingSession) {
	h.observeSession(session)
	h.mu.RLock()
	hook := h.onSignIn
	h.mu.RUnlock()
	if hook != nil {
		hook(session)
	}
}

func (h *Host) bumpSourceGenerationLocked(sourceID string) {
	h.sourceGenerations[sourceID]++
}

func (h *Host) bumpAllSourceGenerationsLocked() {
	seen := map[string]bool{}
	for id := range h.state.Sources {
		h.sourceGenerations[id]++
		seen[id] = true
	}
	for id := range h.sourceGenerations {
		if !seen[id] {
			h.sourceGenerations[id]++
		}
	}
}

func (h *Host) sourceInstanceCurrentLocked(inst sourceInstance) bool {
	if h.relocating {
		return false
	}
	if h.sourceGenerations[inst.sourceID] != inst.generation {
		return false
	}
	current, ok := h.state.Sources[inst.sourceID]
	if !ok || !current.Enabled || current.Active == nil {
		return false
	}
	return sameActiveRelease(current, inst.stored)
}

func (h *Host) sourceInstanceCurrent(inst sourceInstance) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.sourceInstanceCurrentLocked(inst)
}

func (h *Host) setInstallProgress(sourceID, phase string, completed uint64, total *uint64) {
	h.mu.Lock()
	h.installProgress[sourceID] = model.InstallProgress{Phase: phase, Completed: completed, Total: total}
	snapshot := h.streamingSourceLocked(sourceID, h.state.Sources[sourceID])
	hook := h.onSnapshot
	h.mu.Unlock()
	if hook != nil {
		hook(snapshot)
	}
}

func (h *Host) finishInstall(sourceID string) {
	h.mu.Lock()
	delete(h.installCancels, sourceID)
	delete(h.installingPackages, sourceID)
	delete(h.installProgress, sourceID)
	_, visible := h.state.Sources[sourceID]
	snapshot := h.streamingSourceLocked(sourceID, h.state.Sources[sourceID])
	hook := h.onSnapshot
	h.mu.Unlock()
	if visible && hook != nil {
		hook(snapshot)
	}
}

func (h *Host) client() HTTPDoer { return h.http }

func validRemoteURL(rawurl string, allowLoopback bool) bool {
	u, err := url.Parse(rawurl)
	if err != nil {
		return false
	}
	return validatePluginURL(u, allowLoopback) == nil
}

func (h *Host) fetchBytes(ctx context.Context, rawurl string, limit int64) ([]byte, error) {
	return h.fetchBytesProgress(ctx, rawurl, limit, nil)
}

type downloadProgressReader struct {
	reader   io.Reader
	report   func(uint64)
	complete uint64
}

func (r *downloadProgressReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.complete += uint64(n)
		if r.report != nil {
			r.report(r.complete)
		}
	}
	return n, err
}

func (h *Host) fetchBytesProgress(ctx context.Context, rawurl string, limit int64, report func(uint64)) ([]byte, error) {
	client := h.client()
	if localURL(rawurl) && !h.loopback {
		client = h.local
	} else if !validRemoteURL(rawurl, h.loopback) {
		return nil, errors.New("URL must be HTTPS")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "OpenKara/"+hostVersion)
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return io.ReadAll(io.LimitReader(&downloadProgressReader{reader: res.Body, report: report}, limit+1))
}
