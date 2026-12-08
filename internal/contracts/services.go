// Package contracts freezes the subsystem boundaries used by the Go rewrite.
package contracts

import (
	"context"
	"io"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
)

type LibraryService interface {
	RegistrySnapshot(ctx context.Context) (model.LibraryRegistrySnapshot, error)
	AddLocalLibrary(ctx context.Context, rootPath string) (model.LibraryRegistrySnapshot, error)
	SelectLibrary(ctx context.Context, libraryID *string) (model.LibraryRegistrySnapshot, error)
	RenameLibrary(ctx context.Context, libraryID, displayName string) (model.LibraryRegistrySnapshot, error)
	DeleteLibrary(ctx context.Context, libraryID string, deleteFiles bool) (model.DeleteLibraryResult, error)
	CheckActiveLibraryAvailability(ctx context.Context) (model.LibraryRegistrySnapshot, error)

	ExpandImportPaths(ctx context.Context, paths []string) (model.ExpandedImportPaths, error)
	ImportCandidateDetails(ctx context.Context, paths []string) ([]model.ImportCandidateDetails, error)
	ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error)
	ListSongs(ctx context.Context) ([]model.Song, error)
	UpdateSongMetadata(ctx context.Context, songID string, title, artist *string) error
	SetSongInstrumental(ctx context.Context, songID string, instrumental bool) error
	SetSongLanguage(ctx context.Context, songID string, language *string) error
	DeleteSongs(ctx context.Context, songIDs []string) (model.DeleteSongsResult, error)
	RevealSong(ctx context.Context, songID string) error
	SongProperties(ctx context.Context, songID string) (model.SongProperties, error)
	CoverArt(ctx context.Context, songID string, size model.CoverArtSize) ([]byte, error)
	CheckLibraryIntegrity(ctx context.Context) (model.IntegrityReport, error)
	RemoveMissingLibraryEntries(ctx context.Context) (model.IntegrityCleanupResult, error)
	CopyDebugLogs(ctx context.Context) (string, error)

	ListPlaylists(ctx context.Context) ([]model.Playlist, error)
	CreatePlaylist(ctx context.Context, name string) (model.Playlist, error)
	RenamePlaylist(ctx context.Context, playlistID, name string) error
	DeletePlaylist(ctx context.Context, playlistID string) error
	AddSongsToPlaylist(ctx context.Context, playlistID string, songIDs []string) error
	RemoveSongFromPlaylist(ctx context.Context, playlistID, songID string) error
	PlaylistSongs(ctx context.Context, playlistID string) ([]model.PlaylistTrack, error)
	RotationState(ctx context.Context) (model.RotationState, error)
	SetRotationSingers(ctx context.Context, singers []string) error
	AdvanceRotation(ctx context.Context) error
	SetRotationMode(ctx context.Context, mode model.RotationMode) error
	SetRotationActive(ctx context.Context, active bool) error
	AssignSingerToQueueEntry(ctx context.Context, entryID string, singer *string) error
}

type PlaybackPrepareOptions struct {
	SongID    string `json:"song_id"`
	StartMS   uint64 `json:"start_ms"`
	Autoplay  bool   `json:"autoplay"`
	Streaming bool   `json:"streaming,omitempty"`
}

