package uistate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

const coverCacheLimit = 256

type coverCacheKey struct {
	hash string
	size model.CoverArtSize
}

type coverCacheEntry struct {
	bitmap  *ui.Bitmap
	loading bool
}

var CoverArtVersion = ui.NewSignal(0)

var coverCache struct {
	sync.Mutex
	items map[coverCacheKey]coverCacheEntry
	order []coverCacheKey
}

func cachedCoverBitmap(key coverCacheKey) *ui.Bitmap {
	coverCache.Lock()
	defer coverCache.Unlock()
	return coverCache.items[key].bitmap
}

func markCoverLoading(key coverCacheKey) bool {
	coverCache.Lock()
	defer coverCache.Unlock()
	if coverCache.items == nil {
		coverCache.items = map[coverCacheKey]coverCacheEntry{}
	}
	entry, ok := coverCache.items[key]
	if entry.loading || entry.bitmap != nil {
		return false
	}
	if !ok {
		coverCache.order = append(coverCache.order, key)
	}
	entry.loading = true
	coverCache.items[key] = entry
	return true
}

func (s *AppStore) storeCoverBitmap(key coverCacheKey, bitmap *ui.Bitmap) {
	coverCache.Lock()
	if coverCache.items == nil {
		coverCache.items = map[coverCacheKey]coverCacheEntry{}
	}
	if _, ok := coverCache.items[key]; !ok {
		coverCache.order = append(coverCache.order, key)
	}
	coverCache.items[key] = coverCacheEntry{bitmap: bitmap}
	for len(coverCache.order) > coverCacheLimit {
		oldest := coverCache.order[0]
		coverCache.order = slices.Delete(coverCache.order, 0, 1)
		delete(coverCache.items, oldest)
	}
	coverCache.Unlock()
	CoverArtVersion.Set(CoverArtVersion.Peek() + 1)
}

func decodeCoverBitmap(data []byte, size model.CoverArtSize) *ui.Bitmap {
	if len(data) == 0 {
		return nil
	}
	maxSide := 512
	if size == model.CoverArtThumb {
		maxSide = 96
	}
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
	if active.Kind == model.LibraryKindLocal {
		return active.RootPath
	}
	if active.CachedDBPath != nil {
		return filepath.Dir(*active.CachedDBPath)
	}
	return ""
}

func CoverBytesFromSong(store *AppStore, song *model.Song, size model.CoverArtSize) []byte {
	if song == nil {
		return nil
	}
	if len(song.CoverArt) != 0 {
		return song.CoverArt
	}
	path := ""
	if size == model.CoverArtThumb && song.ArtworkThumbPath != nil {
		path = *song.ArtworkThumbPath
	} else if size == model.CoverArtPreview {
		path = song.ArtworkPreviewPath
	}
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) && store != nil && store.Services != nil && store.Services.Config != nil {
		if root := coverLibraryRoot(store.Services.Config.Config()); root != "" {
			path = filepath.Join(root, filepath.FromSlash(path))
		}
	}
	data, _ := os.ReadFile(path)
	return data
}

// CoverBitmap returns cached artwork and loads missing disk/service artwork in
// the background. Embedded bytes are decoded synchronously because they are
// already in memory; negative results stay marked so scrolling does not retry
// missing files every frame.
func (s *AppStore) CoverBitmap(song *model.Song, size model.CoverArtSize) *ui.Bitmap {
	if s == nil || song == nil || (!song.HasCoverArt && len(song.CoverArt) == 0 && song.ArtworkThumbPath == nil && song.ArtworkPreviewPath == "") {
		return nil
	}
	key := coverCacheKey{hash: song.Hash, size: size}
	if bitmap := cachedCoverBitmap(key); bitmap != nil {
		return bitmap
	}
	if len(song.CoverArt) != 0 {
		if bitmap := decodeCoverBitmap(song.CoverArt, size); bitmap != nil {
			s.storeCoverBitmap(key, bitmap)
			return bitmap
		}
	}
	if !markCoverLoading(key) {
		return nil
	}
	fetchValue(s, "Load cover art", func(ctx context.Context) ([]byte, error) {
		if data := CoverBytesFromSong(s, song, size); len(data) != 0 {
			return data, nil
		}
		if s.Services != nil && s.Services.Library != nil {
			return s.Services.Library.CoverArt(ctx, song.Hash, size)
		}
		return nil, nil
	}, func(data []byte) {
		if bitmap := decodeCoverBitmap(data, size); bitmap != nil {
			s.storeCoverBitmap(key, bitmap)
		}
	})
	return nil
}
