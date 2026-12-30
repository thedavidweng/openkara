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
	pixels  *image.RGBA
	signal  *ui.Signal[*ui.Bitmap]
	loading bool
}

var ambientBlurCache struct {
	sync.Mutex
	items map[string]ambientCacheEntry
	order []string
}

func cachedAmbientPixels(key string) *image.RGBA {
	ambientBlurCache.Lock()
	defer ambientBlurCache.Unlock()
	return ambientBlurCache.items[key].pixels
}

func evictAmbientCacheLocked(keep string) {
	for len(ambientBlurCache.order) > ambientCacheLimit {
		oldest := ambientBlurCache.order[0]
		ambientBlurCache.order = slices.Delete(ambientBlurCache.order, 0, 1)
		if oldest == keep {
			continue
		}
		delete(ambientBlurCache.items, oldest)
	}
}

func storeAmbientBitmap(key string, pixels *image.RGBA) *ui.Bitmap {
	bitmap := ui.NewBitmap(pixels)
	ambientBlurCache.Lock()
	if ambientBlurCache.items == nil {
		ambientBlurCache.items = map[string]ambientCacheEntry{}
	}
	entry, ok := ambientBlurCache.items[key]
	if !ok {
		ambientBlurCache.order = append(ambientBlurCache.order, key)
	}
	sig := entry.signal
	if sig == nil {
		sig = ui.NewSignal[*ui.Bitmap](nil)
	}
	ambientBlurCache.items[key] = ambientCacheEntry{pixels: pixels, signal: sig}
	evictAmbientCacheLocked(key)
	ambientBlurCache.Unlock()
	sig.Set(bitmap)
	return bitmap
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

func renderAmbientBitmap(data []byte) *image.RGBA {
	img := decodeAmbientCover(data)
	if img == nil {
		return nil
	}
	return heavyCoverBlur(img)
}

// ambientKey names a song's cover. Artwork files are named by content, so new
// artwork gets past an earlier failure.
func ambientKey(song *model.Song) string { return song.Hash + "\x00" + song.ArtworkPreviewPath }

// ambientCoverBitmap returns the pre-blurred 48×48 ambience image for song.
// On cache miss it fetches in the background, bounds only decoding and blurring,
// and posts the finished bitmap back onto the UI thread.
func ambientCoverBitmap(store *appstate.Store, song *model.Song) *ui.Bitmap {
	if store == nil || song == nil || song.Hash == "" || (!song.HasCoverArt && song.ArtworkThumbPath == nil && song.ArtworkPreviewPath == "") {
		return nil
	}
	key := ambientKey(song)
	ambientBlurCache.Lock()
	if ambientBlurCache.items == nil {
		ambientBlurCache.items = map[string]ambientCacheEntry{}
	}
	entry, ok := ambientBlurCache.items[key]
	if ok && entry.signal != nil {
		sig := entry.signal
		if entry.loading || sig.Peek() != nil {
			ambientBlurCache.Unlock()
			return sig.Get()
		}
	}
	hasLocalPreview := song.ArtworkPreviewPath != ""
	hasLibrary := store.Services != nil && store.Services.Library != nil
	if !hasLocalPreview && !hasLibrary {
		ambientBlurCache.Unlock()
		if entry.signal != nil {
			return entry.signal.Get()
		}
		return nil
	}
	sig := entry.signal
	if sig == nil {
		sig = ui.NewSignal[*ui.Bitmap](nil)
	}
	if !ok {
		ambientBlurCache.order = append(ambientBlurCache.order, key)
	}
	entry.signal = sig
	entry.loading = true
	ambientBlurCache.items[key] = entry
	evictAmbientCacheLocked(key)
	ambientBlurCache.Unlock()

	songCopy := *song
	store.Run("Blur cover art", func(ctx context.Context) error {
		data, err := appstate.LoadCoverBytes(ctx, store, &songCopy, model.CoverArtPreview)
		if err != nil || len(data) == 0 {
			return err
		}
		pixels := appstate.DoCoverWork(func() *image.RGBA { return renderAmbientBitmapFn(data) })
		if pixels == nil {
			return nil
		}
		store.Post(func() {
			bitmap := storeAmbientBitmap(key, pixels)
			if sig.Peek() == nil {
				sig.Set(bitmap)
			}
		})
		return nil
	})
	return sig.Get()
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
