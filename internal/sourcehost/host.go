package sourcehost

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type Options struct {
	DataRoot    string
	HTTP        HTTPDoer
	Credentials credentials.Store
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

type signInChallengeKey struct {
	sourceID    string
	challengeID string
}

type signInChallengeState uint8

const (
	signInChallengePending signInChallengeState = iota
	signInChallengeCompleted
	signInChallengeExpired
	signInChallengeCancelled
)

type signInChallengeRecord struct {
	identity  sourceIdentity
	expiresAt time.Time
	hasExpiry bool
	state     signInChallengeState
}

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
	// refreshMu serializes registry refreshes, so an older snapshot never
	// overwrites a newer refresh's result. Network work stays outside mu.
	refreshMu          sync.Mutex
	dataRoot           string
	http               HTTPDoer
	mediaTransport     *http.Transport
	credentials        credentials.Store
	onSignIn           func(model.StreamingSession)
	onSnapshot         func(model.StreamingSource)
	loopback           bool
	state              hostState
	runtimes           map[string]*pluginRuntime
	sourceGenerations  map[string]uint64
	signInChallenges   map[signInChallengeKey]signInChallengeRecord
	installCancels     map[string]context.CancelFunc
	installingPackages map[string]installingPackage
	installProgress    map[string]model.InstallProgress
	relocating         bool
}

