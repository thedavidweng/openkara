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
	Vocals *string
	Accomp *string
	Drums  *string
	Bass   *string
	Other  *string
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
	State           ModelBootstrapState
	ModelPath       string
	DownloadedBytes *uint64
	TotalBytes      *uint64
	Error           *CommandError
}

type ModelStatus struct {
	Variant              string
	Downloaded           bool
	LegacyInstallPresent bool
	FileSizeBytes        *uint64
	InstalledVersion     *string
	PinnedVersion        string
}

type ModelUpdateState string

const (
	ModelUpdateNotInstalled             ModelUpdateState = "not_installed"
	ModelUpdateUpToDate                 ModelUpdateState = "up_to_date"
	ModelUpdateAvailable                ModelUpdateState = "update_available"
	ModelUpdateInstalledWithoutIdentity ModelUpdateState = "installed_without_identity"
)

type ModelUpdateCheck struct {
	Variant          string
	State            ModelUpdateState
	InstalledVersion *string
	AvailableVersion string
	AvailableBytes   uint64
}

type ModelUpdateReport struct {
	Generation uint64
	ReleaseID  string
	Models     []ModelUpdateCheck
}

type RuntimeBootstrapState string

const (
	RuntimeMissing                          RuntimeBootstrapState = "missing"
	RuntimeDownloading                      RuntimeBootstrapState = "downloading"
	RuntimeInstalling                       RuntimeBootstrapState = "installing"
	RuntimeProbing                          RuntimeBootstrapState = "probing"
	RuntimeActivating                       RuntimeBootstrapState = "activating"
	RuntimeUpdateAvailable                  RuntimeBootstrapState = "update_available"
	RuntimeReady                            RuntimeBootstrapState = "ready"
	RuntimeDownloadingCandidate             RuntimeBootstrapState = "downloading_candidate"
	RuntimeCandidateReadyRestartRequired    RuntimeBootstrapState = "candidate_ready_restart_required"
	RuntimeActivationFailedPreviousRestored RuntimeBootstrapState = "activation_failed_previous_restored"
	RuntimeCorrupt                          RuntimeBootstrapState = "corrupt"
	RuntimeFailed                           RuntimeBootstrapState = "failed"
)

type RuntimeBootstrapFailurePhase string

const (
	RuntimeFailureDownload RuntimeBootstrapFailurePhase = "download"
	RuntimeFailureInstall  RuntimeBootstrapFailurePhase = "install"
	RuntimeFailureProbe    RuntimeBootstrapFailurePhase = "probe"
	RuntimeFailureActivate RuntimeBootstrapFailurePhase = "activate"
)

type RuntimeStatus struct {
	State            RuntimeBootstrapState
	RuntimePath      string
	DownloadedBytes  *uint64
	TotalBytes       *uint64
	Version          string
	ActiveArtifactID *string
	TargetTriple     string
	CandidateVersion *string
	RestartRequired  bool
	Error            *CommandError
	FailurePhase     RuntimeBootstrapFailurePhase
}

type RuntimeUpdateReport struct {
	Generation       uint64
	ReleaseID        string
	TargetTriple     string
	State            ModelUpdateState
	InstalledVersion *string
	AvailableVersion string
	AvailableBytes   uint64
	RestartRequired  bool
}

type SeparationState string

const (
	SeparationIdle      SeparationState = "idle"
	SeparationRunning   SeparationState = "running"
	SeparationCompleted SeparationState = "completed"
	SeparationFailed    SeparationState = "failed"
)

type SeparationStatus struct {
	SongID       string
	State        SeparationState
	Percent      uint8
	CacheHit     bool
	StemPaths    StemPaths
	ModelVariant *string
	Error        *CommandError
}

type SeparationProgress struct {
	SongID  string
	Percent uint8
}

type BatchSeparationStatus struct {
	Total          int
	Completed      int
	Skipped        int
	Failed         int
	CurrentSongID  *string
	CurrentPercent uint8
}

type DeleteStemsResult struct {
	DeletedCount int
	FreedBytes   uint64
}

type DowngradeStemsResult struct {
	DowngradedCount int
	FreedBytes      uint64
}

type ManagedAssetIssue struct {
	SongHash  string
	AssetType string
	Path      string
}

type IntegrityCleanupResult struct {
	DeletedSongHashes []string
	SkippedSongHashes []string
}

type IntegrityReport struct {
	LibraryID             string
	CheckedLocalSongs     int
	CheckedRemoteSongs    int
	SkippedRemoteSongs    int
	MissingPrimaryMedia   []ManagedAssetIssue
	EmptyPrimaryMedia     []ManagedAssetIssue
	MissingOptionalAssets []ManagedAssetIssue
	EmptyOptionalAssets   []ManagedAssetIssue
	OrphanedManagedFiles  []string
}
