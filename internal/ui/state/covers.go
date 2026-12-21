package state

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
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

var CoverArtVersion = ui.NewSignal(0)

var decodeCoverBitmapFn = decodeCoverBitmap

var coverCache = struct {
	sync.Mutex
	items map[coverCacheKey]*ui.Bitmap
	order []coverCacheKey
}{items: map[coverCacheKey]*ui.Bitmap{}}

// CoverWorkerLimit returns the maximum number of concurrent background cover
// decode and ambient blur workers.
func CoverWorkerLimit() int {
	return max(1, min(runtime.NumCPU(), 4))
}

type coverWorkerPool struct {
	mu      sync.Mutex
	cond    *sync.Cond
	started bool
	queue   []func(context.Context)
}

var coverPool coverWorkerPool

func (p *coverWorkerPool) submit(fn func(context.Context)) {
	p.mu.Lock()
	if !p.started {
		p.started = true
		p.cond = sync.NewCond(&p.mu)
		for range CoverWorkerLimit() {
			go p.worker()
		}
	}
	p.queue = append(p.queue, fn)
	p.cond.Signal()
	p.mu.Unlock()
}

func (p *coverWorkerPool) worker() {
	for {
		p.mu.Lock()
		for len(p.queue) == 0 {
			p.cond.Wait()
		}
		job := p.queue[0]
		p.queue[0] = nil
		p.queue = p.queue[1:]
		if len(p.queue) == 0 {
			p.queue = nil
		}
		p.mu.Unlock()
		job(context.Background())
	}
}

// RunCoverWork executes fn on the bounded background artwork worker pool and
// reports any returned error through Store.ReportError.
func (s *Store) RunCoverWork(action string, fn func(context.Context) error) {
	coverPool.submit(func(ctx context.Context) {
		if err := fn(ctx); err != nil && s != nil {
			s.ReportError(action, err)
		}
	})
}

func (s *Store) storeCoverBitmap(key coverCacheKey, bitmap *ui.Bitmap) {
	coverCache.Lock()
	if _, ok := coverCache.items[key]; !ok {
		coverCache.order = append(coverCache.order, key)
	}
	coverCache.items[key] = bitmap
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
	if active.Kind == model.LibraryKindLocal || active.Kind == model.LibraryKindSyncedFolder {
		return active.RootPath
	}
	if active.CachedDBPath != nil {
		return filepath.Dir(*active.CachedDBPath)
	}
	return ""
}

func CoverBytesFromSong(store *Store, song *model.Song, size model.CoverArtSize) []byte {
	if song == nil {
		return nil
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
// the background. Negative results stay marked so scrolling does not retry
// missing files every frame.
func (s *Store) CoverBitmap(song *model.Song, size model.CoverArtSize) *ui.Bitmap {
	if s == nil || song == nil || (!song.HasCoverArt && song.ArtworkThumbPath == nil && song.ArtworkPreviewPath == "") {
		return nil
	}
	key := coverCacheKey{hash: song.Hash, size: size}
	coverCache.Lock()
	if bitmap, ok := coverCache.items[key]; ok {
		coverCache.Unlock()
		return bitmap
	}
	coverCache.order = append(coverCache.order, key)
	coverCache.items[key] = nil
	for len(coverCache.order) > coverCacheLimit {
		oldest := coverCache.order[0]
		coverCache.order = slices.Delete(coverCache.order, 0, 1)
		delete(coverCache.items, oldest)
	}
	coverCache.Unlock()
	songCopy := *song
	s.RunCoverWork("Load cover art", func(ctx context.Context) error {
		data := CoverBytesFromSong(s, &songCopy, size)
		if len(data) == 0 && s.Services != nil && s.Services.Library != nil {
			var err error
			data, err = s.Services.Library.CoverArt(ctx, songCopy.Hash, size)
			if err != nil {
				return err
			}
		}
		bitmap := decodeCoverBitmapFn(data, size)
		if bitmap == nil {
			return nil
		}
		s.dispatch(func() {
			s.storeCoverBitmap(key, bitmap)
		})
		return nil
	})
	return nil
}
