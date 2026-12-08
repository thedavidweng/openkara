package sourcehost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

type legacyPackageIdentity struct {
	RegistryID string `json:"registry_id"`
	PackageID  string `json:"package_id"`
}

type legacyRelease struct {
	Archive *struct {
		SHA256 string `json:"sha256"`
	} `json:"archive"`
	InstalledPackage *string                `json:"installed_package"`
	Registry         *legacyPackageIdentity `json:"registry"`
}

type legacySource struct {
	Active  *legacyRelease         `json:"active"`
	Package *legacyPackageIdentity `json:"package"`
}

type legacyState struct {
	Sources map[string]legacySource `json:"sources"`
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

func (h *Host) adoptLegacyState(data []byte) map[string][]string {
	slots := map[string][]string{}
	var legacy legacyState
	if err := json.Unmarshal(data, &legacy); err != nil {
		return slots
	}
	for sourceID, legacySource := range legacy.Sources {
		stored, ok := h.state.Sources[sourceID]
		if !ok {
			continue
		}
		identity := legacySource.Package
		if identity == nil && legacySource.Active != nil {
			identity = legacySource.Active.Registry
		}
		if identity != nil {
			if stored.RegistryID == "" {
				stored.RegistryID = identity.RegistryID
			}
			if stored.PackageID == "" {
				stored.PackageID = identity.PackageID
			}
		}
		if legacySource.Active != nil && stored.Active != nil {
			if legacySource.Active.Archive != nil && stored.Active.ArchiveSHA256 == "" {
				stored.Active.ArchiveSHA256 = legacySource.Active.Archive.SHA256
			}
			if legacySource.Active.Archive != nil {
				appendSlot(slots, sourceID, legacySource.Active.Archive.SHA256)
			}
			if legacySource.Active.InstalledPackage != nil {
				appendSlot(slots, sourceID, *legacySource.Active.InstalledPackage)
			}
		}
		h.state.Sources[sourceID] = stored
	}
	return slots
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
		if !ok {
			continue
		}
		document := cached.Document
		if err := h.validateRegistryDocument(&document); err != nil {
			continue
		}
		entry.Document = &document
		entry.RegistryID = document.RegistryID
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

func (h *Host) validPackageDir(dir string, expected *model.SourceManifest, requireSeal bool) bool {
	if dir == "" || !h.insidePackageRoot(dir) {
		return false
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	_, sealErr := os.Lstat(filepath.Join(dir, ".verified-files.json"))
	if sealErr == nil || requireSeal {
		if verifyPackageSeal(dir) != nil {
			return false
		}
	}
	manifest, err := readManifest(dir)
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
		if h.validPackageDir(dir, expected, true) {
			return dir
		}
	}
	return ""
}

func (h *Host) repairInstalledPackagesLocked(legacySlots map[string][]string) {
	for sourceID, stored := range h.state.Sources {
		active := stored.Active
		if active == nil {
			continue
		}
		dir := ""
		if h.validPackageDir(active.PackageDir, &active.Manifest, false) {
			dir = active.PackageDir
		} else {
			candidates := append([]string(nil), legacySlots[sourceID]...)
			candidates = append(candidates, active.ArchiveSHA256)
			for _, slot := range candidates {
				candidate := h.packageSlotPath(slot)
				if h.validPackageDir(candidate, &active.Manifest, true) {
					dir = candidate
					break
				}
			}
			if dir == "" {
				dir = h.sealedPackageByManifest(&active.Manifest)
			}
		}
		if dir != "" {
			active.PackageDir = dir
			if active.ArchiveSHA256 == "" {
				active.ArchiveSHA256 = filepath.Base(dir)
			}
			h.state.Sources[sourceID] = stored
		}
	}
}