func New(opts Options) (*Host, error) {
	if opts.DataRoot == "" {
		return nil, errors.New("sourcehost: DataRoot is required")
	}
	if opts.Credentials == nil {
		opts.Credentials = credentials.NewMemoryStore()
	}
	mediaTransport := newMediaTransport(opts.AllowLoopbackHTTP)
	if opts.HTTP == nil {
		opts.HTTP = &http.Client{
			Timeout:   10 * time.Second,
			Transport: mediaTransport,
		}
	}
	h := &Host{dataRoot: opts.DataRoot, http: opts.HTTP, mediaTransport: mediaTransport, credentials: opts.Credentials, loopback: opts.AllowLoopbackHTTP, runtimes: map[string]*pluginRuntime{}, sourceGenerations: map[string]uint64{}, signInChallenges: map[signInChallengeKey]signInChallengeRecord{}, installCancels: map[string]context.CancelFunc{}, installingPackages: map[string]installingPackage{}, installProgress: map[string]model.InstallProgress{}}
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

func (h *Host) SetSnapshotHook(hook func(model.StreamingSource)) { h.onSnapshot = hook }

func (h *Host) publishSignIn(session model.StreamingSession) {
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

func (h *Host) statePath() string { return filepath.Join(h.dataRoot, "state.json") }

func (h *Host) load() error {
	h.state = hostState{Generation: 4, Sources: map[string]storedSource{}}
	legacySlots := map[string][]string{}
	data, err := os.ReadFile(h.statePath())
	if err == nil {
		var probe struct {
			Generation *int `json:"generation"`
		}
		if err := json.Unmarshal(data, &probe); err != nil {
			return fmt.Errorf("sourcehost state: %w", err)
		}
		if probe.Generation == nil || *probe.Generation < 4 {
			var err error
			legacySlots, err = h.adoptTauriState(data)
			if err != nil {
				return fmt.Errorf("sourcehost state: %w", err)
			}
		} else if err := json.Unmarshal(data, &h.state); err != nil {
			return fmt.Errorf("sourcehost state: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if h.state.Sources == nil {
		h.state.Sources = map[string]storedSource{}
	}
	foundOfficial := false
	for i := range h.state.Registries {
		if h.state.Registries[i].URL == OfficialRegistryURL {
			h.state.Registries[i].Official = true
			h.state.Registries[i].RegistryID = OfficialRegistryID
			foundOfficial = true
		}
	}
	if !foundOfficial {
		h.state.Registries = append([]registryEntry{{URL: OfficialRegistryURL, RegistryID: OfficialRegistryID, Official: true}}, h.state.Registries...)
	}
	// Older builds could save several URLs that published the same registry
	// ID. Keeping both deadlocks refreshes (each rejects the other as an
	// identity conflict) without any way to remove just one, so drop later
	// duplicates at startup. Both entries already served the same ID, so this
	// picks no new owner — it only removes redundant aliases.
	{
		seenIDs := map[string]bool{}
		kept := h.state.Registries[:0]
		for _, entry := range h.state.Registries {
			if registryBound(entry) && entry.RegistryID != "" {
				if seenIDs[entry.RegistryID] {
					continue
				}
				seenIDs[entry.RegistryID] = true
			}
			kept = append(kept, entry)
		}
		h.state.Registries = kept
	}
	h.restoreRegistryCacheLocked()
	h.retireNodeInstallsLocked()
	h.repairInstalledPackagesLocked(legacySlots)
	h.activateStagedLocked()
	if err := h.saveLocked(); err != nil {
		return err
	}
	removeTauriNodeFiles(h.dataRoot)
	return nil
}

func (h *Host) saveLocked() error {
	data, err := json.MarshalIndent(h.state, "", "  ")
	if err != nil {
		return err
	}
	tmp := h.statePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, h.statePath())
}

func (h *Host) client() HTTPDoer { return h.http }

func registryKey(rawurl string) string {
	sum := sha256.Sum256([]byte(rawurl))
	return hex.EncodeToString(sum[:8])
}

func validRemoteURL(rawurl string, allowLoopback bool) bool {
	u, err := url.Parse(rawurl)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return false
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if privateIP(ip) {
			return allowLoopback && ip.IsLoopback()
		}
		return true
	}
	if u.Scheme == "https" {
		return true
	}
	if !allowLoopback {
		return false
	}
	return host == "localhost"
}

func validateRemoteEndpoint(u *url.URL, allowLoopback bool) error {
	host := u.Hostname()
	if host == "" {
		return errors.New("remote URL has no host")
	}
	blocked := func(ip net.IP) bool {
		return privateIP(ip) && !(allowLoopback && ip.IsLoopback())
	}
	if ip := net.ParseIP(host); ip != nil {
		if blocked(ip) {
			return errors.New("remote URL resolves to a non-public address")
		}
		return nil
	}
	addresses, err := lookupIP(host)
	if err != nil {
		return err
	}
	for _, ip := range addresses {
		if blocked(ip) {
			return errors.New("remote URL resolves to a non-public address")
		}
	}
	return nil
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
	if !validRemoteURL(rawurl, h.loopback) {
		return nil, errors.New("URL must be HTTPS")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return nil, err
	}
	if err := validateRemoteEndpoint(req.URL, h.loopback); err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "OpenKara/"+hostVersion)
	client := h.client()
	if standard, ok := client.(*http.Client); ok {
		copy := *standard
		previous := copy.CheckRedirect
		copy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if !validRemoteURL(req.URL.String(), h.loopback) {
				return errors.New("redirect URL must be HTTPS")
			}
			if err := validateRemoteEndpoint(req.URL, h.loopback); err != nil {
				return err
			}
			if previous != nil {
				return previous(req, via)
			}
			return nil
		}
		client = &copy
	}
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

var (
	registryIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
	sourceIDPattern   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	capabilityPattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	licensePattern    = regexp.MustCompile(`^[A-Za-z0-9 .:+()\-]{1,256}$`)
	semverPattern     = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-.*)?$`)
)

func validRegistryID(id string, max int) bool {
	return len(id) <= max && registryIDPattern.MatchString(id)
}
func validSourceID(id string) bool           { return sourceIDPattern.MatchString(id) }
func validCapability(capability string) bool { return capabilityPattern.MatchString(capability) }
func validLicense(license string) bool {
	return strings.TrimSpace(license) != "" && licensePattern.MatchString(license)
}

func uniqueValues[T comparable](values []T) bool {
	seen := map[T]bool{}
	for _, value := range values {
		if seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func validSemver(version string) bool { return semverPattern.MatchString(version) }

func validExactOrigin(raw string, allowLoopback bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	if u.Scheme == "https" {
		return strings.TrimSuffix(raw, "/") == u.Scheme+"://"+u.Host
	}
	return allowLoopback && u.Scheme == "http" && validRemoteURL(raw, true) && strings.TrimSuffix(raw, "/") == u.Scheme+"://"+u.Host
}

func validSHA512SRI(integrity string) bool {
	if !strings.HasPrefix(integrity, "sha512-") {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(integrity, "sha512-"))
	return err == nil && len(decoded) == 64
}

func (h *Host) validateRegistryDocument(doc *registryDocument) error {
	homepage, err := url.Parse(doc.Homepage)
	if err != nil || homepage.Host == "" {
		return errors.New("invalid registry document")
	}
	if homepage.Scheme != "https" && !(h.loopback && homepage.Scheme == "http" && validRemoteURL(doc.Homepage, true)) {
		return errors.New("invalid registry document")
	}
	if doc.FormatVersion != 1 || !validRegistryID(doc.RegistryID, 128) || strings.TrimSpace(doc.DisplayName) == "" || len(doc.Packages) > maxRegistryPackages {
		return errors.New("invalid registry document")
	}
	packageIDs := make([]string, 0, len(doc.Packages))
	for _, pkg := range doc.Packages {
		packageIDs = append(packageIDs, pkg.PackageID)
	}
	if !uniqueValues(packageIDs) {
		return errors.New("invalid registry document")
	}
	for _, pkg := range doc.Packages {
		if !validRegistryID(pkg.PackageID, 128) || !validSourceID(pkg.SourceID) || strings.TrimSpace(pkg.Name) == "" || !validLicense(pkg.License) || len(pkg.Versions) == 0 || len(pkg.Versions) > maxRegistryVersions {
			return errors.New("invalid registry package")
		}
		seenVersions := map[string]bool{}
		for _, version := range pkg.Versions {
			if !validSemver(version.Version) || !validSemver(version.MinimumHostVersion) || len(version.ProtocolMajors) == 0 || !uniqueValues(version.ProtocolMajors) || version.Size == 0 || version.Size > maxPackageBytes || !validSHA512SRI(version.Integrity) || len(version.URLs) == 0 || len(version.URLs) > maxRegistryURLs || seenVersions[version.Version] {
				return errors.New("invalid registry version")
			}
			seenVersions[version.Version] = true
			for _, rawurl := range version.URLs {
				if !validRemoteURL(rawurl, h.loopback) {
					return errors.New("invalid registry version URL")
				}
			}
			if !uniqueValues(version.ResourceOrigins) || !uniqueValues(version.MediaOrigins) || !uniqueValues(version.Capabilities) {
				return errors.New("invalid registry version declarations")
			}
			for _, origin := range append(append([]string(nil), version.ResourceOrigins...), version.MediaOrigins...) {
				if !validExactOrigin(origin, h.loopback) {
					return errors.New("invalid registry origin")
				}
			}
			for _, capability := range version.Capabilities {
				if !validCapability(capability) {
					return errors.New("invalid registry capability")
				}
			}
		}
	}
	return nil
}

var errRegistryIdentity = errors.New("registry identity conflict")

func registryBound(entry registryEntry) bool {
	if entry.Official || entry.Document != nil || entry.RefreshedAt != nil {
		return true
	}
	return entry.RegistryID != "" && entry.RegistryID != registryKey(entry.URL)
}

func validateRegistryIdentity(entry registryEntry, docRegistryID string, others []registryEntry) error {
	if docRegistryID == OfficialRegistryID && (!entry.Official || entry.URL != OfficialRegistryURL) {
		return fmt.Errorf("%w: registry_id %q is reserved for the official registry", errRegistryIdentity, OfficialRegistryID)
	}
	if entry.Official && docRegistryID != OfficialRegistryID {
		return fmt.Errorf("%w: official registry must use registry_id %q", errRegistryIdentity, OfficialRegistryID)
	}
	if registryBound(entry) && docRegistryID != entry.RegistryID {
		return fmt.Errorf("%w: registry_id changed from %q to %q", errRegistryIdentity, entry.RegistryID, docRegistryID)
	}
	for _, other := range others {
		if other.URL != entry.URL && other.RegistryID == docRegistryID {
			return fmt.Errorf("%w: registry_id %q is already registered by another registry", errRegistryIdentity, docRegistryID)
		}
	}
	return nil
}

func (h *Host) refreshOne(ctx context.Context, entry *registryEntry, others []registryEntry) error {
	body, err := h.fetchBytes(ctx, entry.URL, maxRegistryBytes)
	if err == nil && int64(len(body)) > maxRegistryBytes {
		err = errors.New("registry document too large")
	}
	if err == nil {
		var doc registryDocument
		if err = json.Unmarshal(body, &doc); err == nil {
			err = h.validateRegistryDocument(&doc)
		}
		if err == nil {
			if others == nil {
				h.mu.RLock()
				others = append([]registryEntry(nil), h.state.Registries...)
				h.mu.RUnlock()
			}
			err = validateRegistryIdentity(*entry, doc.RegistryID, others)
		}
		if err == nil {
			entry.Document = &doc
			entry.RegistryID = doc.RegistryID
			now := nowMS()
			entry.RefreshedAt = &now
			entry.LastError = nil
			return nil
		}
	}
	entry.LastError = hostError("registry_unavailable", err.Error(), true)
	return err
}

func (h *Host) ListRegistries(ctx context.Context) ([]model.SourceRegistry, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]model.SourceRegistry, 0, len(h.state.Registries))
	for _, entry := range h.state.Registries {
		item := model.SourceRegistry{URL: entry.URL, RegistryID: entry.RegistryID, RefreshedAt: entry.RefreshedAt, LastError: cloneJSON(entry.LastError), Official: entry.Official}
		if entry.Document != nil {
			item.DisplayName = entry.Document.DisplayName
			item.Homepage = entry.Document.Homepage
		} else {
			item.DisplayName = entry.RegistryID
		}
		out = append(out, item)
	}
	return out, nil
}

func (h *Host) AddRegistry(ctx context.Context, rawurl string) ([]model.SourceRegistry, error) {
	if !validRemoteURL(rawurl, h.loopback) {
		return nil, errors.New("registry URL must be HTTPS")
	}
	h.mu.RLock()
	for _, entry := range h.state.Registries {
		if entry.URL == rawurl {
			h.mu.RUnlock()
			return h.ListRegistries(ctx)
		}
	}
	h.mu.RUnlock()
	entry := registryEntry{URL: rawurl, RegistryID: registryKey(rawurl)}
	if err := h.refreshOne(ctx, &entry, nil); errors.Is(err, errRegistryIdentity) {
		return nil, err
	}
	h.mu.Lock()
	for _, existing := range h.state.Registries {
		if existing.URL == rawurl {
			h.mu.Unlock()
			return h.ListRegistries(ctx)
		}
	}
	if entry.Document != nil {
		if err := validateRegistryIdentity(registryEntry{URL: rawurl, RegistryID: registryKey(rawurl)}, entry.Document.RegistryID, h.state.Registries); err != nil {
			h.mu.Unlock()
			return nil, err
		}
	}
	h.state.Registries = append(h.state.Registries, entry)
	_ = h.saveLocked()
	h.mu.Unlock()
	return h.ListRegistries(ctx)
}

func (h *Host) RemoveRegistry(ctx context.Context, registryID string) ([]model.SourceRegistry, error) {
	h.mu.Lock()
	if registryID == OfficialRegistryID {
		h.mu.Unlock()
		return nil, errors.New("official registry cannot be removed")
	}
	kept := h.state.Registries[:0]
	for _, entry := range h.state.Registries {
		if entry.RegistryID != registryID {
			kept = append(kept, entry)
		}
	}
	h.state.Registries = kept
	// Sources installed from this registry keep their owner binding, but they
	// must not carry credentials into a different registry that later reuses
	// the ID: dropping the sign-in here breaks that inheritance chain.
	for sourceID, stored := range h.state.Sources {
		if stored.RegistryID == registryID {
			_ = h.credentials.Delete("openkara-streaming", sourceID)
		}
	}
	_ = h.saveLocked()
	h.mu.Unlock()
	return h.ListRegistries(ctx)
}

func (h *Host) RefreshRegistries(ctx context.Context) ([]model.SourceRegistry, error) {
	h.refreshMu.Lock()
	defer h.refreshMu.Unlock()
	h.mu.RLock()
	snapshot := make([]registryEntry, len(h.state.Registries))
	for i, entry := range h.state.Registries {
		snapshot[i] = cloneJSON(entry)
	}
	h.mu.RUnlock()
	var firstErr error
	for i := range snapshot {
		if err := h.refreshOne(ctx, &snapshot[i], snapshot); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	h.mu.Lock()
	byURL := make(map[string]registryEntry, len(snapshot))
	for _, entry := range snapshot {
		byURL[entry.URL] = entry
	}
	for i := range h.state.Registries {
		if updated, ok := byURL[h.state.Registries[i].URL]; ok {
			if updated.Document != nil {
				if err := validateRegistryIdentity(h.state.Registries[i], updated.Document.RegistryID, h.state.Registries); err != nil {
					h.state.Registries[i].LastError = hostError("registry_unavailable", err.Error(), true)
					if firstErr == nil {
						firstErr = err
					}
					continue
				}
			}
			h.state.Registries[i] = updated
		}
	}
	_ = h.saveLocked()
	h.mu.Unlock()
	list, err := h.ListRegistries(ctx)
	if firstErr != nil {
		return list, firstErr
	}
	return list, err
}

func capabilitiesOf(manifest *model.SourceManifest) model.SourceCapabilities {
	if manifest == nil {
		return model.SourceCapabilities{}
	}
	set := map[string]bool{}
	for _, capability := range manifest.Capabilities {
		set[capability] = true
	}
	return model.SourceCapabilities{
		SignIn:       len(manifest.Authentication) > 0,
		Browse:       set["liked_tracks"] || set["playlists"] || set["track_details"],
		Import:       set["import"] || set["media_resolve"],
		ResolveVideo: set["resolve_video"] || set["video"],
	}
}

func manifestCompatible(manifest *model.SourceManifest) bool {
	return manifest != nil && protocolSupported(manifest.Protocol.Majors) && manifest.Runtime.Kind == runtimeKind && manifest.Runtime.Major == runtimeMajor && compareVersions(hostVersion, manifest.MinimumHostVersion) >= 0
}

func replacementRequired() *model.HostError {
	return &model.HostError{Code: "replacement_required", Message: "This source used the retired Node runtime and was removed. Add a Source Registry, install its replacement, and sign in again."}
}

func (h *Host) streamingSourceLocked(sourceID string, stored storedSource) model.StreamingSource {
	out := model.StreamingSource{SourceID: sourceID, OwnerBinding: stored.OwnerBinding, Enabled: stored.Enabled, PinnedVersion: stored.PinnedVersion, State: model.SourceNotInstalled}
	if stored.RegistryID != "" {
		out.RegistryID = &stored.RegistryID
	}
	if stored.PackageID != "" {
		out.PackageID = &stored.PackageID
	}
	if stored.Active != nil {
		manifest := cloneJSON(stored.Active.Manifest)
		out.Manifest = &manifest
		out.Name = manifest.Name
		out.Description = manifest.Description
		out.License = manifest.License
		out.InstalledVersion = &manifest.Version
		out.Capabilities = capabilitiesOf(&manifest)
		compatible := manifestCompatible(&manifest)
		_, entryErr := manifestEntryPath(stored.Active.PackageDir, manifest.Entry)
		out.State = model.SourceReady
		out.Loaded = compatible && entryErr == nil
		out.Running = compatible && h.runtimes[sourceID] != nil
		if !compatible {
			out.State = model.SourceUpdateRequired
			out.Running = false
		}
		if !stored.Enabled {
			out.State = model.SourceDisabled
			out.Running = false
		}
	}
	if stored.Staged != nil {
		version := stored.Staged.Manifest.Version
		out.StagedVersion = &version
		out.State = model.SourceWaitingForIdle
	}
	if entry, pkg := h.findPackageLocked(stored.RegistryID, stored.PackageID); entry != nil && pkg != nil {
		if out.Name == "" {
			out.Name = pkg.Name
			out.Description = pkg.Description
			out.License = pkg.License
		}
		if selected := selectVersion(pkg, nil); selected != nil {
			out.AvailableVersion = &selected.Version
			if stored.Active != nil && compareVersions(selected.Version, stored.Active.Manifest.Version) > 0 && stored.PinnedVersion == nil {
				out.State = model.SourceUpdateRequired
			}
		}
	}
	if stored.Retired != nil {
		if out.Name == "" {
			out.Name = stored.Retired.Name
		}
		if stored.PackageID == "" {
			out.State = model.SourceUpdateRequired
			out.Loaded = false
			out.Running = false
			out.LastError = replacementRequired()
		}
	}
	if install, installing := h.installingPackages[sourceID]; installing {
		out.State = model.SourceInstalling
		out.RegistryID = &install.RegistryID
		out.PackageID = &install.Package.PackageID
		out.OwnerBinding = "registry:" + install.RegistryID + "/" + install.Package.PackageID
		if out.Name == "" {
			out.Name = install.Package.Name
			out.Description = install.Package.Description
			out.License = install.Package.License
		}
		if progress, ok := h.installProgress[sourceID]; ok {
			copy := progress
			out.Progress = &copy
		}
	}
	return out
}

func (h *Host) ListSources(ctx context.Context) ([]model.StreamingSource, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	seen := map[string]bool{}
	for id := range h.state.Sources {
		seen[id] = true
	}
	for id := range h.installingPackages {
		seen[id] = true
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]model.StreamingSource, 0, len(ids))
	for _, id := range ids {
		out = append(out, h.streamingSourceLocked(id, h.state.Sources[id]))
	}
	return out, nil
}

func (h *Host) findPackageLocked(registryID, packageID string) (*registryEntry, *registryPackage) {
	for i := range h.state.Registries {
		entry := &h.state.Registries[i]
		if entry.RegistryID != registryID || entry.Document == nil {
			continue
		}
		for j := range entry.Document.Packages {
			pkg := &entry.Document.Packages[j]
			if pkg.PackageID == packageID {
				return entry, pkg
			}
		}
	}
	return nil, nil
}

func parseVersion(version string) [3]int {
	var out [3]int
	parts := strings.Split(strings.SplitN(version, "-", 2)[0], ".")
	for i := 0; i < len(parts) && i < 3; i++ {
		out[i], _ = strconv.Atoi(parts[i])
	}
	return out
}

func compareVersions(a, b string) int {
	av, bv := parseVersion(a), parseVersion(b)
	for i := 0; i < 3; i++ {
		if av[i] != bv[i] {
			if av[i] < bv[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func versionSupported(version registryVersion) bool {
	return protocolSupported(version.ProtocolMajors) && compareVersions(hostVersion, version.MinimumHostVersion) >= 0
}

func selectVersion(pkg *registryPackage, wanted *string) *registryVersion {
	var best *registryVersion
	for i := range pkg.Versions {
		version := &pkg.Versions[i]
		if wanted != nil && version.Version != *wanted {
			continue
		}
		if !versionSupported(*version) {
			continue
		}
		if best == nil || compareVersions(version.Version, best.Version) > 0 {
			best = version
		}
	}
	return best
}

func (h *Host) MarketEntries(ctx context.Context) ([]model.SourceMarketEntry, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []model.SourceMarketEntry
	for _, entry := range h.state.Registries {
		if entry.Document == nil {
			continue
		}
		for _, pkg := range entry.Document.Packages {
			item := model.SourceMarketEntry{RegistryID: entry.RegistryID, PackageID: pkg.PackageID, SourceID: pkg.SourceID, Name: pkg.Name, Description: pkg.Description, License: pkg.License}
			for _, version := range pkg.Versions {
				item.Versions = append(item.Versions, model.MarketVersion{Version: version.Version, Size: version.Size, ResourceOrigins: append([]string(nil), version.ResourceOrigins...), MediaOrigins: append([]string(nil), version.MediaOrigins...), Capabilities: append([]string(nil), version.Capabilities...)})
			}
			if selected := selectVersion(&pkg, nil); selected != nil {
				item.InstallableVersion = &selected.Version
			} else {
				for _, version := range pkg.Versions {
					if item.RequiredHostVersion == nil || compareVersions(version.MinimumHostVersion, *item.RequiredHostVersion) < 0 {
						v := version.MinimumHostVersion
						item.RequiredHostVersion = &v
					}
				}
			}
			expectedOwner := "registry:" + entry.RegistryID + "/" + pkg.PackageID
			if stored, ok := h.state.Sources[pkg.SourceID]; ok && stored.RegistryID == entry.RegistryID && stored.PackageID == pkg.PackageID && stored.OwnerBinding == expectedOwner && stored.Active != nil {
				item.Installed = &model.MarketInstall{Version: stored.Active.Manifest.Version, PinnedVersion: stored.PinnedVersion}
				if stored.PinnedVersion == nil {
					if selected := selectVersion(&pkg, nil); selected != nil && compareVersions(selected.Version, stored.Active.Manifest.Version) > 0 {
						addedOrigins, addedCapabilities := addedDeclarations(&stored.Active.Manifest, selected)
						item.Update = &model.MarketUpdate{Version: selected.Version, AddedOrigins: addedOrigins, AddedCapabilities: addedCapabilities, RequiresConsent: len(addedOrigins) > 0 || len(addedCapabilities) > 0}
					}
				}
			}
			out = append(out, item)
		}
	}
	return out, nil
}

func addedDeclarations(current *model.SourceManifest, candidate *registryVersion) ([]string, []string) {
	held := map[string]bool{}
	for _, origin := range current.ResourceOrigins {
		held[origin] = true
	}
	for _, origin := range current.MediaOrigins {
		held[origin] = true
	}
	seenOrigins := map[string]bool{}
	var origins []string
	for _, origin := range append(append([]string(nil), candidate.ResourceOrigins...), candidate.MediaOrigins...) {
		if !held[origin] && !seenOrigins[origin] {
			seenOrigins[origin] = true
			origins = append(origins, origin)
		}
	}
	heldCaps := map[string]bool{}
	for _, capability := range current.Capabilities {
		heldCaps[capability] = true
	}
	var caps []string
	for _, capability := range candidate.Capabilities {
		if !heldCaps[capability] {
			caps = append(caps, capability)
		}
	}
	return origins, caps
}

const (
	OfficialRegistryURL = "https://raw.githubusercontent.com/thedavidweng/openkara-sources/main/registry.json"
	OfficialRegistryID  = "org.openkara.sources"
	protocolMajor       = 2
	runtimeKind         = "openkara-js"
	runtimeMajor        = 1
	hostVersion         = "0.23.0"
	maxRegistryBytes    = 4 << 20
	maxRegistryPackages = 1000
	maxRegistryVersions = 200
	maxRegistryURLs     = 8
	maxPackageBytes     = 32 << 20
)

type registryDocument struct {
	FormatVersion uint32            `json:"format_version"`
	RegistryID    string            `json:"registry_id"`
	DisplayName   string            `json:"display_name"`
	Homepage      string            `json:"homepage"`
	Packages      []registryPackage `json:"packages"`
}

type registryPackage struct {
	PackageID   string            `json:"package_id"`
	SourceID    string            `json:"source_id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	License     string            `json:"license"`
	Versions    []registryVersion `json:"versions"`
}

