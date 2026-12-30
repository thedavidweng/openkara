package model

import (
	"encoding/json"
	"slices"
	"time"
)

type SourceCapabilities struct {
	SignIn       bool `json:"sign_in"`
	Browse       bool `json:"browse"`
	Import       bool `json:"import"`
	ResolveVideo bool `json:"resolve_video"`
}

type SourceStatus string

const (
	SourceNotInstalled   SourceStatus = "not_installed"
	SourceInstalling     SourceStatus = "installing"
	SourceReady          SourceStatus = "ready"
	SourceDisabled       SourceStatus = "disabled"
	SourceUpdateRequired SourceStatus = "update_required"
	SourceUnavailable    SourceStatus = "unavailable"
	SourceWaitingForIdle SourceStatus = "waiting_for_idle"
	SourceCancelling     SourceStatus = "cancelling"
)

type HostError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

type InstallProgress struct {
	Phase     string  `json:"phase"`
	Completed uint64  `json:"completed"`
	Total     *uint64 `json:"total"`
}

type ActiveWorkKind string

const (
	ActiveWorkAuthentication ActiveWorkKind = "authentication"
	ActiveWorkPreview        ActiveWorkKind = "preview"
	ActiveWorkImport         ActiveWorkKind = "import"
)

type ActiveWork struct {
	ID         uint64         `json:"id"`
	Kind       ActiveWorkKind `json:"kind"`
	Cancelling bool           `json:"cancelling"`
}

type ProtocolDeclaration struct {
	Majors       []uint32 `json:"majors"`
	Minor        uint32   `json:"minor"`
	MinimumMinor uint32   `json:"minimum_minor,omitempty"`
}

type RuntimeRequirement struct {
	Kind  string `json:"kind"`
	Major uint64 `json:"major"`
}

type SourceManifest struct {
	ManifestVersion        uint32              `json:"manifest_version"`
	SourceID               string              `json:"source_id"`
	PackageID              string              `json:"package_id"`
	Publisher              string              `json:"publisher"`
	Version                string              `json:"version"`
	MinimumHostVersion     string              `json:"minimum_host_version"`
	Protocol               ProtocolDeclaration `json:"protocol"`
	Runtime                RuntimeRequirement  `json:"runtime"`
	Entry                  string              `json:"entry"`
	Name                   string              `json:"name"`
	Description            string              `json:"description"`
	License                string              `json:"license"`
	Capabilities           []string            `json:"capabilities"`
	OptionalCapabilities   []string            `json:"optional_capabilities,omitempty"`
	Authentication         map[string]any      `json:"authentication"`
	RequiresAuthentication []string            `json:"requires_authentication"`
	ResourceOrigins        []string            `json:"resource_origins"`
	MediaOrigins           []string            `json:"media_origins"`
}

type RetiredSource struct {
	SourceID string `json:"source_id"`
	Name     string `json:"name"`
	Version  string `json:"version"`
}

type StreamingSource struct {
	SourceID         string             `json:"source_id"`
	OwnerBinding     string             `json:"owner_binding"`
	RegistryID       *string            `json:"registry_id"`
	PackageID        *string            `json:"package_id"`
	Name             string             `json:"name"`
	Description      string             `json:"description"`
	License          string             `json:"license"`
	InstalledVersion *string            `json:"installed_version"`
	AvailableVersion *string            `json:"available_version"`
	StagedVersion    *string            `json:"staged_version"`
	PinnedVersion    *string            `json:"pinned_version"`
	Enabled          bool               `json:"enabled"`
	Loaded           bool               `json:"loaded"`
	Running          bool               `json:"running"`
	State            SourceStatus       `json:"state"`
	Progress         *InstallProgress   `json:"progress"`
	LastError        *HostError         `json:"last_error"`
	ActiveWork       []ActiveWork       `json:"active_work"`
	Manifest         *SourceManifest    `json:"manifest"`
	Capabilities     SourceCapabilities `json:"capabilities"`
	BuiltIn          bool               `json:"built_in,omitempty"`
}

