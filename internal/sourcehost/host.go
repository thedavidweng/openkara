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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

var _ contracts.SourceHostService = (*Host)(nil)

type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

type Options struct {
	DataRoot    string
	HTTP        HTTPDoer
	Credentials credentials.Store
	Events      *events.Bus
	// AllowLoopbackHTTP is for tests and development registries. Remote HTTP is otherwise rejected.
	AllowLoopbackHTTP bool
}

type Host struct {
	mu          sync.RWMutex
	dataRoot    string
	http        HTTPDoer
	credentials credentials.Store
	bus         *events.Bus
	loopback    bool
	state       hostState
	runtimes    map[string]*pluginRuntime
}

func New(opts Options) (*Host, error) {
	if opts.DataRoot == "" {
		return nil, errors.New("sourcehost: DataRoot is required")
	}
	if opts.Credentials == nil {
		opts.Credentials = credentials.NewMemoryStore()
	}
	if opts.HTTP == nil {
		opts.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	h := &Host{dataRoot: opts.DataRoot, http: opts.HTTP, credentials: opts.Credentials, bus: opts.Events, loopback: opts.AllowLoopbackHTTP, runtimes: map[string]*pluginRuntime{}}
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

func (h *Host) statePath() string { return filepath.Join(h.dataRoot, "state.json") }

func (h *Host) load() error {
	h.state = hostState{Generation: 4, Sources: map[string]storedSource{}}
	legacySlots := map[string][]string{}
	data, err := os.ReadFile(h.statePath())
	if err == nil {
		if err := json.Unmarshal(data, &h.state); err != nil {
			return fmt.Errorf("sourcehost state: %w", err)
		}
		legacySlots = h.adoptLegacyState(data)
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
	h.restoreRegistryCacheLocked()
	h.repairInstalledPackagesLocked(legacySlots)
	return h.saveLocked()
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
	addresses, err := net.LookupIP(host)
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
	return io.ReadAll(io.LimitReader(res.Body, limit+1))
}

func validRegistryID(id string, max int) bool {
	if id == "" || len(id) > max || id[0] < '0' || (id[0] > '9' && id[0] < 'a') || id[0] > 'z' {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func validSourceID(id string) bool {
	if id == "" || len(id) > 64 || id[0] < 'a' || id[0] > 'z' {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func validCapability(capability string) bool {
	if capability == "" || len(capability) > 64 {
		return false
	}
	for _, r := range capability {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

func validLicense(license string) bool {
	if strings.TrimSpace(license) == "" || len(license) > 256 {
		return false
	}
	for _, r := range license {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" .-+:()", r)) {
			return false
		}
	}
	return true
}

func uniqueStrings(values []string) bool {
	seen := map[string]bool{}
	for _, value := range values {
		if seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func uniqueUint32(values []uint32) bool {
	seen := map[uint32]bool{}
	for _, value := range values {
		if seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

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

func validSemver(version string) bool {
	parts := strings.Split(strings.SplitN(version, "-", 2)[0], ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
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
	if !uniqueStrings(packageIDs) {
		return errors.New("invalid registry document")
	}
	for _, pkg := range doc.Packages {
		if !validRegistryID(pkg.PackageID, 128) || !validSourceID(pkg.SourceID) || strings.TrimSpace(pkg.Name) == "" || !validLicense(pkg.License) || len(pkg.Versions) == 0 || len(pkg.Versions) > maxRegistryVersions {
			return errors.New("invalid registry package")
		}
		seenVersions := map[string]bool{}
		for _, version := range pkg.Versions {
			if !validSemver(version.Version) || !validSemver(version.MinimumHostVersion) || len(version.ProtocolMajors) == 0 || !uniqueUint32(version.ProtocolMajors) || version.Size == 0 || version.Size > maxPackageBytes || !validSHA512SRI(version.Integrity) || len(version.URLs) == 0 || len(version.URLs) > maxRegistryURLs || seenVersions[version.Version] {
				return errors.New("invalid registry version")
			}
			seenVersions[version.Version] = true
			for _, rawurl := range version.URLs {
				if !validRemoteURL(rawurl, h.loopback) {
					return errors.New("invalid registry version URL")
				}
			}
			if !uniqueStrings(version.ResourceOrigins) || !uniqueStrings(version.MediaOrigins) || !uniqueStrings(version.Capabilities) {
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

func (h *Host) refreshOne(ctx context.Context, entry *registryEntry) error {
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

// QueueRegistryDeepLink validates an openkara://add-registry?url=... deep link
// and stores it for explicit user confirmation. Deep links never add or fetch a
// registry by themselves.
func (h *Host) QueueRegistryDeepLink(raw string) (*PendingSourceRegistry, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "openkara" || !strings.EqualFold(u.Host, "add-registry") {
		return nil, errors.New("invalid add-registry deep link")
	}
	registryURL, err := url.QueryUnescape(u.Query().Get("url"))
	if err != nil || !validRemoteURL(registryURL, h.loopback) {
		return nil, errors.New("registry URL must be HTTPS")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, entry := range h.state.Registries {
		if entry.URL == registryURL {
			return nil, errors.New("registry is already added")
		}
	}
	for i := range h.state.Pending {
		if h.state.Pending[i].URL == registryURL {
			pending := cloneJSON(h.state.Pending[i])
			return &pending, nil
		}
	}
	pending := PendingSourceRegistry{ID: registryKey(registryURL), URL: registryURL, ReceivedAt: nowMS()}
	h.state.Pending = append(h.state.Pending, pending)
	if err := h.saveLocked(); err != nil {
		return nil, err
	}
	out := cloneJSON(pending)
	return &out, nil
}

func (h *Host) PendingRegistries() []PendingSourceRegistry {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return cloneJSON(h.state.Pending)
}

func (h *Host) ConfirmPendingRegistry(ctx context.Context, id string) ([]model.SourceRegistry, error) {
	h.mu.Lock()
	index := -1
	var pending PendingSourceRegistry
	for i, candidate := range h.state.Pending {
		if candidate.ID == id {
			index, pending = i, candidate
			break
		}
	}
	if index < 0 {
		h.mu.Unlock()
		return nil, errors.New("pending registry not found")
	}
	h.state.Pending = append(h.state.Pending[:index], h.state.Pending[index+1:]...)
	_ = h.saveLocked()
	h.mu.Unlock()
	return h.AddRegistry(ctx, pending.URL)
}

func (h *Host) RejectPendingRegistry(id string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, candidate := range h.state.Pending {
		if candidate.ID == id {
			h.state.Pending = append(h.state.Pending[:i], h.state.Pending[i+1:]...)
			return h.saveLocked()
		}
	}
	return errors.New("pending registry not found")
}

func (h *Host) AddRegistry(ctx context.Context, rawurl string) ([]model.SourceRegistry, error) {
	if !validRemoteURL(rawurl, h.loopback) {
		return nil, errors.New("registry URL must be HTTPS")
	}
	h.mu.Lock()
	for _, entry := range h.state.Registries {
		if entry.URL == rawurl {
			h.mu.Unlock()
			return h.ListRegistries(ctx)
		}
	}
	entry := registryEntry{URL: rawurl, RegistryID: registryKey(rawurl)}
	err := h.refreshOne(ctx, &entry)
	h.state.Registries = append(h.state.Registries, entry)
	_ = h.saveLocked()
	h.mu.Unlock()
	if err != nil {
		return h.ListRegistries(ctx)
	}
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
	_ = h.saveLocked()
	h.mu.Unlock()
	return h.ListRegistries(ctx)
}

func (h *Host) RefreshRegistries(ctx context.Context) ([]model.SourceRegistry, error) {
	h.mu.Lock()
	var firstErr error
	for i := range h.state.Registries {
		if err := h.refreshOne(ctx, &h.state.Registries[i]); err != nil && firstErr == nil {
			firstErr = err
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

func (h *Host) streamingSourceLocked(sourceID string, stored storedSource) model.StreamingSource {
	out := model.StreamingSource{SourceID: sourceID, OwnerBinding: stored.OwnerBinding, Enabled: stored.Enabled, PinnedVersion: stored.PinnedVersion, RegistryID: &stored.RegistryID, PackageID: &stored.PackageID, State: model.SourceNotInstalled}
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
	}
	if !stored.Enabled {
		out.State = model.SourceDisabled
		out.Running = false
	}
	if entry, pkg := h.findPackageLocked(stored.RegistryID, stored.PackageID); entry != nil && pkg != nil {
		if selected := selectVersion(pkg, nil); selected != nil {
			out.AvailableVersion = &selected.Version
			if stored.Active != nil && compareVersions(selected.Version, stored.Active.Manifest.Version) > 0 && stored.PinnedVersion == nil {
				out.State = model.SourceUpdateRequired
			}
		}
	}
	return out
}

func (h *Host) ListSources(ctx context.Context) ([]model.StreamingSource, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := make([]string, 0, len(h.state.Sources))
	for id := range h.state.Sources {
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
			if stored, ok := h.state.Sources[pkg.SourceID]; ok && stored.PackageID == pkg.PackageID && stored.Active != nil {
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
