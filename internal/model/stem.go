package model

import (
	"encoding/json"
	"fmt"
)

type StemMode string

const (
	StemModeTwo  StemMode = "two_stem"
	StemModeFour StemMode = "four_stem"
)

type ModelVariant string

const (
	ModelVariantHtdemucs   ModelVariant = "htdemucs"
	ModelVariantHtdemucsFT ModelVariant = "htdemucs_ft"
)

type ExecutionProvider string

const (
	ExecutionProviderCPU     ExecutionProvider = "cpu"
	ExecutionProviderXNNPACK ExecutionProvider = "xnnpack"
	ExecutionProviderWebGPU  ExecutionProvider = "webgpu"
)

func (p *ExecutionProvider) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	switch value {
	case "cpu", "xnnpack", "webgpu":
		*p = ExecutionProvider(value)
	case "directml", "direct_ml":
		*p = ExecutionProviderWebGPU
	case "coreml", "core_ml":
		*p = ""
	default:
		return fmt.Errorf("unknown execution provider %q", value)
	}
	return nil
}

type StemPaths struct {
	Vocals *string `json:"vocals_path"`
	Accomp *string `json:"accomp_path"`
	Drums  *string `json:"drums_path"`
	Bass   *string `json:"bass_path"`
	Other  *string `json:"other_path"`
}

type ModelBootstrapState string

const (
	ModelBootstrapPending     ModelBootstrapState = "pending"
	ModelBootstrapDownloading ModelBootstrapState = "downloading"
	ModelBootstrapOutdated    ModelBootstrapState = "outdated"
	ModelBootstrapReady       ModelBootstrapState = "ready"
	ModelBootstrapFailed      ModelBootstrapState = "failed"
)

type ModelBootstrapStatus struct {
	State           ModelBootstrapState `json:"state"`
	ModelPath       string              `json:"model_path"`
	DownloadedBytes *uint64             `json:"downloaded_bytes"`
	TotalBytes      *uint64             `json:"total_bytes"`
	Error           *CommandError       `json:"error"`
}

type ModelStatus struct {
	Variant              string  `json:"variant"`
	Downloaded           bool    `json:"downloaded"`
	LegacyInstallPresent bool    `json:"legacy_install_present"`
	FileSizeBytes        *uint64 `json:"file_size_bytes"`
	InstalledVersion     *string `json:"installed_version"`
	PinnedVersion        string  `json:"pinned_version"`
}

type ModelUpdateState string

const (
	ModelUpdateNotInstalled             ModelUpdateState = "not_installed"
	ModelUpdateUpToDate                 ModelUpdateState = "up_to_date"
	ModelUpdateAvailable                ModelUpdateState = "update_available"
	ModelUpdateInstalledWithoutIdentity ModelUpdateState = "installed_without_identity"
)

type ModelUpdateCheck struct {
	Variant          string           `json:"variant"`
	State            ModelUpdateState `json:"state"`
	InstalledVersion *string          `json:"installed_version"`
	AvailableVersion string           `json:"available_version"`
	AvailableBytes   uint64           `json:"available_bytes"`
}

type ModelUpdateReport struct {
	Generation uint64             `json:"generation"`
	ReleaseID  string             `json:"release_id"`
	Models     []ModelUpdateCheck `json:"models"`
}

type RuntimeBootstrapState string

const (
	RuntimeMissing                          RuntimeBootstrapState = "missing"
	RuntimeDownloading                      RuntimeBootstrapState = "downloading"
	RuntimeInstalling                       RuntimeBootstrapState = "installing"
	RuntimeProbing                          RuntimeBootstrapState = "probing"
	RuntimeActivating                       RuntimeBootstrapState = "activating"
	RuntimeReady                            RuntimeBootstrapState = "ready"
	RuntimeUpdateAvailable                  RuntimeBootstrapState = "update_available"
	RuntimeDownloadingCandidate             RuntimeBootstrapState = "downloading_candidate"
	RuntimeCandidateReadyRestartRequired    RuntimeBootstrapState = "candidate_ready_restart_required"
	RuntimeActivationFailedPreviousRestored RuntimeBootstrapState = "activation_failed_previous_restored"
	RuntimeCorrupt                          RuntimeBootstrapState = "corrupt"
	RuntimeFailed                           RuntimeBootstrapState = "failed"
)

