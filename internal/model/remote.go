package model

type RemoteProvider string

const (
	RemoteProviderGoogleDrive RemoteProvider = "google_drive"
	RemoteProviderDropbox     RemoteProvider = "dropbox"
	RemoteProviderWebDAV      RemoteProvider = "webdav"
)

type RemoteConnectionConfig struct {
	Type          RemoteProvider `json:"type"`
	OAuthClientID string         `json:"oauth_client_id,omitempty"`
	AppKey        string         `json:"app_key,omitempty"`
	ServerURL     string         `json:"server_url,omitempty"`
	// WebDAVPassword is transient input only. It is intentionally never
	// serialized; the password lives in the platform credential store.
	WebDAVPassword string `json:"-"`
	CredentialKey  string `json:"credential_key,omitempty"`
}

type LibraryKind string

const (
	LibraryKindLocal        LibraryKind = "local"
	LibraryKindRemote       LibraryKind = "remote"
	LibraryKindSyncedFolder LibraryKind = "synced_folder"
)

type RegisteredLibrary struct {
	Kind              LibraryKind             `json:"kind"`
	ID                string                  `json:"id"`
	DisplayName       string                  `json:"display_name"`
	RootPath          string                  `json:"root_path,omitempty"`
	Provider          *RemoteProvider         `json:"provider,omitempty"`
	AccountID         string                  `json:"account_id,omitempty"`
	RemoteRootLocator string                  `json:"remote_root_locator,omitempty"`
	RemotePathDisplay string                  `json:"remote_path_display,omitempty"`
	ConnectionConfig  *RemoteConnectionConfig `json:"connection_config,omitempty"`
	CachedDBPath      *string                 `json:"cached_db_path,omitempty"`
	RemoteRevision    *string                 `json:"remote_revision,omitempty"`
}

type RemoteLibraryConfig struct {
	ID                string                  `json:"id"`
	DisplayName       string                  `json:"display_name"`
	Provider          RemoteProvider          `json:"provider"`
	AccountID         string                  `json:"account_id"`
	RemoteRootLocator string                  `json:"remote_root_locator"`
	RemotePathDisplay string                  `json:"remote_path_display"`
	ConnectionConfig  *RemoteConnectionConfig `json:"connection_config"`
	CachedDBPath      *string                 `json:"cached_db_path"`
	RemoteRevision    *string                 `json:"remote_revision"`
}

type RemoteAuthState string

const (
	RemoteAuthPending RemoteAuthState = "pending"
	RemoteAuthReady   RemoteAuthState = "ready"
	RemoteAuthFailed  RemoteAuthState = "failed"
)

type RemoteAuthStart struct {
	SessionID        string         `json:"session_id"`
	Provider         RemoteProvider `json:"provider"`
	AuthorizationURL *string        `json:"authorization_url"`
	ExpiresAtMS      *int64         `json:"expires_at_ms"`
}

type RemoteAuthStatus struct {
	SessionID         string          `json:"session_id"`
	Provider          RemoteProvider  `json:"provider"`
	State             RemoteAuthState `json:"state"`
	RemoteRootLocator *string         `json:"remote_root_locator"`
	DisplayName       *string         `json:"display_name"`
	Error             *CommandError   `json:"error"`
}

type RemoteLibraryCandidate struct {
	Provider          RemoteProvider `json:"provider"`
	RemoteRootLocator string         `json:"remote_root_locator"`
	RemotePathDisplay string         `json:"remote_path_display"`
	DisplayName       string         `json:"display_name"`
	AccountID         *string        `json:"account_id"`
}

type UploadState string

const (
	UploadIdle      UploadState = "idle"
	UploadRunning   UploadState = "running"
	UploadCompleted UploadState = "completed"
	UploadFailed    UploadState = "failed"
)

type RemoteSyncStatus struct {
	SongID          string        `json:"song_id"`
	State           UploadState   `json:"state"`
	Percent         uint8         `json:"percent"`
	RemoteLibraryID *string       `json:"remote_library_id,omitempty"`
	Detail          *string       `json:"detail,omitempty"`
	Error           *CommandError `json:"error"`
}

type RemoteConflictSong struct {
	SongID string  `json:"song_id"`
	Title  *string `json:"title"`
	Artist *string `json:"artist"`
}

