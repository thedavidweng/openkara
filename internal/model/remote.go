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
}

type RemoteAuthStatus struct {
	SessionID string          `json:"session_id"`
	Provider  RemoteProvider  `json:"provider"`
	State     RemoteAuthState `json:"state"`
	Error     *CommandError   `json:"error"`
}

type RemoteLibraryCandidate struct {
	Provider          RemoteProvider `json:"provider"`
	RemoteRootLocator string         `json:"remote_root_locator"`
	RemotePathDisplay string         `json:"remote_path_display"`
	DisplayName       string         `json:"display_name"`
	AccountID         *string        `json:"account_id"`
}

type RemoteCacheStats struct {
	UsedBytes   uint64 `json:"used_bytes"`
	LimitBytes  uint64 `json:"limit_bytes"`
	EntryCount  int    `json:"entry_count"`
	PinnedCount int    `json:"pinned_count"`
}

type RemoteReconcileProgress struct {
	LibraryID      string `json:"library_id"`
	Running        bool   `json:"running"`
	Finished       bool   `json:"finished"`
	Checked        int    `json:"checked"`
	Total          int    `json:"total"`
	AddedSongs     int    `json:"added_songs"`
	MissingEntries int    `json:"missing_entries"`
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

type UploadState string

const (
	UploadIdle      UploadState = "idle"
	UploadRunning   UploadState = "running"
	UploadCompleted UploadState = "completed"
	UploadFailed    UploadState = "failed"
	UploadSkipped   UploadState = "skipped"
)

type UploadStatusSnapshot struct {
	SongID          string        `json:"song_id"`
	State           UploadState   `json:"state"`
	Percent         uint8         `json:"percent"`
	RemoteLibraryID *string       `json:"remote_library_id,omitempty"`
	Detail          *string       `json:"detail,omitempty"`
	Error           *CommandError `json:"error,omitempty"`
}