// Ready reports whether the installed source can be used at all.
func (s *StreamingSource) Ready() bool {
	return s != nil && s.InstalledVersion != nil && s.Enabled && s.Loaded && !slices.Contains([]SourceStatus{SourceNotInstalled, SourceDisabled, SourceUpdateRequired, SourceUnavailable, SourceCancelling}, s.State)
}

// Declares reports whether the source's manifest names the capability.
func (s *StreamingSource) Declares(capability string) bool {
	return s.Manifest != nil && slices.Contains(s.Manifest.Capabilities, capability)
}

// Allows reports whether the capability can be used now, with the sign-in the
// manifest asks for. session may be nil.
func (s *StreamingSource) Allows(capability string, session *StreamingSession) bool {
	if !s.Ready() || !s.Declares(capability) {
		return false
	}
	method := capability
	if mapped := map[string]string{"track_details": "tracks.get", "playlist_tracks": "playlist.tracks", "preview": "media.resolve", "import": "media.resolve"}[capability]; mapped != "" {
		method = mapped
	}
	return !slices.Contains(s.Manifest.RequiresAuthentication, method) || (session != nil && session.SignedIn && !session.Expired)
}

type StreamingSession struct {
	SourceID    string  `json:"source_id"`
	SignedIn    bool    `json:"signed_in"`
	DisplayName *string `json:"display_name"`
	Expired     bool    `json:"expired"`
	AccountID   string  `json:"account_id"`
	// Offline is nil when the account cannot download songs.
	Offline *OfflineRights `json:"offline"`
}

// OfflineRights are the terms a service sets for songs kept on this device.
type OfflineRights struct {
	Limit      int        `json:"limit"`
	ValidUntil *time.Time `json:"valid_until"`
}

type OfflineSongState string

const (
	OfflineSongQueued      OfflineSongState = "queued"
	OfflineSongDownloading OfflineSongState = "downloading"
	OfflineSongDownloaded  OfflineSongState = "downloaded"
)

// OfflineStatus says which songs of a source are on this device or on their
// way to it, by remote track ID.
type OfflineStatus struct {
	SourceID string
	Limit    int
	// Playable is false until the source confirms the account again.
	Playable   bool
	Songs      map[string]OfflineSongState
	Downloaded int
	// Completed and Total count the songs of the current run of downloads.
	Completed int
	Total     int
}

type SignInChallengeKind string

const (
	SignInChallengeWebview SignInChallengeKind = "webview"
	SignInChallengeQR      SignInChallengeKind = "qr"
	SignInChallengeText    SignInChallengeKind = "text"
)

type SignInChallenge struct {
	SourceID    string              `json:"source_id"`
	Challenge   string              `json:"challenge"`
	ExpiresAt   string              `json:"expires_at"`
	PollAfterMS *uint32             `json:"poll_after_ms"`
	Kind        SignInChallengeKind `json:"kind"`
	Content     string              `json:"content,omitempty"`
	Text        string              `json:"text,omitempty"`
	// VerificationURI is set when Content is a page a browser can finish the sign-in on.
	VerificationURI string `json:"verification_uri,omitempty"`
}

type AuthPollState string

const (
	AuthPollPending   AuthPollState = "pending"
	AuthPollComplete  AuthPollState = "complete"
	AuthPollExpired   AuthPollState = "expired"
	AuthPollCancelled AuthPollState = "cancelled"
)

type AuthPollResult struct {
	State       AuthPollState     `json:"state"`
	PollAfterMS *uint32           `json:"poll_after_ms,omitempty"`
	Session     *StreamingSession `json:"session,omitempty"`
}

type ImportRefusalReason string

const (
	ImportRefusalNoPlayRights           ImportRefusalReason = "no_play_rights"
	ImportRefusalTrialClip              ImportRefusalReason = "trial_clip"
	ImportRefusalEmptyURL               ImportRefusalReason = "empty_url"
	ImportRefusalUnavailable            ImportRefusalReason = "unavailable"
	ImportRefusalSignInRequired         ImportRefusalReason = "sign_in_required"
	ImportRefusalUnsupportedCodec       ImportRefusalReason = "unsupported_codec"
	ImportRefusalRegionUnavailable      ImportRefusalReason = "region_unavailable"
	ImportRefusalEntitlementUnavailable ImportRefusalReason = "entitlement_unavailable"
)

