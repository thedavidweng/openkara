package sourcehost

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
)

const tauriNodeRuntime = "node"

type legacyPackageIdentity struct {
	RegistryID string `json:"registry_id"`
	PackageID  string `json:"package_id"`
}

type legacyRelease struct {
	Manifest model.SourceManifest `json:"manifest"`
	Archive  struct {
		SHA256 string `json:"sha256"`
	} `json:"archive"`
	InstalledPackage *string                `json:"installed_package"`
	Registry         *legacyPackageIdentity `json:"registry"`
}

type legacySource struct {
	OwnerBinding  string                 `json:"owner_binding"`
	Enabled       bool                   `json:"enabled"`
	PinnedVersion *string                `json:"pinned_version"`
	Active        *legacyRelease         `json:"active"`
	Staged        *legacyRelease         `json:"staged"`
	Package       *legacyPackageIdentity `json:"package"`
	Retired       *retiredInstall        `json:"retired"`
}

type legacyState struct {
	Sources    map[string]legacySource `json:"sources"`
	Registries []struct {
		URL        string `json:"url"`
		RegistryID string `json:"registry_id"`
	} `json:"registries"`
}

func appendSlot(slots map[string][]string, sourceID, slot string) {
	if slot == "" {
		return
	}
	for _, existing := range slots[sourceID] {
		if existing == slot {
			return
		}
	}
	slots[sourceID] = append(slots[sourceID], slot)
}

func legacySlot(release *legacyRelease) string {
	if release != nil && release.InstalledPackage != nil && *release.InstalledPackage != "" {
		return *release.InstalledPackage
	}
	if release == nil {
		return ""
	}
	return release.Archive.SHA256
}

func (h *Host) convertLegacyRelease(sourceID string, release *legacyRelease, slots map[string][]string) *storedRelease {
	if release == nil {
		return nil
	}
	slot := legacySlot(release)
	appendSlot(slots, sourceID, slot)
	appendSlot(slots, sourceID, release.Archive.SHA256)
	return &storedRelease{Manifest: release.Manifest, ArchiveSHA256: release.Archive.SHA256, PackageDir: h.packageSlotPath(slot)}
}

func storedNodeRelease(releases ...*storedRelease) *storedRelease {
	for _, release := range releases {
		if release != nil && release.Manifest.Runtime.Kind == tauriNodeRuntime {
			return release
		}
	}
	return nil
}

func (h *Host) retireNodeInstallsLocked() {
	for sourceID, stored := range h.state.Sources {
		if stored.PackageID != "" {
			continue
		}
		release := storedNodeRelease(stored.Active, stored.Staged)
		if release == nil {
			continue
		}
		stored.Retired = &retiredInstall{Name: release.Manifest.Name, Version: release.Manifest.Version}
		stored.Active = nil
		stored.Staged = nil
		stored.Enabled = false
		stored.PinnedVersion = nil
		h.state.Sources[sourceID] = stored
	}
}

// adoptTauriState converts the nested state written by the Tauri host. The
// conversion is deliberately explicit: registry-era packages keep their
// identity and settings, while Node-era installs become retired records for
// the one-time replacement flow instead of being mistaken for runnable
// embedded-engine packages.
func (h *Host) adoptTauriState(data []byte) (map[string][]string, error) {
	var legacy legacyState
	if err := json.Unmarshal(data, &legacy); err != nil {
		return nil, err
	}
	slots := map[string][]string{}
	migrated := hostState{Generation: 4, Sources: map[string]storedSource{}}
	for sourceID, legacySource := range legacy.Sources {
		stored := storedSource{OwnerBinding: legacySource.OwnerBinding, Enabled: legacySource.Enabled, PinnedVersion: legacySource.PinnedVersion, Retired: legacySource.Retired}
		identity := legacySource.Package
		if identity != nil {
			stored.RegistryID = identity.RegistryID
			stored.PackageID = identity.PackageID
			if stored.OwnerBinding == "" {
				stored.OwnerBinding = "registry:" + identity.RegistryID + "/" + identity.PackageID
			}
		}
		active := h.convertLegacyRelease(sourceID, legacySource.Active, slots)
		staged := h.convertLegacyRelease(sourceID, legacySource.Staged, slots)
		stored.Active = active
		stored.Staged = staged
		migrated.Sources[sourceID] = stored
	}
	for _, registry := range legacy.Registries {
		migrated.Registries = append(migrated.Registries, registryEntry{URL: registry.URL, RegistryID: registry.RegistryID})
	}
	h.state = migrated
	return slots, nil
}

