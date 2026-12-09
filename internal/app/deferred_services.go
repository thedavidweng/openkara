package app

import (
	"context"
	"io"
	"sync"
	"sync/atomic"

	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/model"
)

type deferredRuntimeServices struct {
	once    sync.Once
	started atomic.Bool
	done    chan struct{}
	init    func() (contracts.SourceHostService, contracts.CatalogService, contracts.RemoteService, error)

	mu      sync.RWMutex
	host    contracts.SourceHostService
	catalog contracts.CatalogService
	remote  contracts.RemoteService
	err     error
}

func newDeferredRuntimeServices(init func() (contracts.SourceHostService, contracts.CatalogService, contracts.RemoteService, error)) *deferredRuntimeServices {
	return &deferredRuntimeServices{done: make(chan struct{}), init: init}
}

func (d *deferredRuntimeServices) Start() {
	if d == nil {
		return
	}
	d.once.Do(func() {
		d.started.Store(true)
		go func() {
			host, catalogSvc, remoteSvc, err := d.init()
			d.mu.Lock()
			d.host = host
			d.catalog = catalogSvc
			d.remote = remoteSvc
			d.err = err
			d.mu.Unlock()
			close(d.done)
		}()
	})
}

func (d *deferredRuntimeServices) wait(ctx context.Context) error {
	if d == nil {
		return errDeferredServicesUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	d.Start()
	select {
	case <-d.done:
		d.mu.RLock()
		err := d.err
		d.mu.RUnlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *deferredRuntimeServices) sourceHost(ctx context.Context) (contracts.SourceHostService, error) {
	if err := d.wait(ctx); err != nil {
		return nil, err
	}
	d.mu.RLock()
	host := d.host
	d.mu.RUnlock()
	if host == nil {
		return nil, errDeferredServicesUnavailable
	}
	return host, nil
}

func (d *deferredRuntimeServices) catalogService(ctx context.Context) (contracts.CatalogService, error) {
	if err := d.wait(ctx); err != nil {
		return nil, err
	}
	d.mu.RLock()
	catalogSvc := d.catalog
	d.mu.RUnlock()
	if catalogSvc == nil {
		return nil, errDeferredServicesUnavailable
	}
	return catalogSvc, nil
}

func (d *deferredRuntimeServices) remoteService(ctx context.Context) (contracts.RemoteService, error) {
	if err := d.wait(ctx); err != nil {
		return nil, err
	}
	d.mu.RLock()
	remoteSvc := d.remote
	d.mu.RUnlock()
	if remoteSvc == nil {
		return nil, errDeferredServicesUnavailable
	}
	return remoteSvc, nil
}

func (d *deferredRuntimeServices) Close() error {
	if d == nil || !d.started.Load() {
		return nil
	}
	<-d.done
	d.mu.RLock()
	remoteSvc := d.remote
	d.mu.RUnlock()
	if closer, ok := remoteSvc.(interface{ Close() error }); ok {
		return closer.Close()
	}
	return nil
}

type deferredServicesError string

func (e deferredServicesError) Error() string { return string(e) }

const errDeferredServicesUnavailable = deferredServicesError("deferred runtime services unavailable")

type lazySourceHostService struct{ deferred *deferredRuntimeServices }

func (s lazySourceHostService) ListSources(ctx context.Context) ([]model.StreamingSource, error) {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return nil, err
	}
	return host.ListSources(ctx)
}
func (s lazySourceHostService) InstallSource(ctx context.Context, registryID, packageID, version string, pinnedVersion *string) error {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return err
	}
	return host.InstallSource(ctx, registryID, packageID, version, pinnedVersion)
}
func (s lazySourceHostService) UpdateSource(ctx context.Context, sourceID string) error {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return err
	}
	return host.UpdateSource(ctx, sourceID)
}
func (s lazySourceHostService) RemoveSource(ctx context.Context, sourceID string) error {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return err
	}
	return host.RemoveSource(ctx, sourceID)
}
func (s lazySourceHostService) SetSourceEnabled(ctx context.Context, sourceID string, enabled bool) error {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return err
	}
	return host.SetSourceEnabled(ctx, sourceID, enabled)
}
func (s lazySourceHostService) ListRegistries(ctx context.Context) ([]model.SourceRegistry, error) {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return nil, err
	}
	return host.ListRegistries(ctx)
}
func (s lazySourceHostService) AddRegistry(ctx context.Context, url string) ([]model.SourceRegistry, error) {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return nil, err
	}
	return host.AddRegistry(ctx, url)
}
func (s lazySourceHostService) RemoveRegistry(ctx context.Context, registryID string) ([]model.SourceRegistry, error) {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return nil, err
	}
	return host.RemoveRegistry(ctx, registryID)
}
func (s lazySourceHostService) RefreshRegistries(ctx context.Context) ([]model.SourceRegistry, error) {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return nil, err
	}
	return host.RefreshRegistries(ctx)
}
func (s lazySourceHostService) MarketEntries(ctx context.Context) ([]model.SourceMarketEntry, error) {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return nil, err
	}
	return host.MarketEntries(ctx)
}
func (s lazySourceHostService) Session(ctx context.Context, sourceID string) (model.StreamingSession, error) {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return model.StreamingSession{}, err
	}
	return host.Session(ctx, sourceID)
}
func (s lazySourceHostService) BeginSignIn(ctx context.Context, sourceID string) (model.SignInChallenge, error) {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return model.SignInChallenge{}, err
	}
	return host.BeginSignIn(ctx, sourceID)
}
func (s lazySourceHostService) PollSignIn(ctx context.Context, sourceID, challengeID string) (model.AuthPollResult, error) {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return model.AuthPollResult{}, err
	}
	return host.PollSignIn(ctx, sourceID, challengeID)
}
func (s lazySourceHostService) CancelSignIn(ctx context.Context, sourceID, challengeID string) error {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return err
	}
	return host.CancelSignIn(ctx, sourceID, challengeID)
}
func (s lazySourceHostService) SignOut(ctx context.Context, sourceID string) error {
	host, err := s.deferred.sourceHost(ctx)
	if err != nil {
		return err
	}
	return host.SignOut(ctx, sourceID)
}