type ImportRefusal struct {
	Reason ImportRefusalReason `json:"reason"`
	Title  string              `json:"title"`
	Artist string              `json:"artist"`
}

type PreviewStemSpec struct {
	ID            string          `json:"id"`
	EntryID       uint8           `json:"entry_id"`
	Role          PreviewStemRole `json:"role"`
	Label         *string         `json:"label"`
	FileExtension string          `json:"file_extension"`
	ContentType   *string         `json:"content_type"`
	SizeBytes     uint64          `json:"size_bytes"`
}

type PreviewContainer struct {
	Format     string            `json:"format"`
	URL        string            `json:"url"`
	Headers    map[string]string `json:"headers"`
	ExpiresAt  *string           `json:"expires_at"`
	SizeBytes  *uint64           `json:"size_bytes"`
	DurationMS *uint64           `json:"duration_ms"`
}

type ResolvedMultitrack struct {
	Container PreviewContainer  `json:"container"`
	Stems     []PreviewStemSpec `json:"stems"`
	// Local holds the container of a downloaded song, which needs no request.
	Local []byte `json:"-"`
}

type TrackIdentity struct {
	Kind       string  `json:"kind"`
	Value      string  `json:"value"`
	Storefront *string `json:"storefront,omitempty"`
	AccountID  *string `json:"account_id,omitempty"`
}

type NativeMediaDescriptor struct {
	Backend       string  `json:"backend"`
	Ref           string  `json:"ref"`
	AccountID     *string `json:"account_id,omitempty"`
	Container     string  `json:"container,omitempty"`
	Codec         string  `json:"codec,omitempty"`
	Quality       string  `json:"quality,omitempty"`
	ContentType   string  `json:"content_type,omitempty"`
	FileExtension string  `json:"file_extension,omitempty"`
	DurationMS    *uint64 `json:"duration_ms,omitempty"`
	SizeBytes     *uint64 `json:"size_bytes,omitempty"`
}

type PlaybackEventContainer struct {
	Type string  `json:"type"`
	ID   *string `json:"id,omitempty"`
}

type PlaybackEventMode struct {
	Shuffle  *bool   `json:"shuffle,omitempty"`
	Repeat   *string `json:"repeat,omitempty"`
	Autoplay *bool   `json:"autoplay,omitempty"`
}

type PlaybackEvent struct {
	TrackID         string                  `json:"track_id"`
	AccountID       *string                 `json:"account_id,omitempty"`
	Event           string                  `json:"event"`
	OccurredAt      string                  `json:"occurred_at"`
	StartPositionMS *uint64                 `json:"start_position_ms,omitempty"`
	EndPositionMS   *uint64                 `json:"end_position_ms,omitempty"`
	DurationMS      *uint64                 `json:"duration_ms,omitempty"`
	EndReason       *string                 `json:"end_reason,omitempty"`
	Container       *PlaybackEventContainer `json:"container,omitempty"`
	PlaybackMode    *PlaybackEventMode      `json:"playback_mode,omitempty"`
	Offline         bool                    `json:"offline,omitempty"`
}

type StreamingPreview struct {
	SourceID      string                     `json:"source_id"`
	RemoteTrackID string                     `json:"remote_track_id"`
	AccountID     string                     `json:"account_id,omitempty"`
	Title         string                     `json:"title"`
	Artist        string                     `json:"artist"`
	Album         string                     `json:"album"`
	ArtworkURL    string                     `json:"artwork_url"`
	StreamURL     string                     `json:"stream_url"`
	Headers       map[string]string          `json:"headers"`
	DurationMs    int64                      `json:"duration_ms"`
	ExpiresAtMs   int64                      `json:"expires_at_ms"`
	LibrarySongID string                     `json:"library_song_id"`
	Key           *string                    `json:"key"`
	Multitrack    *ResolvedMultitrack        `json:"multitrack,omitempty"`
	Native        *NativeMediaDescriptor     `json:"native,omitempty"`
	Extensions    map[string]json.RawMessage `json:"extensions,omitempty"`
}

