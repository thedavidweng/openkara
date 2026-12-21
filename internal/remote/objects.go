package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func (s *Service) ManagedObjectExists(ctx context.Context, libraryID, objectPath string) (bool, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return false, err
	}
	lib := s.findLibrary(libraryID)
	if lib == nil || lib.Kind != model.LibraryKindRemote {
		return false, errors.New("cloud remote library not found")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return false, err
	}
	_, _, err = rt.store.Stat(ctx, objectPath)
	if err == ErrNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// OpenObject streams an artwork or stem object of the active remote library
// through the media cache.
func (s *Service) OpenObject(ctx context.Context, objectPath string) (*RangeReader, error) {
	if err := ValidateObjectPath(objectPath); err != nil || !(strings.HasPrefix(objectPath, "artwork/") || strings.HasPrefix(objectPath, "stems/") || strings.HasPrefix(objectPath, "media/") || strings.HasPrefix(objectPath, "media-g/")) {
		return nil, ErrIntegrity
	}
	lib := s.findLibrary(s.activeLibraryID())
	if lib == nil || lib.Kind != model.LibraryKindRemote {
		return nil, errors.New("no active cloud remote library")
	}
	rt, err := s.runtimeFor(ctx, *lib)
	if err != nil {
		return nil, err
	}
	return s.cache.OpenRangeReader(ctx, rt.store, lib.ID, objectPath, 0)
}

// ReadArtwork fetches a whole artwork object of the active remote library.
func (s *Service) ReadArtwork(ctx context.Context, objectPath string) ([]byte, error) {
	if !strings.HasPrefix(objectPath, "artwork/") {
		return nil, ErrIntegrity
	}
	reader, err := s.OpenObject(ctx, objectPath)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(reader)
}

type objectDeleter interface {
	Delete(ctx context.Context, path string) error
}

type emptyFolderDeleter interface {
	DeleteFolderIfEmpty(ctx context.Context, path string) error
}

func remoteOwnedObjectPaths(dbPath string) []string {
	paths := []string{snapshotObject, ".openkara-library"}
	if media, err := referencedMedia(dbPath); err == nil {
		seen := map[string]bool{snapshotObject: true, ".openkara-library": true}
		for _, ref := range media {
			if !seen[ref.Path] {
				seen[ref.Path] = true
				paths = append(paths, ref.Path)
			}
		}
	}
	return paths
}

func remoteDeletionFolders(paths []string) []string {
	set := map[string]bool{"media": true, "media-g": true, "stems": true, "artwork": true}
	for _, objectPath := range paths {
		for _, dir := range directoryChain(pathDir(objectPath)) {
			set[dir] = true
		}
	}
	out := make([]string, 0, len(set))
	for dir := range set {
		out = append(out, dir)
	}
	sort.Slice(out, func(i, j int) bool {
		idepth, jdepth := strings.Count(out[i], "/"), strings.Count(out[j], "/")
		if idepth != jdepth {
			return idepth > jdepth
		}
		return out[i] < out[j]
	})
	return append(out, "")
}

func pathDir(objectPath string) string {
	dir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(objectPath)))
	if dir == "." {
		return ""
	}
	return dir
}

func deleteRemoteOwnedObjects(ctx context.Context, store Store, dbPath string) error {
	deleter, ok := store.(objectDeleter)
	if !ok {
		return errors.New("remote provider does not support deletion")
	}
	var firstErr error
	remember := func(err error) {
		if err != nil && !errors.Is(err, ErrNotFound) && firstErr == nil {
			firstErr = err
		}
	}
	paths := remoteOwnedObjectPaths(dbPath)
	for _, objectPath := range paths {
		remember(deleter.Delete(ctx, objectPath))
	}
	// Cloud folder deletes are unconditional recursive deletes after a separate
	// emptiness check, so a concurrent upload can be destroyed. Only the local
	// filesystem has an atomic empty-directory remove; leave empty cloud folders behind.
	if _, local := store.(*FileStore); local {
		if folders, ok := store.(emptyFolderDeleter); ok {
			for _, dir := range remoteDeletionFolders(paths) {
				remember(folders.DeleteFolderIfEmpty(ctx, dir))
			}
		}
	}
	return firstErr
}