type lazyCatalogService struct{ deferred *deferredRuntimeServices }

func (s lazyCatalogService) Browse(ctx context.Context, sourceID string, cursor *string) (model.StreamingTrackListing, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.StreamingTrackListing{}, err
	}
	return catalogSvc.Browse(ctx, sourceID, cursor)
}
func (s lazyCatalogService) Search(ctx context.Context, sourceID, query string, cursor *string) (model.StreamingTrackListing, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.StreamingTrackListing{}, err
	}
	return catalogSvc.Search(ctx, sourceID, query, cursor)
}
func (s lazyCatalogService) ListPlaylists(ctx context.Context, sourceID string, cursor *string) (model.StreamingPlaylistListing, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.StreamingPlaylistListing{}, err
	}
	return catalogSvc.ListPlaylists(ctx, sourceID, cursor)
}
func (s lazyCatalogService) Playlist(ctx context.Context, sourceID, playlistID string, cursor *string) (model.StreamingPlaylistDetail, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.StreamingPlaylistDetail{}, err
	}
	return catalogSvc.Playlist(ctx, sourceID, playlistID, cursor)
}
func (s lazyCatalogService) ResolveMatch(ctx context.Context, songID string) (model.PlayableMatch, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.PlayableMatch{}, err
	}
	return catalogSvc.ResolveMatch(ctx, songID)
}
func (s lazyCatalogService) Preview(ctx context.Context, sourceID, remoteTrackID string) (model.StreamingPreview, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.StreamingPreview{}, err
	}
	return catalogSvc.Preview(ctx, sourceID, remoteTrackID)
}
func (s lazyCatalogService) RememberPlayableMatch(ctx context.Context, sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID string) error {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return err
	}
	return catalogSvc.RememberPlayableMatch(ctx, sourceID, remoteTrackID, matchSourceID, matchRemoteTrackID)
}
func (s lazyCatalogService) ImportTracks(ctx context.Context, sourceID string, trackIDs []string) (model.StreamingImportProgress, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.StreamingImportProgress{}, err
	}
	return catalogSvc.ImportTracks(ctx, sourceID, trackIDs)
}
func (s lazyCatalogService) ImportPlaylist(ctx context.Context, sourceID, playlistID string) (model.StreamingImportProgress, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.StreamingImportProgress{}, err
	}
	return catalogSvc.ImportPlaylist(ctx, sourceID, playlistID)
}
func (s lazyCatalogService) ImportJob(ctx context.Context, sourceID, jobID string) (model.StreamingImportJob, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.StreamingImportJob{}, err
	}
	return catalogSvc.ImportJob(ctx, sourceID, jobID)
}
func (s lazyCatalogService) CancelImport(ctx context.Context, sourceID, jobID string) error {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return err
	}
	return catalogSvc.CancelImport(ctx, sourceID, jobID)
}
func (s lazyCatalogService) ResolveImportConflict(ctx context.Context, sourceID, jobID string, overwrite bool) (model.StreamingImportProgress, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.StreamingImportProgress{}, err
	}
	return catalogSvc.ResolveImportConflict(ctx, sourceID, jobID, overwrite)
}
func (s lazyCatalogService) ResolveYouTube(ctx context.Context, url string) (model.YoutubeResolution, error) {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return model.YoutubeResolution{}, err
	}
	return catalogSvc.ResolveYouTube(ctx, url)
}
func (s lazyCatalogService) SetYouTubeEnabled(ctx context.Context, enabled bool) error {
	catalogSvc, err := s.deferred.catalogService(ctx)
	if err != nil {
		return err
	}
	return catalogSvc.SetYouTubeEnabled(ctx, enabled)
}

