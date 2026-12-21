package stage

import (
	"bytes"
	"context"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"slices"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	ambientBlurSize   = 48
	ambientBlurRadius = 6
	ambientBlurPasses = 4
	ambientCacheLimit = 16
)

type ambientCacheEntry struct {
	bitmap  *ui.Bitmap
	loading bool
}

var ambientBlurCache struct {
	sync.Mutex
	items map[string]ambientCacheEntry
	order []string
}

func cachedAmbientBitmap(key string) *ui.Bitmap {
	ambientBlurCache.Lock()
	defer ambientBlurCache.Unlock()
	return ambientBlurCache.items[key].bitmap
}

func markAmbientLoading(key string) bool {
	ambientBlurCache.Lock()
	defer ambientBlurCache.Unlock()
	if ambientBlurCache.items == nil {
		ambientBlurCache.items = map[string]ambientCacheEntry{}
	}
	entry, ok := ambientBlurCache.items[key]
	if entry.loading || entry.bitmap != nil {
		return false
	}
	if !ok {
		ambientBlurCache.order = append(ambientBlurCache.order, key)
	}
	entry.loading = true
	ambientBlurCache.items[key] = entry
	return true
}

func storeAmbientBitmap(key string, bitmap *ui.Bitmap) {
	ambientBlurCache.Lock()
	if ambientBlurCache.items == nil {
		ambientBlurCache.items = map[string]ambientCacheEntry{}
	}
	if _, ok := ambientBlurCache.items[key]; !ok {
		ambientBlurCache.order = append(ambientBlurCache.order, key)
	}
	ambientBlurCache.items[key] = ambientCacheEntry{bitmap: bitmap}
	for len(ambientBlurCache.order) > ambientCacheLimit {
		delete(ambientBlurCache.items, ambientBlurCache.order[0])
		ambientBlurCache.order = slices.Delete(ambientBlurCache.order, 0, 1)
	}
	ambientBlurCache.Unlock()
}

func decodeAmbientCover(data []byte) image.Image {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8000 || cfg.Height > 8000 || int64(cfg.Width)*int64(cfg.Height) > 40000000 {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return img
}

var renderAmbientBitmapFn = renderAmbientBitmap

func clearAmbientLoading(key string) {
	ambientBlurCache.Lock()
	if entry, ok := ambientBlurCache.items[key]; ok {
		if entry.bitmap == nil {
			delete(ambientBlurCache.items, key)
			if idx := slices.Index(ambientBlurCache.order, key); idx >= 0 {
				ambientBlurCache.order = slices.Delete(ambientBlurCache.order, idx, idx+1)
			}
		} else {
			entry.loading = false
			ambientBlurCache.items[key] = entry
		}
	}
	ambientBlurCache.Unlock()
}

func renderAmbientBitmap(data []byte) *ui.Bitmap {
	img := decodeAmbientCover(data)
	if img == nil {
		return nil
	}
	return ui.NewBitmap(heavyCoverBlur(img))
}

func blurredAmbientBitmap(key string, data []byte) *ui.Bitmap {
	if bitmap := cachedAmbientBitmap(key); bitmap != nil {
		return bitmap
	}
	bitmap := renderAmbientBitmapFn(data)
	if bitmap == nil {
		return nil
	}
	storeAmbientBitmap(key, bitmap)
	return bitmap
}

// ambientCoverBitmap returns the pre-blurred 48×48 ambience image for song.
// On cache miss it schedules disk/service loading, decoding, and blurring on
// the bounded background artwork worker pool and posts only the finished bitmap
// back onto the UI thread.
func ambientCoverBitmap(store *appstate.Store, song *model.Song) *ui.Bitmap {
	if store == nil || song == nil || song.Hash == "" || (!song.HasCoverArt && song.ArtworkThumbPath == nil && song.ArtworkPreviewPath == "") {
		return nil
	}
	key := song.Hash
	if bitmap := cachedAmbientBitmap(key); bitmap != nil {
		return bitmap
	}
	hasLocalPreview := song.ArtworkPreviewPath != ""
	hasLibrary := store.Services != nil && store.Services.Library != nil
	if !hasLocalPreview && !hasLibrary {
		return nil
	}
	if !markAmbientLoading(key) {
		return nil
	}
	songCopy := *song
	store.RunCoverWork("Blur cover art", func(ctx context.Context) error {
		data := appstate.CoverBytesFromSong(store, &songCopy, model.CoverArtPreview)
		if len(data) == 0 && store.Services != nil && store.Services.Library != nil {
			var err error
			data, err = store.Services.Library.CoverArt(ctx, songCopy.Hash, model.CoverArtPreview)
			if err != nil {
				clearAmbientLoading(key)
				return err
			}
		}
		if len(data) == 0 {
			clearAmbientLoading(key)
			return nil
		}
		bitmap := renderAmbientBitmapFn(data)
		if bitmap == nil {
			clearAmbientLoading(key)
			return nil
		}
		store.Post(func() {
			storeAmbientBitmap(key, bitmap)
			appstate.CoverArtVersion.Set(appstate.CoverArtVersion.Peek() + 1)
		})
		return nil
	})
	return nil
}

// heavyCoverBlur downscales src, then applies four separable box-blur passes.
func heavyCoverBlur(src image.Image) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, ambientBlurSize, ambientBlurSize))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	tmp := image.NewRGBA(dst.Bounds())
	for range ambientBlurPasses {
		boxBlurHorizontal(tmp, dst, ambientBlurRadius)
		boxBlurVertical(dst, tmp, ambientBlurRadius)
	}
	return dst
}

func clampPixelIndex(v, hi int) int { return min(max(v, 0), hi) }

func boxBlurHorizontal(dst, src *image.RGBA, radius int) { boxBlurPass(dst, src, radius, 1, 0) }
func boxBlurVertical(dst, src *image.RGBA, radius int)   { boxBlurPass(dst, src, radius, 0, 1) }

func boxBlurPass(dst, src *image.RGBA, radius, dx, dy int) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	count := int32(radius*2 + 1)
	lineLen, lines := w, h
	if dy != 0 {
		lineLen, lines = h, w
	}
	for line := 0; line < lines; line++ {
		var r, g, b, a int32
		at := func(pos int) int {
			x, y := line, line
			if dx != 0 {
				x = clampPixelIndex(pos, w-1)
			} else {
				y = clampPixelIndex(pos, h-1)
			}
			return src.PixOffset(x, y)
		}
		add := func(pos int, sign int32) {
			i := at(pos)
			r += sign * int32(src.Pix[i])
			g += sign * int32(src.Pix[i+1])
			b += sign * int32(src.Pix[i+2])
			a += sign * int32(src.Pix[i+3])
		}
		for pos := -radius; pos <= radius; pos++ {
			add(pos, 1)
		}
		for pos := 0; pos < lineLen; pos++ {
			if pos > 0 {
				add(pos+radius, 1)
				add(pos-radius-1, -1)
			}
			x, y := pos, line
			if dy != 0 {
				x, y = line, pos
			}
			writeBoxBlurPixel(dst, x, y, r, g, b, a, count)
		}
	}
}

func writeBoxBlurPixel(dst *image.RGBA, x, y int, r, g, b, a, count int32) {
	i := dst.PixOffset(x, y)
	half := count / 2
	dst.Pix[i] = byte((r + half) / count)
	dst.Pix[i+1] = byte((g + half) / count)
	dst.Pix[i+2] = byte((b + half) / count)
	dst.Pix[i+3] = byte((a + half) / count)
}
