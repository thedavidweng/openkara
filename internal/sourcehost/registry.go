package sourcehost

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
	"golang.org/x/mod/semver"
)

func registryKey(rawurl string) string {
	sum := sha256.Sum256([]byte(rawurl))
	return hex.EncodeToString(sum[:8])
}

func validRegistryID(id string, max int) bool {
	return len(id) <= max && registryIDPattern.MatchString(id)
}

func validSourceID(id string) bool { return sourceIDPattern.MatchString(id) }

func validCapability(capability string) bool { return capabilityPattern.MatchString(capability) }

func validLicense(license string) bool {
	return strings.TrimSpace(license) != "" && licensePattern.MatchString(license)
}

func validSemver(version string) bool {
	return semverPattern.MatchString(version) && semver.IsValid("v"+version)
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

func validSHA512SRI(integrity string) bool {
	if !strings.HasPrefix(integrity, "sha512-") {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(integrity, "sha512-"))
	return err == nil && len(decoded) == 64
}

func (h *Host) validateRegistryDocument(doc *registryDocument, registryURL string) error {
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
				// Only a registry on this computer can list packages on it.
				if !validRemoteURL(rawurl, h.loopback) && !(localURL(rawurl) && localURL(registryURL)) {
					return errors.New("invalid registry version URL")
				}
			}
			if !uniqueValues(version.ResourceOrigins) || !uniqueValues(version.MediaOrigins) || !uniqueValues(version.Capabilities) || !uniqueValues(version.OptionalCapabilities) {
				return errors.New("invalid registry version declarations")
			}
			for _, origin := range append(append([]string(nil), version.ResourceOrigins...), version.MediaOrigins...) {
				if !validExactOrigin(origin, h.loopback) {
					return errors.New("invalid registry origin")
				}
			}
			for _, capability := range append(append([]string(nil), version.Capabilities...), version.OptionalCapabilities...) {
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
			err = h.validateRegistryDocument(&doc, entry.URL)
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

var githubRepository = regexp.MustCompile(`^(?:https://github\.com/)?([A-Za-z0-9-]+/[A-Za-z0-9._-]+?)(?:\.git)?/?$`)

// registryURL turns a GitHub repository, as owner/name or its address, into
// the registry of its latest release.
func registryURL(address string) string {
	if match := githubRepository.FindStringSubmatch(address); match != nil {
		return "https://github.com/" + match[1] + "/releases/latest/download/registry.json"
	}
	return address
}

const communityRepositoriesURL = "https://api.github.com/search/repositories?q=topic:openkara-source+archived:false+template:false+fork:true&sort=stars&per_page=50"

// CommunityRepositories lists the GitHub repositories with the topic
// openkara-source, those with the most stars first.
func (h *Host) CommunityRepositories(ctx context.Context) ([]model.CommunityRepository, error) {
	body, err := h.fetchBytes(ctx, communityRepositoriesURL, maxRegistryBytes)
	if err != nil {
		return nil, fmt.Errorf("GitHub: %w", err)
	}
	var found struct {
		Items []struct {
			FullName    string `json:"full_name"`
			Description string `json:"description"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &found); err != nil {
		return nil, fmt.Errorf("GitHub: %w", err)
	}
	out := make([]model.CommunityRepository, 0, len(found.Items))
	for _, item := range found.Items {
		out = append(out, model.CommunityRepository{Name: item.FullName, Description: item.Description, RegistryURL: registryURL(item.FullName)})
	}
	return out, nil
}

// localURL reports whether rawurl is plain HTTP on this computer, where a
// source author serves a registry while working on a source.
func localURL(rawurl string) bool {
	u, err := url.Parse(rawurl)
	return err == nil && u.Scheme == "http" && loopbackIPOrName(u.Hostname(), net.ParseIP(u.Hostname())) && validatePluginURL(u, true) == nil
}

// AddRegistry adds the registry at an HTTPS URL, in a GitHub repository, or on
// this computer.
func (h *Host) AddRegistry(ctx context.Context, address string) ([]model.SourceRegistry, error) {
	rawurl := registryURL(address)
	if !validRemoteURL(rawurl, h.loopback) && !localURL(rawurl) {
		return nil, errors.New("registry address must be an HTTPS URL, a GitHub repository or an HTTP URL on this computer")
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

// RefreshRegistries fetches every registry, then installs the official updates
// that need no consent.
func (h *Host) RefreshRegistries(ctx context.Context) ([]model.SourceRegistry, error) {
	err := h.refreshRegistries(ctx, func(registryEntry) bool { return true })
	h.installOfficialUpdates(ctx)
	list, _ := h.ListRegistries(ctx)
	return list, err
}

func (h *Host) refreshRegistries(ctx context.Context, due func(registryEntry) bool) error {
	select {
	case h.refreshing <- struct{}{}:
		defer func() { <-h.refreshing }()
	case <-ctx.Done():
		return ctx.Err()
	}
	h.mu.RLock()
	snapshot := make([]registryEntry, len(h.state.Registries))
	for i, entry := range h.state.Registries {
		snapshot[i] = cloneJSON(entry)
	}
	h.mu.RUnlock()
	var failures []error
	for i := range snapshot {
		if !due(snapshot[i]) {
			continue
		}
		if err := h.refreshOne(ctx, &snapshot[i], snapshot); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", snapshot[i].URL, err))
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
					failures = append(failures, fmt.Errorf("%s: %w", updated.URL, err))
					continue
				}
			}
			h.state.Registries[i] = updated
		}
	}
	_ = h.saveLocked()
	h.mu.Unlock()
	return errors.Join(failures...)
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
	Version              string   `json:"version"`
	ProtocolMajors       []uint32 `json:"protocol_majors"`
	ProtocolMinimumMinor uint32   `json:"protocol_minimum_minor,omitempty"`
	MinimumHostVersion   string   `json:"minimum_host_version"`
	Size                 uint64   `json:"size"`
	Integrity            string   `json:"integrity"`
	URLs                 []string `json:"urls"`
	ResourceOrigins      []string `json:"resource_origins"`
	MediaOrigins         []string `json:"media_origins"`
	Capabilities         []string `json:"capabilities"`
	OptionalCapabilities []string `json:"optional_capabilities,omitempty"`
}

type registryEntry struct {
	URL         string            `json:"url"`
	RegistryID  string            `json:"registry_id"`
	Document    *registryDocument `json:"document,omitempty"`
	RefreshedAt *uint64           `json:"refreshed_at,omitempty"`
	LastError   *model.HostError  `json:"last_error,omitempty"`
	Official    bool              `json:"official"`
}