type RuntimeFailurePhase string

const (
	RuntimeFailureDownload RuntimeFailurePhase = "download"
	RuntimeFailureInstall  RuntimeFailurePhase = "install"
	RuntimeFailureProbe    RuntimeFailurePhase = "probe"
	RuntimeFailureActivate RuntimeFailurePhase = "activate"
)

type RuntimeStatus struct {
	State            RuntimeBootstrapState `json:"state"`
	RuntimePath      string                `json:"runtime_path"`
	DownloadedBytes  *uint64               `json:"downloaded_bytes"`
	TotalBytes       *uint64               `json:"total_bytes"`
	Version          string                `json:"version"`
	ActiveArtifactID *string               `json:"active_artifact_id"`
	TargetTriple     string                `json:"target_triple"`
	CandidateVersion *string               `json:"candidate_version"`
	RestartRequired  bool                  `json:"restart_required"`
	Error            *CommandError         `json:"error"`
	FailurePhase     *RuntimeFailurePhase  `json:"failure_phase,omitempty"`
}

type RuntimeUpdateReport struct {
	Generation       uint64           `json:"generation"`
	ReleaseID        string           `json:"release_id"`
	TargetTriple     string           `json:"target_triple"`
	State            ModelUpdateState `json:"state"`
	InstalledVersion *string          `json:"installed_version"`
	AvailableVersion string           `json:"available_version"`
	AvailableBytes   uint64           `json:"available_bytes"`
	RestartRequired  bool             `json:"restart_required"`
}

type SeparationState string

const (
	SeparationIdle      SeparationState = "idle"
	SeparationRunning   SeparationState = "running"
	SeparationCompleted SeparationState = "completed"
	SeparationFailed    SeparationState = "failed"
)

type SeparationStatus struct {
	SongID       string          `json:"song_id"`
	State        SeparationState `json:"state"`
	Percent      uint8           `json:"percent"`
	CacheHit     bool            `json:"cache_hit"`
	StemPaths    StemPaths       `json:"stem_paths"`
	ModelVariant *string         `json:"model_variant"`
	Error        *CommandError   `json:"error"`
}

type SeparationProgress struct {
	SongID  string `json:"song_id"`
	Percent uint8  `json:"percent"`
}

type BatchSeparationStatus struct {
	Total          int     `json:"total"`
	Completed      int     `json:"completed"`
	Skipped        int     `json:"skipped"`
	Failed         int     `json:"failed"`
	CurrentSongID  *string `json:"current_song_id"`
	CurrentPercent uint8   `json:"current_percent"`
}

type ManagedAssetIssue struct {
	SongHash  string `json:"song_hash"`
	AssetType string `json:"asset_type"`
	Path      string `json:"path"`
}

type IntegrityReport struct {
	CheckedLocalSongs     int                 `json:"checked_local_songs"`
	SkippedRemoteSongs    int                 `json:"skipped_remote_songs"`
	MissingPrimaryMedia   []ManagedAssetIssue `json:"missing_primary_media"`
	EmptyPrimaryMedia     []ManagedAssetIssue `json:"empty_primary_media"`
	MissingOptionalAssets []ManagedAssetIssue `json:"missing_optional_assets"`
	EmptyOptionalAssets   []ManagedAssetIssue `json:"empty_optional_assets"`
	OrphanedManagedFiles  []string            `json:"orphaned_managed_files"`
}

type IntegrityCleanupResult struct {
	DeletedSongHashes []string `json:"deleted_song_hashes"`
	SkippedSongHashes []string `json:"skipped_song_hashes"`
}