type registryVersion struct {
	Version            string   `json:"version"`
	ProtocolMajors     []uint32 `json:"protocol_majors"`
	MinimumHostVersion string   `json:"minimum_host_version"`
	Size               uint64   `json:"size"`
	Integrity          string   `json:"integrity"`
	URLs               []string `json:"urls"`
	ResourceOrigins    []string `json:"resource_origins"`
	MediaOrigins       []string `json:"media_origins"`
	Capabilities       []string `json:"capabilities"`
}

type registryEntry struct {
	URL         string            `json:"url"`
	RegistryID  string            `json:"registry_id"`
	Document    *registryDocument `json:"document,omitempty"`
	RefreshedAt *uint64           `json:"refreshed_at,omitempty"`
	LastError   *model.HostError  `json:"last_error,omitempty"`
	Official    bool              `json:"official"`
}

type storedRelease struct {
	Manifest      model.SourceManifest `json:"manifest"`
	ArchiveSHA256 string               `json:"archive_sha256"`
	PackageDir    string               `json:"package_dir"`
}

type retiredInstall struct {
	Name                 string  `json:"name"`
	Version              string  `json:"version"`
	CredentialsRemoved   bool    `json:"credentials_removed"`
	NoticeDismissed      bool    `json:"notice_dismissed"`
	PreviousOwnerBinding *string `json:"previous_owner_binding,omitempty"`
}