// DeleteLibrary unregisters a synced repository. deleteRemote also asks the
// provider to delete the hosted repository contents; access failures do not
// block local cleanup and are reported through RemoteRepositoryDeleted=false.
func (s *Service) DeleteLibrary(ctx context.Context, libraryID string, deleteRemote bool) (model.DeleteLibraryResult, error) {
	var victim *model.RegisteredLibrary
	cfg := s.cfg.Config()
	for i := range cfg.Libraries {
		if cfg.Libraries[i].ID == libraryID {
			copy := cfg.Libraries[i]
			victim = &copy
		}
	}
	if victim == nil {
		return model.DeleteLibraryResult{}, fmt.Errorf("library %s not found", libraryID)
	}
	if !syncedLibraryKind(victim.Kind) {
		return model.DeleteLibraryResult{}, errors.New("local library deletion is handled by the library service")
	}

	var deleted *bool
	if deleteRemote {
		remoteDeleted := false
		var store Store
		var err error
		unsafeDriveRoot := victim.Provider != nil && *victim.Provider == model.RemoteProviderGoogleDrive && (victim.RemoteRootLocator == "" || victim.RemoteRootLocator == "root")
		if victim.Kind == model.LibraryKindSyncedFolder {
			store = NewFileStore(victim.RootPath)
		} else if !unsafeDriveRoot {
			var rt *libraryRuntime
			rt, err = s.runtimeFor(ctx, *victim)
			if rt != nil {
				store = rt.store
			}
		}
		if err == nil && store != nil {
			remoteDeleted = deleteRemoteOwnedObjects(ctx, store, liveDBPath(s.dbRootFor(*victim))) == nil
		}
		deleted = &remoteDeleted
	}

	wasActive := cfg.ActiveLibraryID != nil && *cfg.ActiveLibraryID == libraryID
	if wasActive && s.library.CloseActive != nil {
		s.library.CloseActive()
	}
	if err := s.cfg.Update(func(c *config.AppConfig) {
		out := c.Libraries[:0]
		for _, lib := range c.Libraries {
			if lib.ID != libraryID {
				out = append(out, lib)
			}
		}
		c.Libraries = out
		if c.ActiveLibraryID != nil && *c.ActiveLibraryID == libraryID {
			c.ActiveLibraryID = nil
			if len(out) > 0 {
				c.ActiveLibraryID = &out[0].ID
			}
		}
	}); err != nil {
		return model.DeleteLibraryResult{}, err
	}
	if s.creds != nil {
		_ = s.creds.Delete(credentialServiceName, libraryID)
	}
	s.retireRuntime(libraryID)
	_ = os.RemoveAll(s.liveRoot(libraryID))
	if wasActive && s.library.OpenActive != nil {
		_ = s.library.OpenActive()
	}
	snap := model.LibraryRegistrySnapshot{ActiveLibraryID: s.cfg.Config().ActiveLibraryID, Libraries: s.cfg.Config().Libraries}
	return model.DeleteLibraryResult{Registry: snap, RemoteRepositoryDeleted: deleted}, nil
}

func (s *Service) CacheStats(ctx context.Context) (model.RemoteCacheStats, error) {
	return s.cache.Stats(ctx)
}

func (s *Service) SetCacheLimit(ctx context.Context, bytes uint64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.cache.SetLimit(bytes)
	return nil
}

func (s *Service) ClearCache(ctx context.Context) error { return s.cache.Clear(ctx) }

func (s *Service) setSongPinned(ctx context.Context, songHash string, pinned bool) error {
	rel, err := s.portableMediaPath(ctx, songHash)
	if err != nil {
		return err
	}
	if pinned {
		return s.cache.Pin(ctx, s.activeLibraryID(), rel)
	}
	return s.cache.Unpin(ctx, s.activeLibraryID(), rel)
}

func (s *Service) PinSong(ctx context.Context, songHash string) error {
	return s.setSongPinned(ctx, songHash, true)
}

func (s *Service) UnpinSong(ctx context.Context, songHash string) error {
	return s.setSongPinned(ctx, songHash, false)
}

func (s *Service) portableMediaPath(ctx context.Context, songHash string) (string, error) {
	if s.library.SongMediaPath == nil {
		return "", errors.New("library service media lookup is unavailable")
	}
	rel, err := s.library.SongMediaPath(ctx, songHash)
	if err != nil {
		return "", err
	}
	rel = strings.ReplaceAll(rel, "\\", "/")
	if err := ValidateObjectPath(rel); err != nil || (!strings.HasPrefix(rel, "media/") && !strings.HasPrefix(rel, "media-g/")) {
		return "", ErrIntegrity
	}
	return rel, nil
}

func validRegularLocalFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// MaterializeStem downloads a portable cloud stem object into the library's
// local working copy and returns that local path. It is used by operations
// such as four-to-two-stem downgrading, which must decode bytes rather than
// stream playback.
func (s *Service) MaterializeStem(ctx context.Context, songID, objectPath string) (string, error) {
	cfgValue := s.cfg.Config()
	active := cfgValue.ActiveLibrary()
	if active == nil || active.Kind != model.LibraryKindRemote {
		return "", os.ErrNotExist
	}
	rel := strings.ReplaceAll(objectPath, "\\", "/")
	prefix := "stems/" + songID + "/"
	if err := ValidateObjectPath(rel); err != nil || !strings.HasPrefix(rel, prefix) {
		return "", ErrIntegrity
	}
	rt, err := s.runtimeFor(ctx, *active)
	if err != nil {
		return "", err
	}
	local := filepath.Join(s.dbRootFor(*active), filepath.FromSlash(rel))
	if validRegularLocalFile(local) {
		return local, nil
	}
	reader, err := s.cache.OpenRangeReader(ctx, rt.store, active.ID, rel, 0)
	if err != nil {
		return "", err
	}
	defer reader.Close()
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		return "", err
	}
	out, err := os.CreateTemp(filepath.Dir(local), ".stem-download-*")
	if err != nil {
		return "", err
	}
	tmp := out.Name()
	_, copyErr := io.Copy(out, reader)
	syncErr := out.Sync()
	closeErr := out.Close()
	if err := firstError(copyErr, syncErr, closeErr); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, local); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return local, nil
}

func (s *Service) openRangeReaderMode(ctx context.Context, songID string, background bool) (io.ReadSeekCloser, int64, error) {
	cfgValue := s.cfg.Config()
	active := cfgValue.ActiveLibrary()
	if active == nil || active.Kind != model.LibraryKindRemote {
		return nil, 0, os.ErrNotExist
	}
	rt, err := s.runtimeFor(ctx, *active)
	if err != nil {
		return nil, 0, err
	}
	rel, err := s.portableMediaPath(ctx, songID)
	if err != nil {
		return nil, 0, err
	}
	var reader *RangeReader
	if background {
		reader, err = s.cache.OpenBackgroundRangeReader(ctx, rt.store, active.ID, rel, 0)
	} else {
		reader, err = s.cache.OpenRangeReader(ctx, rt.store, active.ID, rel, 0)
	}
	if err != nil {
		return nil, 0, err
	}
	return reader, int64(reader.Size()), nil
}

func (s *Service) OpenRangeReader(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error) {
	return s.openRangeReaderMode(ctx, songID, false)
}

// OpenBackgroundRangeReader opens a low-priority media stream (for waveforms
// and background pre-warming) that yields to foreground playback demand.
func (s *Service) OpenBackgroundRangeReader(ctx context.Context, songID string) (io.ReadSeekCloser, int64, error) {
	return s.openRangeReaderMode(ctx, songID, true)
}

// WarmMedia prefetches the leading bytes (and tail probe block for OGG/M4A) of
// a remote song's stems or original audio into MediaCache at low priority so
// clicking Play starts with zero network round trips.
func (s *Service) WarmMedia(ctx context.Context, songID string, stemPaths []string, bytes uint64) {
	if bytes == 0 {
		bytes = cacheBlock
	}
	cfgValue := s.cfg.Config()
	active := cfgValue.ActiveLibrary()
	if active == nil || active.Kind != model.LibraryKindRemote {
		return
	}
	rt, err := s.runtimeFor(ctx, *active)
	if err != nil {
		return
	}
	targets := make([]string, 0, max(1, len(stemPaths)))
	for _, p := range stemPaths {
		if p == "" || filepath.IsAbs(p) {
			continue
		}
		rel := strings.ReplaceAll(p, "\\", "/")
		if ValidateObjectPath(rel) == nil && isImmutableMediaPath(rel) {
			targets = append(targets, rel)
		}
	}
	if len(targets) == 0 {
		rel, err := s.portableMediaPath(ctx, songID)
		if err != nil {
			return
		}
		targets = append(targets, rel)
	}
	var wg sync.WaitGroup
	for _, rel := range targets {
		wg.Add(1)
		go func(objectPath string) {
			defer wg.Done()
			reader, err := s.cache.OpenBackgroundRangeReader(ctx, rt.store, active.ID, objectPath, 0)
			if err != nil {
				return
			}
			size, rev := reader.Size(), reader.Revision()
			_ = reader.Close()
			if size == 0 {
				return
			}
			headEnd := min(bytes, size)
			var objWG sync.WaitGroup
			objWG.Add(1)
			go func() {
				defer objWG.Done()
				_ = s.cache.prefetchRangeMode(ctx, rt.store, active.ID, objectPath, rev, size, 0, headEnd, true)
			}()
			if needsTailProbe(objectPath) && size > headEnd {
				tailStart := rangeStart(size - 1)
				if tailStart >= headEnd {
					objWG.Add(1)
					go func() {
						defer objWG.Done()
						_ = s.cache.prefetchRangeMode(ctx, rt.store, active.ID, objectPath, rev, size, tailStart, size, true)
					}()
				}
			}
			objWG.Wait()
		}(rel)
	}
	wg.Wait()
}