type AudioService interface {
	Snapshot(ctx context.Context) (model.PlaybackSnapshot, error)
	Load(ctx context.Context, songID string, startMS uint64, autoplay bool) (model.PlaybackSnapshot, error)
	Play(ctx context.Context) (model.PlaybackSnapshot, error)
	Pause(ctx context.Context) (model.PlaybackSnapshot, error)
	Stop(ctx context.Context) (model.PlaybackSnapshot, error)
	Seek(ctx context.Context, positionMS uint64) (model.PlaybackSnapshot, error)
	SetVolume(ctx context.Context, volume float32) (model.PlaybackSnapshot, error)
	SetStemLevels(ctx context.Context, levels model.StemLevels) (model.PlaybackSnapshot, error)
	AttachStems(ctx context.Context, songID string, stems model.StemPaths) (model.PlaybackSnapshot, error)
	DetachStems(ctx context.Context) (model.PlaybackSnapshot, error)
	SetPitchSemitones(ctx context.Context, semitones int8) (model.PlaybackSnapshot, error)
	SetTempoRate(ctx context.Context, rate float32) (model.PlaybackSnapshot, error)
	SetEqEnabled(ctx context.Context, enabled bool) (model.PlaybackSnapshot, error)
	SetEqGains(ctx context.Context, gains [5]float32) (model.PlaybackSnapshot, error)
	SetCrossfade(ctx context.Context, settings model.CrossfadeSettings) error
	PrepareNext(ctx context.Context, prepared *PlaybackPrepareOptions) error
	CancelPreparedNext(ctx context.Context, expectedGeneration uint64) error
	InvalidateDeletedSongs(ctx context.Context, songIDs []string) error
	Enqueue(ctx context.Context, songIDs []string, singer string) ([]model.QueueItem, error)
	PlayNext(ctx context.Context, songIDs []string, singer string) ([]model.QueueItem, error)
	RemoveFromQueue(ctx context.Context, entryID string) error
	ReorderQueue(ctx context.Context, entryID string, toIndex int) error
	SetQueueOrder(ctx context.Context, entryIDs []string) error
	ClearQueue(ctx context.Context) error
	AssignSinger(ctx context.Context, entryID string, singer string) error
	PlayStream(ctx context.Context, preview model.StreamingPreview) error
	PeakLevels(ctx context.Context) (model.PeakLevels, error)
	Waveform(ctx context.Context, songID string, buckets int) (model.WaveformData, error)
}

type CdgService interface {
	Status(ctx context.Context) (model.CdgStatus, error)
	Frame(ctx context.Context) (model.CdgFrame, error)
	InvalidateDeletedSongs(ctx context.Context, songIDs []string) error
}

type SeparatorService interface {
	Status(ctx context.Context, songID string) (model.SeparationStatus, error)
	AllStatuses(ctx context.Context) (map[string]model.SeparationStatus, error)
	Separate(ctx context.Context, songID string) (model.SeparationStatus, error)
	Cancel(ctx context.Context, songID string) error
	DeleteStems(ctx context.Context, songID string) error
	UpgradeStems(ctx context.Context, songID string, vocals bool) (model.SeparationStatus, error)
	DowngradeStems(ctx context.Context, songID string) (model.SeparationStatus, error)
	StartBatch(ctx context.Context, songIDs []string) error
	CancelBatch(ctx context.Context) error
	BatchStatus(ctx context.Context) (model.BatchSeparationStatus, error)
	ModelStatus(ctx context.Context, variant *model.ModelVariant) (model.ModelStatus, error)
	EnsureModel(ctx context.Context, variant model.ModelVariant) error
	RemoveModel(ctx context.Context, variant model.ModelVariant) error
	ModelUpdateReport(ctx context.Context) (model.ModelUpdateReport, error)
	InstallModelUpdate(ctx context.Context, variant model.ModelVariant) error
	RuntimeStatus(ctx context.Context) (model.RuntimeStatus, error)
	PrepareRuntime(ctx context.Context) error
	DeleteRuntime(ctx context.Context) error
	RuntimeUpdateReport(ctx context.Context) (model.RuntimeUpdateReport, error)
	InstallRuntimeUpdate(ctx context.Context) error
}

type LyricsService interface {
	Lyrics(ctx context.Context, songID string, positionMS *uint64) (model.LyricsDocument, error)
	FetchOnline(ctx context.Context, songID string) (model.LyricsFetchResult, error)
	RetryWordTimed(ctx context.Context, songID string) (model.LyricsFetchResult, error)
	Save(ctx context.Context, songID string, rawLRC string) error
	Import(ctx context.Context, songID, sourcePath string) error
	Delete(ctx context.Context, songID string) error
	SetOffset(ctx context.Context, songID string, offsetMS int64) error
	InvalidateDeletedSongs(ctx context.Context, songIDs []string) error
}

type SourceHostService interface {
	ListSources(ctx context.Context) ([]model.StreamingSource, error)
	InstallSource(ctx context.Context, registryID, packageID, version string, pinnedVersion *string) error
	UpdateSource(ctx context.Context, sourceID string) error
	RemoveSource(ctx context.Context, sourceID string) error
	SetSourceEnabled(ctx context.Context, sourceID string, enabled bool) error
	ListRegistries(ctx context.Context) ([]model.SourceRegistry, error)
	AddRegistry(ctx context.Context, url string) ([]model.SourceRegistry, error)
	RemoveRegistry(ctx context.Context, registryID string) ([]model.SourceRegistry, error)
	RefreshRegistries(ctx context.Context) ([]model.SourceRegistry, error)
	MarketEntries(ctx context.Context) ([]model.SourceMarketEntry, error)
	Session(ctx context.Context, sourceID string) (model.StreamingSession, error)
	BeginSignIn(ctx context.Context, sourceID string) (model.SignInChallenge, error)
	PollSignIn(ctx context.Context, sourceID, challengeID string) (model.AuthPollResult, error)
	CancelSignIn(ctx context.Context, sourceID, challengeID string) error
	SignOut(ctx context.Context, sourceID string) error
}