type StreamingTrack struct {
	SourceID      string                     `json:"source_id"`
	RemoteTrackID string                     `json:"remote_track_id"`
	AccountID     *string                    `json:"account_id,omitempty"`
	Title         string                     `json:"title"`
	Artist        string                     `json:"artist"`
	Album         *string                    `json:"album"`
	DurationMS    *uint64                    `json:"duration_ms"`
	Refusal       *ImportRefusal             `json:"refusal"`
	LibrarySongID *string                    `json:"library_song_id"`
	CoverURL      *string                    `json:"cover_url"`
	ISRC          *string                    `json:"isrc"`
	Identities    []TrackIdentity            `json:"identities,omitempty"`
	Extensions    map[string]json.RawMessage `json:"extensions,omitempty"`
	Key           *string                    `json:"key"`
	ReleaseYear   *uint32                    `json:"release_year"`
	Singers       *uint32                    `json:"singers"`
	Liked         *bool                      `json:"liked"`
	Languages     []string                   `json:"languages,omitempty"`
}

type StreamingTrackListing struct {
	Tracks     []StreamingTrack `json:"tracks"`
	NextCursor *string          `json:"next_cursor"`
}

type StreamingPlaylist struct {
	SourceID    string  `json:"source_id"`
	RemoteID    string  `json:"remote_id"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	TrackCount  *uint32 `json:"track_count"`
	CoverURL    *string `json:"cover_url"`
	Section     string  `json:"section"`
}

type StreamingPlaylistListing struct {
	Items      []StreamingPlaylist `json:"items"`
	NextCursor *string             `json:"next_cursor"`
}

type StreamingPlaylistDetail struct {
	SourceID    string           `json:"source_id"`
	RemoteID    string           `json:"remote_id"`
	Name        string           `json:"name"`
	Tracks      []StreamingTrack `json:"tracks"`
	CoverURL    *string          `json:"cover_url"`
	Description *string          `json:"description"`
	TrackCount  *uint32          `json:"track_count"`
	Creator     *string          `json:"creator"`
	UpdatedAtMS *uint64          `json:"updated_at_ms"`
	NextCursor  *string          `json:"next_cursor"`
	Section     string           `json:"section"`
}

type PlayableMatchTarget struct {
	SourceID      string `json:"source_id"`
	RemoteTrackID string `json:"remote_track_id"`
}

type PlayableMatch struct {
	Remembered *PlayableMatchTarget `json:"remembered"`
	Candidates []StreamingTrack     `json:"candidates"`
}

type LibraryDecisionMeta struct {
	Title         *string `json:"title"`
	Artist        *string `json:"artist"`
	Album         *string `json:"album"`
	Format        string  `json:"format"`
	BitRateBps    *uint32 `json:"bit_rate_bps"`
	DurationMS    *uint64 `json:"duration_ms"`
	FileSizeBytes uint64  `json:"file_size_bytes"`
}

type ImportConflictPrompt struct {
	SourceID      string              `json:"source_id"`
	RemoteTrackID string              `json:"remote_track_id"`
	Library       LibraryDecisionMeta `json:"library"`
	Incoming      LibraryDecisionMeta `json:"incoming"`
}

type StreamingImportFailureReason string

const (
	StreamingImportFailureRefusal      StreamingImportFailureReason = "refusal"
	StreamingImportFailureCancelled    StreamingImportFailureReason = "cancelled"
	StreamingImportFailureImportFailed StreamingImportFailureReason = "import_failed"
)

type StreamingImportFailure struct {
	RemoteTrackID string                       `json:"remote_track_id"`
	Title         string                       `json:"title"`
	Artist        string                       `json:"artist"`
	Reason        StreamingImportFailureReason `json:"reason"`
	Refusal       *ImportRefusal               `json:"refusal"`
}

type StreamingImportStatus string

const (
	StreamingImportAwaitingDecision StreamingImportStatus = "awaiting_decision"
	StreamingImportCompleted        StreamingImportStatus = "completed"
)

type StreamingImportProgress struct {
	SourceID        string                   `json:"source_id"`
	JobID           string                   `json:"job_id"`
	Status          StreamingImportStatus    `json:"status"`
	ImportedSongIDs []string                 `json:"imported_song_ids"`
	Failed          []StreamingImportFailure `json:"failed"`
	PlaylistID      *string                  `json:"playlist_id"`
	Conflict        *ImportConflictPrompt    `json:"conflict"`
}

type StreamingImportTrackState struct {
	Kind    string                        `json:"kind"`
	Percent *uint8                        `json:"percent,omitempty"`
	SongID  string                        `json:"song_id,omitempty"`
	Refusal *ImportRefusal                `json:"refusal,omitempty"`
	Reason  *StreamingImportFailureReason `json:"reason,omitempty"`
}

type StreamingImportEvent struct {
	SourceID      string                    `json:"source_id"`
	JobID         string                    `json:"job_id"`
	RemoteTrackID string                    `json:"remote_track_id"`
	Title         string                    `json:"title"`
	Artist        string                    `json:"artist"`
	State         StreamingImportTrackState `json:"state"`
	Completed     uint32                    `json:"completed"`
	Total         uint32                    `json:"total"`
}

type StreamingImportJob struct {
	SourceID  string                         `json:"source_id"`
	JobID     string                         `json:"job_id"`
	Phase     string                         `json:"phase"`
	Completed uint32                         `json:"completed"`
	Total     uint32                         `json:"total"`
	Tracks    []StreamingImportTrackSnapshot `json:"tracks"`
}

type StreamingImportTrackSnapshot struct {
	RemoteTrackID string                    `json:"remote_track_id"`
	Title         string                    `json:"title"`
	Artist        string                    `json:"artist"`
	State         StreamingImportTrackState `json:"state"`
}

type SourceRegistry struct {
	URL         string     `json:"url"`
	RegistryID  string     `json:"registry_id"`
	DisplayName string     `json:"display_name"`
	Homepage    string     `json:"homepage"`
	RefreshedAt *uint64    `json:"refreshed_at"`
	LastError   *HostError `json:"last_error"`
	Official    bool       `json:"official"`
}

// CommunityRepository is a GitHub repository whose author says that it releases
// a Streaming Source.
type CommunityRepository struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	RegistryURL string `json:"registry_url"`
}

type MarketVersion struct {
	Version              string   `json:"version"`
	Size                 uint64   `json:"size"`
	ResourceOrigins      []string `json:"resource_origins"`
	MediaOrigins         []string `json:"media_origins"`
	Capabilities         []string `json:"capabilities"`
	OptionalCapabilities []string `json:"optional_capabilities,omitempty"`
}

type MarketInstall struct {
	Version       string  `json:"version"`
	PinnedVersion *string `json:"pinned_version"`
}

type MarketUpdate struct {
	Version           string   `json:"version"`
	AddedOrigins      []string `json:"added_origins"`
	AddedCapabilities []string `json:"added_capabilities"`
	RequiresConsent   bool     `json:"requires_consent"`
}

type SourceMarketEntry struct {
	RegistryID          string          `json:"registry_id"`
	PackageID           string          `json:"package_id"`
	SourceID            string          `json:"source_id"`
	Name                string          `json:"name"`
	Description         string          `json:"description"`
	License             string          `json:"license"`
	Versions            []MarketVersion `json:"versions"`
	Installed           *MarketInstall  `json:"installed"`
	Update              *MarketUpdate   `json:"update"`
	InstallableVersion  *string         `json:"installable_version"`
	RequiredHostVersion *string         `json:"required_host_version"`
}

type VideoUnavailableReason string

const (
	VideoInvalidURL    VideoUnavailableReason = "invalid_url"
	VideoAgeRestricted VideoUnavailableReason = "age_restricted"
	VideoPrivate       VideoUnavailableReason = "private"
	VideoUnavailable   VideoUnavailableReason = "unavailable"
)

type VideoQueueItem struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	Channel      string  `json:"channel"`
	DurationMS   *uint64 `json:"duration_ms"`
	ThumbnailURL *string `json:"thumbnail_url"`
	WatchURL     string  `json:"watch_url"`
}

type YoutubeResolution struct {
	SourceID    string                  `json:"source_id"`
	URL         string                  `json:"url"`
	Items       []VideoQueueItem        `json:"items"`
	Unavailable *VideoUnavailableReason `json:"unavailable,omitempty"`
}