type RemoteConflict struct {
	OperationID      string               `json:"operation_id"`
	RemoteGeneration int64                `json:"remote_generation"`
	Songs            []RemoteConflictSong `json:"songs"`
	WholeRepository  bool                 `json:"whole_repository"`
}

type RemoteConflictResolution string

const (
	RemoteConflictKeepLocal RemoteConflictResolution = "keep_local"
	RemoteConflictUseRemote RemoteConflictResolution = "use_remote"
)

type RemoteOperationKind string

const (
	RemoteOperationPublish       RemoteOperationKind = "publish"
	RemoteOperationPull          RemoteOperationKind = "pull"
	RemoteOperationDownloadAsset RemoteOperationKind = "download_asset"
	RemoteOperationDeleteAsset   RemoteOperationKind = "delete_asset"
	RemoteOperationGC            RemoteOperationKind = "gc"
)

type RemoteOperationState string

const (
	RemoteOperationPrepared   RemoteOperationState = "prepared"
	RemoteOperationPending    RemoteOperationState = "pending"
	RemoteOperationRunning    RemoteOperationState = "running"
	RemoteOperationRetryWait  RemoteOperationState = "retry_wait"
	RemoteOperationCommitting RemoteOperationState = "committing"
	RemoteOperationVerifying  RemoteOperationState = "verifying"
	RemoteOperationCompleted  RemoteOperationState = "completed"
	RemoteOperationFailed     RemoteOperationState = "failed"
	RemoteOperationConflicted RemoteOperationState = "conflicted"
	RemoteOperationCancelled  RemoteOperationState = "cancelled"
)

type RemoteOperation struct {
	OperationID        string               `json:"operation_id"`
	LibraryID          string               `json:"library_id,omitempty"`
	Kind               RemoteOperationKind  `json:"operation_kind"`
	State              RemoteOperationState `json:"state"`
	ExpectedGeneration *int64               `json:"expected_generation"`
	TargetGeneration   *int64               `json:"target_generation"`
	AttemptCount       int64                `json:"attempt_count"`
	ErrorCode          *string              `json:"error_code"`
	ErrorDetail        *string              `json:"error_detail"`
	CreatedAtMS        int64                `json:"created_at_ms"`
	UpdatedAtMS        int64                `json:"updated_at_ms"`
	Percent            uint8                `json:"percent,omitempty"`
	Detail             *string              `json:"detail,omitempty"`
}

type RemoteCacheStats struct {
	UsedBytes   uint64 `json:"used_bytes"`
	LimitBytes  uint64 `json:"limit_bytes"`
	EntryCount  int    `json:"entry_count"`
	PinnedCount int    `json:"pinned_count"`
}

type RemoteDiagnostics struct {
	HasActiveRemote     bool              `json:"has_active_remote"`
	RepositoryID        *string           `json:"repository_id"`
	WriterID            *string           `json:"writer_id"`
	CommittedGeneration int64             `json:"committed_generation"`
	LocalBaseGeneration int64             `json:"local_base_generation"`
	LocalState          string            `json:"local_state"`
	LocalDBDigest       *string           `json:"local_db_digest"`
	ActiveOperationID   *string           `json:"active_operation_id"`
	LastSuccessAtMS     *int64            `json:"last_success_at_ms"`
	LastErrorCode       *string           `json:"last_error_code"`
	RecentOperations    []RemoteOperation `json:"recent_operations"`
	Conflict            *RemoteConflict   `json:"conflict"`
}

type RemoteManifest struct {
	SchemaVersion     uint32 `json:"schema_version"`
	RepositoryID      string `json:"repository_id"`
	Generation        int64  `json:"generation"`
	DatabasePath      string `json:"database_path"`
	DatabaseSizeBytes uint64 `json:"database_size_bytes"`
	DatabaseSHA256    string `json:"database_sha256"`
	CommittedAtMS     int64  `json:"committed_at_ms"`
	WriterID          string `json:"writer_id"`
	OperationID       string `json:"operation_id"`
}

type LibraryRegistrySnapshot struct {
	ActiveLibraryID          *string                   `json:"active_library_id"`
	Libraries                []RegisteredLibrary       `json:"libraries"`
	ActiveLibraryUnavailable *ActiveLibraryUnavailable `json:"active_library_unavailable"`
}

type ActiveLibraryUnavailable struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type DeleteLibraryResult struct {
	Registry                LibraryRegistrySnapshot `json:"registry"`
	RemoteRepositoryDeleted *bool                   `json:"remote_repository_deleted"`
}