func (h *Host) restoreRegistryCacheLocked() {
	data, err := os.ReadFile(filepath.Join(h.dataRoot, "registry-cache.json"))
	if err != nil {
		return
	}
	var cache map[string]struct {
		RefreshedAt uint64           `json:"refreshed_at"`
		Document    registryDocument `json:"document"`
	}
	if err := json.Unmarshal(data, &cache); err != nil {
		return
	}
	for i := range h.state.Registries {
		entry := &h.state.Registries[i]
		if entry.Document != nil {
			continue
		}
		cached, ok := cache[entry.URL]
		if !ok || cached.Document.RegistryID != entry.RegistryID {
			continue
		}
		document := cached.Document
		if err := h.validateRegistryDocument(&document, entry.URL); err != nil {
			continue
		}
		entry.Document = &document
		if entry.RefreshedAt == nil && cached.RefreshedAt != 0 {
			refreshed := cached.RefreshedAt
			entry.RefreshedAt = &refreshed
		}
	}
}

func (h *Host) insidePackageRoot(dir string) bool {
	root, err := filepath.Abs(filepath.Join(h.dataRoot, "packages"))
	if err != nil {
		return false
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, absolute)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func (h *Host) validPackageDir(dir string, expected *model.SourceManifest) bool {
	if dir == "" || !h.insidePackageRoot(dir) {
		return false
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if verifyPackageSeal(dir) != nil {
		return false
	}
	manifest, err := readManifest(dir, h.loopback)
	return err == nil && expected != nil && reflect.DeepEqual(manifest, *expected)
}

func (h *Host) packageSlotPath(slot string) string {
	return filepath.Join(h.dataRoot, "packages", filepath.Base(filepath.FromSlash(slot)))
}

func (h *Host) sealedPackageByManifest(expected *model.SourceManifest) string {
	entries, err := os.ReadDir(filepath.Join(h.dataRoot, "packages"))
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(h.dataRoot, "packages", entry.Name())
		if h.validPackageDir(dir, expected) {
			return dir
		}
	}
	return ""
}

func (h *Host) repairReleaseLocked(sourceID string, release *storedRelease, legacySlots map[string][]string) {
	if release == nil {
		return
	}
	dir := ""
	if h.validPackageDir(release.PackageDir, &release.Manifest) {
		dir = release.PackageDir
	} else {
		candidates := append([]string(nil), legacySlots[sourceID]...)
		candidates = append(candidates, release.ArchiveSHA256)
		for _, slot := range candidates {
			candidate := h.packageSlotPath(slot)
			if h.validPackageDir(candidate, &release.Manifest) {
				dir = candidate
				break
			}
		}
		if dir == "" {
			dir = h.sealedPackageByManifest(&release.Manifest)
		}
	}
	if dir != "" {
		release.PackageDir = dir
		if release.ArchiveSHA256 == "" {
			release.ArchiveSHA256 = filepath.Base(dir)
		}
	}
}

func (h *Host) repairInstalledPackagesLocked(legacySlots map[string][]string) {
	for sourceID, stored := range h.state.Sources {
		h.repairReleaseLocked(sourceID, stored.Active, legacySlots)
		h.repairReleaseLocked(sourceID, stored.Staged, legacySlots)
		h.state.Sources[sourceID] = stored
	}
}

// repairRegistryIdentityLocked fills in the registry identity that some builds
// left out of installed sources. Without it a source never finds its updates.
func (h *Host) repairRegistryIdentityLocked() {
	for sourceID, stored := range h.state.Sources {
		identity, ok := strings.CutPrefix(stored.OwnerBinding, "registry:")
		if !ok || stored.RegistryID != "" || stored.Active == nil {
			continue
		}
		registryID, packageID, _ := strings.Cut(identity, "/")
		if packageID == stored.Active.Manifest.PackageID {
			stored.RegistryID, stored.PackageID = registryID, packageID
			h.state.Sources[sourceID] = stored
		}
	}
}

// activateStagedLocked finishes an update that was waiting for idle when the
// Tauri app shut down. Startup and data-root relocation are idle points in the
// Go host, so keeping the staged record would freeze it as waiting forever.
func (h *Host) activateStagedLocked() {
	for sourceID, stored := range h.state.Sources {
		if stored.Staged == nil {
			continue
		}
		staged := stored.Staged
		if h.manifestCompatible(&staged.Manifest) && h.validPackageDir(staged.PackageDir, &staged.Manifest) {
			stored.Active = staged
		}
		stored.Staged = nil
		h.state.Sources[sourceID] = stored
	}
}

const tauriCredentialService = "org.openkara.streaming-source"

func tauriCredentialAccount(account string) string {
	return tauriCredentialService + ":" + account
}

func (h *Host) ReplacementNotice() []model.RetiredSource {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := make([]string, 0, len(h.state.Sources))
	for id, source := range h.state.Sources {
		if source.Retired != nil && !source.Retired.NoticeDismissed {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := make([]model.RetiredSource, 0, len(ids))
	for _, id := range ids {
		retired := h.state.Sources[id].Retired
		out = append(out, model.RetiredSource{SourceID: id, Name: retired.Name, Version: retired.Version})
	}
	return out
}

func (h *Host) DismissReplacementNotice() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	changed := false
	for id, source := range h.state.Sources {
		if source.Retired != nil && !source.Retired.NoticeDismissed {
			source.Retired.NoticeDismissed = true
			h.state.Sources[id] = source
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return h.saveLocked()
}

// RemoveRetiredCredentials clears both credential accounts a Node-era source
// could have used. Sources whose cleanup fails stay pending for the next
// launch; successful cleanup is recorded once in host state.
func (h *Host) RemoveRetiredCredentials() error {
	type pending struct {
		id, owner string
	}
	h.mu.RLock()
	items := []pending{}
	for id, source := range h.state.Sources {
		if source.Retired == nil || source.Retired.CredentialsRemoved {
			continue
		}
		owner := source.OwnerBinding
		if source.Retired.PreviousOwnerBinding != nil {
			owner = *source.Retired.PreviousOwnerBinding
		}
		items = append(items, pending{id: id, owner: owner})
	}
	h.mu.RUnlock()

	removed := map[string]bool{}
	var firstErr error
	for _, item := range items {
		ownerErr := h.credentials.Delete(tauriCredentialService, tauriCredentialAccount(item.owner))
		legacyErr := h.credentials.Delete(tauriCredentialService, tauriCredentialAccount(item.id))
		if (ownerErr == nil || errors.Is(ownerErr, credentials.ErrNotFound)) && (legacyErr == nil || errors.Is(legacyErr, credentials.ErrNotFound)) {
			removed[item.id] = true
			continue
		}
		if firstErr == nil {
			firstErr = errors.Join(ownerErr, legacyErr)
		}
	}
	if len(removed) != 0 {
		h.mu.Lock()
		changed := false
		for id := range removed {
			source, ok := h.state.Sources[id]
			if ok && source.Retired != nil && !source.Retired.CredentialsRemoved {
				source.Retired.CredentialsRemoved = true
				h.state.Sources[id] = source
				changed = true
			}
		}
		if changed {
			if err := h.saveLocked(); err != nil {
				h.mu.Unlock()
				return err
			}
		}
		h.mu.Unlock()
	}
	return firstErr
}

// removeTauriNodeFiles mirrors the Tauri retirement cleanup. Only directories
// whose own manifest explicitly names the Node runtime are removed; unknown or
// unregistered directories under packages are user data and are left alone.
func removeTauriNodeFiles(dataRoot string) {
	_ = os.Remove(filepath.Join(dataRoot, "verified-index.json"))
	_ = os.RemoveAll(filepath.Join(dataRoot, "runtimes"))
	entries, err := os.ReadDir(filepath.Join(dataRoot, "packages"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(dataRoot, "packages", entry.Name())
		data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil {
			continue
		}
		var manifest struct {
			Runtime struct {
				Kind string `json:"kind"`
			} `json:"runtime"`
		}
		if json.Unmarshal(data, &manifest) == nil && manifest.Runtime.Kind == tauriNodeRuntime {
			_ = os.RemoveAll(dir)
		}
	}
}
