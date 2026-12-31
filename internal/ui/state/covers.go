package state

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/catalog"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

const coverCacheLimit = 256

type coverCacheKey struct {
	hash string
	size model.CoverArtSize
}

var decodeCoverBitmapFn = decodeCoverBitmap

var coverCache = struct {
	sync.Mutex
	items map[coverCacheKey]*ui.Signal[*ui.Bitmap]
	order []coverCacheKey
}{items: map[coverCacheKey]*ui.Signal[*ui.Bitmap]{}}

// CoverWorkerLimit returns the maximum number of concurrent cover decode and
// ambient blur operations.
func CoverWorkerLimit() int {
	return max(1, min(runtime.NumCPU(), 4))
}

var coverWorkSlots = make(chan struct{}, CoverWorkerLimit())

// CoverFetchLimit returns the maximum number of concurrent remote cover art
// network fetches.
func CoverFetchLimit() int {
	return 6
}

var coverFetchSlots = make(chan struct{}, CoverFetchLimit())

func acquireCoverFetchSlot(ctx context.Context) error {
	select {
	case coverFetchSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseCoverFetchSlot() {
	<-coverFetchSlots
}

// DoCoverWork bounds concurrent decode/blur CPU work; fetch before calling it.
func DoCoverWork[T any](fn func() T) T {
	coverWorkSlots <- struct{}{}
	defer func() { <-coverWorkSlots }()
	return fn()
}

func evictCoverCacheLocked(keep coverCacheKey) {
	for len(coverCache.order) > coverCacheLimit {
		oldest := coverCache.order[0]
		coverCache.order = slices.Delete(coverCache.order, 0, 1)
		if oldest == keep {
			continue
		}
		delete(coverCache.items, oldest)
	}
}

func clearFailedCoverCache(key coverCacheKey, sig *ui.Signal[*ui.Bitmap]) {
	coverCache.Lock()
	if coverCache.items[key] == sig && sig.Peek() == nil {
		delete(coverCache.items, key)
		if idx := slices.Index(coverCache.order, key); idx >= 0 {
			coverCache.order = slices.Delete(coverCache.order, idx, idx+1)
		}
	}
	coverCache.Unlock()
}

func (s *Store) storeCoverBitmap(key coverCacheKey, bitmap *ui.Bitmap) {
	coverCache.Lock()
	sig, ok := coverCache.items[key]
	if !ok {
		sig = ui.NewSignal[*ui.Bitmap](nil)
		coverCache.order = append(coverCache.order, key)
		coverCache.items[key] = sig
	}
	evictCoverCacheLocked(key)
	coverCache.Unlock()
	sig.Set(bitmap)
}

func decodeCoverBitmap(data []byte, size model.CoverArtSize) *ui.Bitmap {
	if len(data) == 0 {
		return nil
	}
	maxSide := map[model.CoverArtSize]int{model.CoverArtThumb: 96, model.CoverArtCard: 360, model.CoverArtPreview: 512}[size]
	bitmap, err := ui.DecodeBitmapScaled(data, maxSide)
	if err != nil {
		return nil
	}
	return bitmap
}

func coverLibraryRoot(cfg config.AppConfig) string {
	active := cfg.ActiveLibrary()
	if active == nil {
		return ""
	}
	if active.Kind == model.LibraryKindLocal || active.Kind == model.LibraryKindSyncedFolder {
		return active.RootPath
	}
	if active.CachedDBPath != nil {
		return filepath.Dir(*active.CachedDBPath)
	}
	return ""
}

// CoverBytesFromSong reads the cover of song from disk.
func CoverBytesFromSong(store *Store, song *model.Song, size model.CoverArtSize) []byte {
	if song == nil {
		return nil
	}
	path := ""
	if size == model.CoverArtThumb && song.ArtworkThumbPath != nil {
		path = *song.ArtworkThumbPath
	} else if size != model.CoverArtThumb {
		path = song.ArtworkPreviewPath
	}
	if path == "" {
		return nil
	}
	if _, remote := catalog.ParseArtworkURL(path); remote {
		if store == nil || store.Services == nil || store.Services.Catalog == nil {
			return nil
		}
		return store.Services.Catalog.CachedArtwork(path)
	}
	if !filepath.IsAbs(path) && store != nil && store.Services != nil && store.Services.Config != nil {
		if root := coverLibraryRoot(store.Services.Config.Config()); root != "" {
			path = filepath.Join(root, filepath.FromSlash(path))
		}
	}
	data, _ := os.ReadFile(path)
	return data
}

// LoadCoverBytes returns the cover of song, fetching what is not on disk. An
// online source's cover that does not load is only a missing picture, so it
// reports nothing.
func LoadCoverBytes(ctx context.Context, store *Store, song *model.Song, size model.CoverArtSize) ([]byte, error) {
	data, _, err := loadCoverBytes(ctx, store, song, size)
	return data, err
}

func loadCoverBytes(ctx context.Context, store *Store, song *model.Song, size model.CoverArtSize) ([]byte, bool, error) {
	data := CoverBytesFromSong(store, song, size)
	if len(data) != 0 || store.Services == nil {
		return data, false, nil
	}
	if _, remote := catalog.ParseArtworkURL(song.ArtworkPreviewPath); remote {
		if store.Services.Catalog == nil {
			return nil, false, nil
		}
		if err := acquireCoverFetchSlot(ctx); err != nil {
			return nil, true, nil
		}
		defer releaseCoverFetchSlot()
		if cached := CoverBytesFromSong(store, song, size); len(cached) != 0 {
			return cached, false, nil
		}
		data, err := store.Services.Catalog.Artwork(ctx, song.ArtworkPreviewPath)
		if err != nil {
			return nil, true, nil
		}
		return data, false, nil
	}
	if store.Services.Library == nil {
		return nil, false, nil
	}
	if err := acquireCoverFetchSlot(ctx); err != nil {
		return nil, true, err
	}
	defer releaseCoverFetchSlot()
	data, err := store.Services.Library.CoverArt(ctx, song.Hash, size)
	if err != nil {
		return nil, true, err
	}
	return data, false, nil
}

// ArtworkBitmap returns the cover behind an artwork URL from an online source.
// A cover that cannot be loaded keeps its placeholder.
func (s *Store) ArtworkBitmap(url *string, size model.CoverArtSize) *ui.Bitmap {
	if url == nil {
		return nil
	}
	return s.CoverBitmap(StreamedSong(*url, nil, nil, url, 0), size)
}

// StreamedSong describes a song that is not in the library.
func StreamedSong(id string, title, artist, artworkURL *string, durationMS int64) *model.Song {
	song := &model.Song{Hash: id, Title: title, Artist: artist, DurationMS: durationMS, ArtworkThumbPath: artworkURL}
	if artworkURL != nil {
		song.ArtworkPreviewPath = *artworkURL
	}
	return song
}

// CoverBitmap returns cached artwork and loads missing disk/service artwork in
// the background. Negative results stay marked so scrolling does not retry
// missing files every frame.
func (s *Store) CoverBitmap(song *model.Song, size model.CoverArtSize) *ui.Bitmap {
	if s == nil || song == nil || (!song.HasCoverArt && song.ArtworkThumbPath == nil && song.ArtworkPreviewPath == "") {
		return nil
	}
	key := coverCacheKey{hash: song.Hash, size: size}
	coverCache.Lock()
	if sig, ok := coverCache.items[key]; ok {
		coverCache.Unlock()
		return sig.Get()
	}
	sig := ui.NewSignal[*ui.Bitmap](nil)
	coverCache.order = append(coverCache.order, key)
	coverCache.items[key] = sig
	evictCoverCacheLocked(key)
	coverCache.Unlock()
	songCopy := *song
	s.Run("Load cover art", func(ctx context.Context) error {
		data, transientErr, err := loadCoverBytes(ctx, s, &songCopy, size)
		if transientErr || err != nil {
			clearFailedCoverCache(key, sig)
			return err
		}
		bitmap := DoCoverWork(func() *ui.Bitmap { return decodeCoverBitmapFn(data, size) })
		if bitmap == nil {
			return nil
		}
		s.dispatch(func() {
			s.storeCoverBitmap(key, bitmap)
			if sig.Peek() == nil {
				sig.Set(bitmap)
			}
		})
		return nil
	})
	return sig.Get()
}