type CatalogService interface {
	Browse(ctx context.Context, sourceID string, cursor *string) (model.StreamingTrackListing, error)
	Search(ctx context.Context, sourceID, query string, cursor *string) (model.StreamingTrackListing, error)
	ListPlaylists(ctx context.Context, sourceID string, cursor *string) (model.StreamingPlaylistListing, error)
	Playlist(ctx context.Context, sourceID, playlistID string, cursor *string) (model.StreamingPlaylistDetail, error)
	ResolveMatch(ctx context.Context, songID string) (model.PlayableMatch, error)
	Preview(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error)
	RememberPlayableMatch(ctx context.Context, sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID string) error
	ImportTracks(ctx context.Context, sourceID string, trackIDs []string) (model.StreamingImportProgress, error)
	ImportPlaylist(ctx context.Context, sourceID, playlistID string) (model.StreamingImportProgress, error)
	ImportJob(ctx context.Context, sourceID, jobID string) (model.StreamingImportJob, error)
	CancelImport(ctx context.Context, sourceID, jobID string) error
	ResolveImportConflict(ctx context.Context, sourceID, jobID string, overwrite bool) (model.StreamingImportProgress, error)
	ResolveYouTube(ctx context.Context, url string) (model.YoutubeResolution, error)
	SetYouTubeEnabled(ctx context.Context, enabled bool) error
}

type RemoteService interface {
	BeginAuth(ctx context.Context, provider model.RemoteProvider, config model.RemoteConnectionConfig) (model.RemoteAuthStart, error)
	PollAuth(ctx context.Context, sessionID string) (model.RemoteAuthStatus, error)
	CancelAuth(ctx context.Context, sessionID string) error
	OpenAuthorizationURL(ctx context.Context, url string) error
	ListRemoteRoots(ctx context.Context, provider model.RemoteProvider, config model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error)
	AddRemoteLibrary(ctx context.Context, candidate model.RemoteLibraryCandidate, config model.RemoteConnectionConfig) (model.LibraryRegistrySnapshot, error)
	Sync(ctx context.Context) error
	UploadSong(ctx context.Context, songID string) error
	DeleteRemoteSong(ctx context.Context, songID string) error
	Diagnostics(ctx context.Context) (model.RemoteDiagnostics, error)
	ResolveConflict(ctx context.Context, operationID string, resolution model.RemoteConflictResolution, songIDs []string) error
	CacheStats(ctx context.Context) (model.RemoteCacheStats, error)
	SetCacheLimit(ctx context.Context, bytes uint64) error
	ClearCache(ctx context.Context) error
	PinSong(ctx context.Context, songHash string) error
	UnpinSong(ctx context.Context, songHash string) error
	IsPinned(ctx context.Context, songHash string) bool
	OpenRangeReader(ctx context.Context, songHash string) (io.ReadSeekCloser, int64, error)
}

type AirPlayService interface {
	OutputState(ctx context.Context) (model.AirPlayState, error)
	SetMode(ctx context.Context, mode model.AirPlayAudienceMode, monitorID *string) (model.AirPlayState, error)
	ShowAudienceWindow(ctx context.Context, monitorID *string) error
	CloseAudienceWindow(ctx context.Context) error
	ListMonitors(ctx context.Context) ([]model.MonitorInfo, error)
	SyncAudience(ctx context.Context, state model.AudienceState) error
}

// RuntimeServices is the dependency root wired once at startup and passed to
// UI/worker composition roots. Interfaces stay nil until their subsystem is
// implemented in Phase 2; foundation services are concrete.
type RuntimeServices struct {
	Library    LibraryService
	Audio      AudioService
	CDG        CdgService
	Separator  SeparatorService
	Lyrics     LyricsService
	SourceHost SourceHostService
	Catalog    CatalogService
	Remote     RemoteService
	AirPlay    AirPlayService

	Config      *config.Manager
	Events      *events.Bus
	I18n        *i18n.Translator
	Credentials credentials.Store
}