type lazyRemoteService struct{ deferred *deferredRuntimeServices }

func (s lazyRemoteService) BeginAuth(ctx context.Context, provider model.RemoteProvider, config model.RemoteConnectionConfig) (model.RemoteAuthStart, error) {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return model.RemoteAuthStart{}, err
	}
	return remoteSvc.BeginAuth(ctx, provider, config)
}
func (s lazyRemoteService) PollAuth(ctx context.Context, sessionID string) (model.RemoteAuthStatus, error) {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return model.RemoteAuthStatus{}, err
	}
	return remoteSvc.PollAuth(ctx, sessionID)
}
func (s lazyRemoteService) CancelAuth(ctx context.Context, sessionID string) error {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return err
	}
	return remoteSvc.CancelAuth(ctx, sessionID)
}
func (s lazyRemoteService) OpenAuthorizationURL(ctx context.Context, url string) error {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return err
	}
	return remoteSvc.OpenAuthorizationURL(ctx, url)
}
func (s lazyRemoteService) ListRemoteRoots(ctx context.Context, provider model.RemoteProvider, config model.RemoteConnectionConfig) ([]model.RemoteLibraryCandidate, error) {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return nil, err
	}
	return remoteSvc.ListRemoteRoots(ctx, provider, config)
}
func (s lazyRemoteService) AddRemoteLibrary(ctx context.Context, candidate model.RemoteLibraryCandidate, config model.RemoteConnectionConfig) (model.LibraryRegistrySnapshot, error) {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return model.LibraryRegistrySnapshot{}, err
	}
	return remoteSvc.AddRemoteLibrary(ctx, candidate, config)
}
func (s lazyRemoteService) Sync(ctx context.Context) error {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return err
	}
	return remoteSvc.Sync(ctx)
}
func (s lazyRemoteService) UploadSong(ctx context.Context, songID string) error {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return err
	}
	return remoteSvc.UploadSong(ctx, songID)
}
func (s lazyRemoteService) DeleteRemoteSong(ctx context.Context, songID string) error {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return err
	}
	return remoteSvc.DeleteRemoteSong(ctx, songID)
}
func (s lazyRemoteService) Diagnostics(ctx context.Context) (model.RemoteDiagnostics, error) {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return model.RemoteDiagnostics{}, err
	}
	return remoteSvc.Diagnostics(ctx)
}
func (s lazyRemoteService) ResolveConflict(ctx context.Context, operationID string, resolution model.RemoteConflictResolution, songIDs []string) error {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return err
	}
	return remoteSvc.ResolveConflict(ctx, operationID, resolution, songIDs)
}
func (s lazyRemoteService) CacheStats(ctx context.Context) (model.RemoteCacheStats, error) {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return model.RemoteCacheStats{}, err
	}
	return remoteSvc.CacheStats(ctx)
}
func (s lazyRemoteService) SetCacheLimit(ctx context.Context, bytes uint64) error {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return err
	}
	return remoteSvc.SetCacheLimit(ctx, bytes)
}
func (s lazyRemoteService) ClearCache(ctx context.Context) error {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return err
	}
	return remoteSvc.ClearCache(ctx)
}
func (s lazyRemoteService) PinSong(ctx context.Context, songHash string) error {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return err
	}
	return remoteSvc.PinSong(ctx, songHash)
}
func (s lazyRemoteService) UnpinSong(ctx context.Context, songHash string) error {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return err
	}
	return remoteSvc.UnpinSong(ctx, songHash)
}
func (s lazyRemoteService) IsPinned(ctx context.Context, songHash string) bool {
	remoteSvc, err := s.deferred.remoteService(ctx)
	return err == nil && remoteSvc.IsPinned(ctx, songHash)
}
func (s lazyRemoteService) OpenRangeReader(ctx context.Context, songHash string) (io.ReadSeekCloser, int64, error) {
	remoteSvc, err := s.deferred.remoteService(ctx)
	if err != nil {
		return nil, 0, err
	}
	return remoteSvc.OpenRangeReader(ctx, songHash)
}
