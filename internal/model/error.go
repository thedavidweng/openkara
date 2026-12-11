package model

type ErrorCode string

const (
	ErrLibraryUnavailable           ErrorCode = "library_unavailable"
	ErrDatabaseUnavailable          ErrorCode = "database_unavailable"
	ErrRemoteRepositoryUnavailable  ErrorCode = "remote_repository_unavailable"
	ErrRemoteContention             ErrorCode = "remote_contention"
	ErrMediaReadFailed              ErrorCode = "media_read_failed"
	ErrSongNotFound                 ErrorCode = "song_not_found"
	ErrModelUnavailable             ErrorCode = "model_unavailable"
	ErrNetworkUnavailable           ErrorCode = "network_unavailable"
	ErrStreamUnavailable            ErrorCode = "stream_unavailable"
	ErrExecutionProviderUnavailable ErrorCode = "execution_provider_unavailable"
	ErrRuntimePostDownloadTimeout   ErrorCode = "runtime_post_download_timeout"
	ErrSeparationFailed             ErrorCode = "separation_failed"
	ErrMicrophonePermissionDenied   ErrorCode = "microphone_permission_denied"
	ErrMicrophoneUnavailable        ErrorCode = "microphone_unavailable"
	ErrInternal                     ErrorCode = "internal"
)

type FallbackAction string

const (
	FallbackRetry                  FallbackAction = "retry"
	FallbackRefreshLibrary         FallbackAction = "refresh_library"
	FallbackReimportSong           FallbackAction = "reimport_song"
	FallbackCheckAudioOutputDevice FallbackAction = "check_audio_output_device"
	FallbackStayInOriginalMode     FallbackAction = "stay_in_original_mode"
	FallbackShowEmptyState         FallbackAction = "show_empty_state"
	FallbackKeepCurrentState       FallbackAction = "keep_current_state"
)

type CommandError struct {
	Code      ErrorCode      `json:"code"`
	Message   string         `json:"message"`
	Retryable bool           `json:"retryable"`
	Fallback  FallbackAction `json:"fallback"`
}

func (e *CommandError) Error() string { return e.Message }
