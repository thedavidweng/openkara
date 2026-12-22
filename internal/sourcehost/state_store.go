package sourcehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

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
	h.repairRegistryIdentityLocked()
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
