package model

type ErrorCode string

const (
	ErrLibraryUnavailable            ErrorCode = "library_unavailable"
	ErrDatabaseUnavailable           ErrorCode = "database_unavailable"
	ErrRemoteRepositoryUnavailable   ErrorCode = "remote_repository_unavailable"
	ErrRemoteContention              ErrorCode = "remote_contention"
	ErrMediaReadFailed               ErrorCode = "media_read_failed"
	ErrSongNotFound                  ErrorCode = "song_not_found"
	ErrModelUnavailable              ErrorCode = "model_unavailable"
	ErrAudioDecodeFailed             ErrorCode = "audio_decode_failed"
	ErrAudioOutputUnavailable        ErrorCode = "audio_output_unavailable"
	ErrKaraokeNotReady               ErrorCode = "karaoke_not_ready"
	ErrLyricsNotReady                ErrorCode = "lyrics_not_ready"
	ErrNetworkUnavailable            ErrorCode = "network_unavailable"
	ErrInvalidPlaybackState          ErrorCode = "invalid_playback_state"
	ErrExecutionProviderUnavailable  ErrorCode = "execution_provider_unavailable"
	ErrRuntimePostDownloadTimeout    ErrorCode = "runtime_post_download_timeout"
	ErrSeparationFailed              ErrorCode = "separation_failed"
	ErrOnlineSourceDisabled          ErrorCode = "online_source_disabled"
	ErrStreamingAuthFailed           ErrorCode = "streaming_auth_failed"
	ErrStreamingSessionExpired       ErrorCode = "streaming_session_expired"
	ErrStreamingSourceUnavailable    ErrorCode = "streaming_source_unavailable"
	ErrStreamingUnsupportedOperation ErrorCode = "streaming_unsupported_operation"
	ErrStreamingSourceNotFound       ErrorCode = "streaming_source_not_found"
	ErrStreamingChallengeExpired     ErrorCode = "streaming_challenge_expired"
	ErrStreamingInvalidCursor        ErrorCode = "streaming_invalid_cursor"
	ErrStreamingWorkActive           ErrorCode = "streaming_work_active"
	ErrStreamingCancelled            ErrorCode = "streaming_cancelled"
	ErrVideoSourceUnavailable        ErrorCode = "video_source_unavailable"
	ErrInternal                      ErrorCode = "internal"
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
