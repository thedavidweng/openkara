package stage

import (
	"bytes"
	"context"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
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
		oldest := ambientBlurCache.order[0]
		ambientBlurCache.order = ambientBlurCache.order[1:]
		delete(ambientBlurCache.items, oldest)
	}
	ambientBlurCache.Unlock()
	uistate.CoverArtVersion.Set(uistate.CoverArtVersion.Peek() + 1)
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

func blurredAmbientBitmap(key string, data []byte) *ui.Bitmap {
	if bitmap := cachedAmbientBitmap(key); bitmap != nil {
		return bitmap
	}
	img := decodeAmbientCover(data)
	if img == nil {
		return nil
	}
	bitmap := ui.NewBitmap(heavyCoverBlur(img))
	storeAmbientBitmap(key, bitmap)
	return bitmap
}

// ambientCoverBitmap returns the pre-blurred 48×48 ambience image for song.
func ambientCoverBitmap(store *uistate.AppStore, song *model.Song) *ui.Bitmap {
	if song == nil || song.Hash == "" || (!song.HasCoverArt && len(song.CoverArt) == 0 && song.ArtworkThumbPath == nil && song.ArtworkPreviewPath == "") {
		return nil
	}
	key := song.Hash
	if bitmap := cachedAmbientBitmap(key); bitmap != nil {
		return bitmap
	}
	if data := uistate.CoverBytesFromSong(store, song, model.CoverArtPreview); len(data) != 0 {
		return blurredAmbientBitmap(key, data)
	}
	if store == nil || store.Services == nil || store.Services.Library == nil || !markAmbientLoading(key) {
		return nil
	}
	store.RunValue("Blur cover art", func(ctx context.Context) (any, error) {
		return store.Services.Library.CoverArt(ctx, song.Hash, model.CoverArtPreview)
	}, func(value any) {
		if data, ok := value.([]byte); ok && len(data) != 0 {
			blurredAmbientBitmap(key, data)
		}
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

func clampPixelIndex(v, hi int) int {
	if v < 0 {
		return 0
	}
	if v > hi {
		return hi
	}
	return v
}

func boxBlurHorizontal(dst, src *image.RGBA, radius int) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	count := int32(radius*2 + 1)
	for y := 0; y < h; y++ {
		var sr, sg, sb, sa int32
		for dx := -radius; dx <= radius; dx++ {
			i := src.PixOffset(clampPixelIndex(dx, w-1), y)
			sr += int32(src.Pix[i])
			sg += int32(src.Pix[i+1])
			sb += int32(src.Pix[i+2])
			sa += int32(src.Pix[i+3])
		}
		writeBoxBlurPixel(dst, 0, y, sr, sg, sb, sa, count)
		for x := 1; x < w; x++ {
			out := src.PixOffset(clampPixelIndex(x-radius-1, w-1), y)
			in := src.PixOffset(clampPixelIndex(x+radius, w-1), y)
			sr += int32(src.Pix[in]) - int32(src.Pix[out])
			sg += int32(src.Pix[in+1]) - int32(src.Pix[out+1])
			sb += int32(src.Pix[in+2]) - int32(src.Pix[out+2])
			sa += int32(src.Pix[in+3]) - int32(src.Pix[out+3])
			writeBoxBlurPixel(dst, x, y, sr, sg, sb, sa, count)
		}
	}
}

func boxBlurVertical(dst, src *image.RGBA, radius int) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	count := int32(radius*2 + 1)
	for x := 0; x < w; x++ {
		var sr, sg, sb, sa int32
		for dy := -radius; dy <= radius; dy++ {
			i := src.PixOffset(x, clampPixelIndex(dy, h-1))
			sr += int32(src.Pix[i])
			sg += int32(src.Pix[i+1])
			sb += int32(src.Pix[i+2])
			sa += int32(src.Pix[i+3])
		}
		writeBoxBlurPixel(dst, x, 0, sr, sg, sb, sa, count)
		for y := 1; y < h; y++ {
			out := src.PixOffset(x, clampPixelIndex(y-radius-1, h-1))
			in := src.PixOffset(x, clampPixelIndex(y+radius, h-1))
			sr += int32(src.Pix[in]) - int32(src.Pix[out])
			sg += int32(src.Pix[in+1]) - int32(src.Pix[out+1])
			sb += int32(src.Pix[in+2]) - int32(src.Pix[out+2])
			sa += int32(src.Pix[in+3]) - int32(src.Pix[out+3])
			writeBoxBlurPixel(dst, x, y, sr, sg, sb, sa, count)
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