type storedSource struct {
	OwnerBinding  string          `json:"owner_binding"`
	Enabled       bool            `json:"enabled"`
	PinnedVersion *string         `json:"pinned_version,omitempty"`
	Active        *storedRelease  `json:"active,omitempty"`
	Staged        *storedRelease  `json:"staged,omitempty"`
	RegistryID    string          `json:"registry_id"`
	PackageID     string          `json:"package_id"`
	Retired       *retiredInstall `json:"retired,omitempty"`
}

type hostState struct {
	Generation int                     `json:"generation"`
	Sources    map[string]storedSource `json:"sources"`
	Registries []registryEntry         `json:"registries"`
}

func nowMS() uint64 { return uint64(time.Now().UnixMilli()) }

func hostError(code, message string, retryable bool) *model.HostError {
	return &model.HostError{Code: code, Message: message, Retryable: retryable}
}

func cloneJSON[T any](v T) T {
	data, _ := json.Marshal(v)
	var out T
	_ = json.Unmarshal(data, &out)
	return out
}

func protocolSupported(majors []uint32) bool {
	for _, candidate := range majors {
		if candidate == protocolMajor {
			return true
		}
	}
	return false
}

type pluginSession struct {
	State   string `json:"state"`
	Account *struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"account"`
}

type pluginAuthStart struct {
	Challenge    string  `json:"challenge"`
	ExpiresAt    string  `json:"expires_at"`
	PollAfterMS  *uint32 `json:"poll_after_ms"`
	Presentation struct {
		Kind    string `json:"kind"`
		Content string `json:"content"`
		Text    string `json:"text"`
	} `json:"presentation"`
}

type pluginAuthPoll struct {
	State       string          `json:"state"`
	PollAfterMS *uint32         `json:"poll_after_ms"`
	Session     *pluginSession  `json:"session"`
	Credentials json.RawMessage `json:"credentials"`
}

func sessionModel(sourceID string, session *pluginSession) model.StreamingSession {
	out := model.StreamingSession{SourceID: sourceID}
	if session == nil {
		return out
	}
	out.SignedIn = session.State == "signed_in"
	out.Expired = session.State == "expired"
	if session.Account != nil && session.Account.DisplayName != "" {
		name := session.Account.DisplayName
		out.DisplayName = &name
	}
	return out
}

type storedCredentialEnvelope struct {
	OwnerBinding string          `json:"owner_binding"`
	Credentials  json.RawMessage `json:"credentials"`
}

func (h *Host) saveCredential(sourceID, ownerBinding string, raw json.RawMessage) error {
	if ownerBinding == "" {
		return errors.New("source has no owner binding")
	}
	if !json.Valid(raw) {
		return errors.New("invalid credentials payload")
	}
	encoded, err := json.Marshal(storedCredentialEnvelope{
		OwnerBinding: ownerBinding,
		Credentials:  raw,
	})
	if err != nil {
		return err
	}
	return h.credentials.Set("openkara-streaming", sourceID, string(encoded))
}

func (h *Host) loadCredential(sourceID string, stored storedSource) (any, bool) {
	if stored.OwnerBinding == "" {
		return nil, false
	}
	secret, err := h.credentials.Get("openkara-streaming", sourceID)
	if err != nil || secret == "" {
		return nil, false
	}
	var rawObj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(secret), &rawObj); err == nil {
		if _, hasOwner := rawObj["owner_binding"]; hasOwner {
			var env storedCredentialEnvelope
			if err := json.Unmarshal([]byte(secret), &env); err != nil || env.OwnerBinding == "" || env.OwnerBinding != stored.OwnerBinding {
				_ = h.credentials.Delete("openkara-streaming", sourceID)
				return nil, false
			}
			var creds any
			if err := json.Unmarshal(env.Credentials, &creds); err != nil {
				return nil, false
			}
			return creds, true
		}
	}
	// Legacy un-enveloped credential from an older Go host: accept only if the
	// installed source has not replaced a retired source with a different owner,
	// and rewrite it into the owner-bound envelope format.
	if stored.Retired != nil && stored.Retired.PreviousOwnerBinding != nil && *stored.Retired.PreviousOwnerBinding != stored.OwnerBinding {
		_ = h.credentials.Delete("openkara-streaming", sourceID)
		return nil, false
	}
	var creds any
	if err := json.Unmarshal([]byte(secret), &creds); err != nil {
		return nil, false
	}
	_ = h.saveCredential(sourceID, stored.OwnerBinding, json.RawMessage(secret))
	return creds, true
}

func (h *Host) migrateTauriCredential(sourceID, ownerBinding string) {
	if ownerBinding == "" {
		return
	}
	if _, err := h.credentials.Get("openkara-streaming", sourceID); err == nil {
		return
	}
	service := tauriCredentialService
	legacyAccount := tauriCredentialAccount(ownerBinding)
	legacy, err := h.credentials.Get(service, legacyAccount)
	if err != nil || legacy == "" {
		return
	}
	var stored struct {
		OwnerBinding string            `json:"owner_binding"`
		Credentials  map[string]string `json:"credentials"`
		Entries      map[string]string `json:"entries"`
	}
	if err := json.Unmarshal([]byte(legacy), &stored); err != nil || stored.OwnerBinding != ownerBinding {
		return
	}
	legacyCredentials := stored.Credentials
	if len(legacyCredentials) == 0 {
		legacyCredentials = stored.Entries
	}
	if len(legacyCredentials) == 0 {
		return
	}
	payload, err := json.Marshal(legacyCredentials)
	if err == nil {
		_ = h.saveCredential(sourceID, ownerBinding, payload)
	}
}

func (h *Host) loadCredentialForInstance(inst sourceInstance) (any, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.sourceInstanceCurrentLocked(inst) {
		return nil, false, ErrSourceChanged
	}
	creds, ok := h.loadCredential(inst.sourceID, inst.stored)
	return creds, ok, nil
}

func (h *Host) migrateTauriCredentialForInstance(inst sourceInstance) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.sourceInstanceCurrentLocked(inst) {
		return ErrSourceChanged
	}
	h.migrateTauriCredential(inst.sourceID, inst.stored.OwnerBinding)
	return nil
}

func (h *Host) acquireSessionInstance(ctx context.Context, sourceID string) (sourceInstance, bool, error) {
	h.mu.RLock()
	stored, ok := h.state.Sources[sourceID]
	startGen := h.sourceGenerations[sourceID]
	h.mu.RUnlock()
	if !ok {
		return sourceInstance{}, false, fmt.Errorf("source not installed: %s", sourceID)
	}
	if !stored.Enabled {
		return sourceInstance{}, false, nil
	}
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		h.mu.RLock()
		changed := h.sourceGenerations[sourceID] != startGen
		h.mu.RUnlock()
		if changed {
			return sourceInstance{}, false, ErrSourceChanged
		}
		return sourceInstance{}, false, err
	}
	if inst.generation != startGen {
		return sourceInstance{}, false, ErrSourceChanged
	}
	return inst, true, nil
}

func (h *Host) Session(ctx context.Context, sourceID string) (model.StreamingSession, error) {
	inst, enabled, err := h.acquireSessionInstance(ctx, sourceID)
	if err != nil {
		return model.StreamingSession{}, err
	}
	if !enabled {
		return model.StreamingSession{SourceID: sourceID}, nil
	}
	creds, ok, err := h.loadCredentialForInstance(inst)
	if err != nil {
		return model.StreamingSession{}, err
	}
	if !ok {
		if err := h.migrateTauriCredentialForInstance(inst); err != nil {
			return model.StreamingSession{}, err
		}
		creds, ok, err = h.loadCredentialForInstance(inst)
		if err != nil {
			return model.StreamingSession{}, err
		}
	}
	if ok {
		var session pluginSession
		if err := h.callInstance(ctx, inst, "session.restore", map[string]any{"credentials": creds}, &session); err == nil {
			if !h.sourceInstanceCurrent(inst) {
				return model.StreamingSession{}, ErrSourceChanged
			}
			return sessionModel(sourceID, &session), nil
		}
		if !h.sourceInstanceCurrent(inst) {
			return model.StreamingSession{}, ErrSourceChanged
		}
	}
	var described struct {
		Session pluginSession `json:"session"`
	}
	if err := h.callInstance(ctx, inst, "describe", nil, &described); err != nil {
		if !h.sourceInstanceCurrent(inst) {
			return model.StreamingSession{}, ErrSourceChanged
		}
		return model.StreamingSession{SourceID: sourceID}, nil
	}
	if !h.sourceInstanceCurrent(inst) {
		return model.StreamingSession{}, ErrSourceChanged
	}
	return sessionModel(sourceID, &described.Session), nil
}

func (h *Host) StoredSource(sourceID string) (storedSource, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	stored, ok := h.state.Sources[sourceID]
	if !ok {
		return storedSource{}, fmt.Errorf("source not installed: %s", sourceID)
	}
	return cloneJSON(stored), nil
}

func parseSignInChallengeExpiry(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	expires, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return expires, true
}

func (h *Host) pruneSignInChallengesLocked(now time.Time) {
	if len(h.signInChallenges) < 256 {
		return
	}
	for key, rec := range h.signInChallenges {
		if rec.state != signInChallengePending || (rec.hasExpiry && !now.Before(rec.expiresAt)) {
			delete(h.signInChallenges, key)
		}
	}
}

func (h *Host) BeginSignIn(ctx context.Context, sourceID string) (model.SignInChallenge, error) {
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		return model.SignInChallenge{}, err
	}
	var started pluginAuthStart
	if err := h.callInstance(ctx, inst, "auth.start", map[string]any{}, &started); err != nil {
		if !h.sourceInstanceCurrent(inst) {
			return model.SignInChallenge{}, ErrSourceChanged
		}
		return model.SignInChallenge{}, err
	}
	expiresAt, hasExpiry := parseSignInChallengeExpiry(started.ExpiresAt)
	h.mu.Lock()
	if !h.sourceInstanceCurrentLocked(inst) {
		h.mu.Unlock()
		return model.SignInChallenge{}, ErrSourceChanged
	}
	if started.Challenge != "" {
		h.pruneSignInChallengesLocked(time.Now())
		h.signInChallenges[signInChallengeKey{sourceID: sourceID, challengeID: started.Challenge}] = signInChallengeRecord{
			identity:  inst.identity(),
			expiresAt: expiresAt,
			hasExpiry: hasExpiry,
			state:     signInChallengePending,
		}
	}
	h.mu.Unlock()
	kind := model.SignInChallengeText
	switch started.Presentation.Kind {
	case "web", "webview":
		kind = model.SignInChallengeWebview
	case "qr":
		kind = model.SignInChallengeQR
	}
	return model.SignInChallenge{SourceID: sourceID, Challenge: started.Challenge, ExpiresAt: started.ExpiresAt, PollAfterMS: started.PollAfterMS, Kind: kind, Content: started.Presentation.Content, Text: started.Presentation.Text}, nil
}

func (h *Host) checkSignInChallengeLocked(key signInChallengeKey, inst sourceInstance) error {
	if key.challengeID == "" {
		return ErrUnknownSignInChallenge
	}
	rec, ok := h.signInChallenges[key]
	if !ok {
		return ErrUnknownSignInChallenge
	}
	if rec.identity != inst.identity() {
		delete(h.signInChallenges, key)
		return ErrSourceChanged
	}
	switch rec.state {
	case signInChallengeCompleted:
		return ErrSignInChallengeCompleted
	case signInChallengeExpired:
		return ErrSignInChallengeExpired
	case signInChallengeCancelled:
		return ErrUnknownSignInChallenge
	}
	if rec.hasExpiry && !time.Now().Before(rec.expiresAt) {
		rec.state = signInChallengeExpired
		h.signInChallenges[key] = rec
		return ErrSignInChallengeExpired
	}
	return nil
}

func (h *Host) PollSignIn(ctx context.Context, sourceID, challengeID string) (model.AuthPollResult, error) {
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		return model.AuthPollResult{}, err
	}
	key := signInChallengeKey{sourceID: sourceID, challengeID: challengeID}
	h.mu.Lock()
	if err := h.checkSignInChallengeLocked(key, inst); err != nil {
		h.mu.Unlock()
		// An expired challenge is a terminal result, not an error: callers
		// polling until a terminal state must clear their prompt.
		if errors.Is(err, ErrSignInChallengeExpired) {
			return model.AuthPollResult{State: model.AuthPollExpired}, nil
		}
		return model.AuthPollResult{}, err
	}
	h.mu.Unlock()
	var poll pluginAuthPoll
	if err := h.callInstance(ctx, inst, "auth.poll", map[string]any{"challenge": challengeID}, &poll); err != nil {
		if !h.sourceInstanceCurrent(inst) {
			h.mu.Lock()
			delete(h.signInChallenges, key)
			h.mu.Unlock()
			return model.AuthPollResult{}, ErrSourceChanged
		}
		return model.AuthPollResult{}, err
	}
	result := model.AuthPollResult{PollAfterMS: poll.PollAfterMS}
	switch poll.State {
	case "pending":
		result.State = model.AuthPollPending
	case "complete":
		result.State = model.AuthPollComplete
		session := sessionModel(sourceID, poll.Session)
		result.Session = &session
	case "expired":
		result.State = model.AuthPollExpired
	case "cancelled":
		result.State = model.AuthPollCancelled
	default:
		if !h.sourceInstanceCurrent(inst) {
			return model.AuthPollResult{}, ErrSourceChanged
		}
		return result, fmt.Errorf("unknown auth state %q", poll.State)
	}
	h.mu.Lock()
	if !h.sourceInstanceCurrentLocked(inst) {
		delete(h.signInChallenges, key)
		h.mu.Unlock()
		return model.AuthPollResult{}, ErrSourceChanged
	}
	if err := h.checkSignInChallengeLocked(key, inst); err != nil {
		h.mu.Unlock()
		// The challenge expired while the plugin call was in flight: discard
		// the plugin's result and report the terminal expired state so callers
		// stop polling and clear their prompt.
		if errors.Is(err, ErrSignInChallengeExpired) {
			return model.AuthPollResult{State: model.AuthPollExpired}, nil
		}
		return model.AuthPollResult{}, err
	}
	rec := h.signInChallenges[key]
	switch result.State {
	case model.AuthPollComplete:
		if len(poll.Credentials) > 0 && string(poll.Credentials) != "null" {
			if err := h.saveCredential(sourceID, inst.stored.OwnerBinding, poll.Credentials); err != nil {
				h.mu.Unlock()
				return model.AuthPollResult{}, err
			}
		}
		rec.state = signInChallengeCompleted
		h.signInChallenges[key] = rec
	case model.AuthPollExpired:
		rec.state = signInChallengeExpired
		h.signInChallenges[key] = rec
	case model.AuthPollCancelled:
		rec.state = signInChallengeCancelled
		h.signInChallenges[key] = rec
	}
	h.mu.Unlock()
	if result.State == model.AuthPollComplete && result.Session != nil {
		h.publishSignIn(*result.Session)
	}
	return result, nil
}

func (h *Host) CancelSignIn(ctx context.Context, sourceID, challengeID string) error {
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		return err
	}
	key := signInChallengeKey{sourceID: sourceID, challengeID: challengeID}
	h.mu.Lock()
	if err := h.checkSignInChallengeLocked(key, inst); err != nil {
		h.mu.Unlock()
		return err
	}
	rec := h.signInChallenges[key]
	rec.state = signInChallengeCancelled
	h.signInChallenges[key] = rec
	h.mu.Unlock()
	if err := h.callInstance(ctx, inst, "auth.cancel", map[string]any{"challenge": challengeID}, nil); err != nil {
		if !h.sourceInstanceCurrent(inst) {
			return ErrSourceChanged
		}
		return err
	}
	return nil
}

func (h *Host) SignOut(ctx context.Context, sourceID string) error {
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		h.mu.Lock()
		if _, exists := h.state.Sources[sourceID]; exists {
			if delErr := h.credentials.Delete("openkara-streaming", sourceID); delErr != nil {
				h.mu.Unlock()
				return delErr
			}
		}
		h.mu.Unlock()
		return err
	}
	callErr := h.callInstance(ctx, inst, "auth.sign_out", map[string]any{}, nil)
	h.mu.Lock()
	if !h.sourceInstanceCurrentLocked(inst) {
		h.mu.Unlock()
		return ErrSourceChanged
	}
	inst.runtime.resetCookies()
	delErr := h.credentials.Delete("openkara-streaming", sourceID)
	h.mu.Unlock()
	if delErr != nil {
		return delErr
	}
	if callErr != nil {
		return callErr
	}
	h.publishSignIn(model.StreamingSession{SourceID: sourceID})
	return nil
}

type WebSignInCompletion struct {
	Session     pluginSession   `json:"session"`
	Credentials json.RawMessage `json:"credentials"`
}

func (h *Host) CompleteWebSignIn(ctx context.Context, sourceID, challengeID string, cookieCredentials map[string]string) (model.StreamingSession, error) {
	if len(cookieCredentials) == 0 {
		return model.StreamingSession{}, errors.New("cookie credentials are required")
	}
	inst, err := h.runtimeInstanceLocked(ctx, sourceID)
	if err != nil {
		return model.StreamingSession{}, err
	}
	key := signInChallengeKey{sourceID: sourceID, challengeID: challengeID}
	h.mu.Lock()
	if err := h.checkSignInChallengeLocked(key, inst); err != nil {
		h.mu.Unlock()
		return model.StreamingSession{}, err
	}
	h.mu.Unlock()
	var completion WebSignInCompletion
	if err := h.callInstance(ctx, inst, "auth.complete", map[string]any{"challenge": challengeID, "credentials": cookieCredentials}, &completion); err != nil {
		if !h.sourceInstanceCurrent(inst) {
			h.mu.Lock()
			delete(h.signInChallenges, key)
			h.mu.Unlock()
			return model.StreamingSession{}, ErrSourceChanged
		}
		return model.StreamingSession{}, err
	}
	h.mu.Lock()
	if !h.sourceInstanceCurrentLocked(inst) {
		delete(h.signInChallenges, key)
		h.mu.Unlock()
		return model.StreamingSession{}, ErrSourceChanged
	}
	if err := h.checkSignInChallengeLocked(key, inst); err != nil {
		h.mu.Unlock()
		return model.StreamingSession{}, err
	}
	if len(completion.Credentials) > 0 && string(completion.Credentials) != "null" {
		if err := h.saveCredential(sourceID, inst.stored.OwnerBinding, completion.Credentials); err != nil {
			h.mu.Unlock()
			return model.StreamingSession{}, err
		}
	}
	rec := h.signInChallenges[key]
	rec.state = signInChallengeCompleted
	h.signInChallenges[key] = rec
	h.mu.Unlock()
	session := sessionModel(sourceID, &completion.Session)
	h.publishSignIn(session)
	return session, nil
}
