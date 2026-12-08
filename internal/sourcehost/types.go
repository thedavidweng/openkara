package sourcehost

import (
	"encoding/json"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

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

type storedSource struct {
	OwnerBinding  string         `json:"owner_binding"`
	Enabled       bool           `json:"enabled"`
	PinnedVersion *string        `json:"pinned_version,omitempty"`
	Active        *storedRelease `json:"active,omitempty"`
	RegistryID    string         `json:"registry_id"`
	PackageID     string         `json:"package_id"`
}

type PendingSourceRegistry struct {
	ID         string `json:"id"`
	URL        string `json:"url"`
	ReceivedAt uint64 `json:"received_at"`
}

type hostState struct {
	Generation int                     `json:"generation"`
	Sources    map[string]storedSource `json:"sources"`
	Registries []registryEntry         `json:"registries"`
	Pending    []PendingSourceRegistry `json:"pending_registries,omitempty"`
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
