package stage

import (
	"bytes"
	"image"
	"image/png"
	"testing"
	"time"
)

func TestHeavyCoverBlurRemovesHighFrequencyDetailQuickly(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 48, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 48; x++ {
			i := src.PixOffset(x, y)
			if x%2 == 0 {
				src.Pix[i], src.Pix[i+1], src.Pix[i+2] = 255, 255, 255
			}
			src.Pix[i+3] = 255
		}
	}
	before := meanHorizontalContrast(src)

	const iterations = 10
	start := time.Now()
	var blurred *image.RGBA
	for range iterations {
		blurred = heavyCoverBlur(src)
	}
	perBlur := time.Since(start) / iterations

	if blurred.Bounds().Dx() != ambientBlurSize || blurred.Bounds().Dy() != ambientBlurSize {
		t.Fatalf("blurred size=%v, want %d×%d", blurred.Bounds(), ambientBlurSize, ambientBlurSize)
	}
	after := meanHorizontalContrast(blurred)
	if after > before*0.05 {
		t.Fatalf("high-frequency contrast not removed: before=%v after=%v", before, after)
	}
	if perBlur > 10*time.Millisecond {
		t.Fatalf("cover blur too slow: %v per blur", perBlur)
	}
}

func TestBlurredAmbientBitmapCachesBySongKey(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range src.Pix {
		src.Pix[i] = 200
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, src); err != nil {
		t.Fatalf("encode test cover: %v", err)
	}
	key := "ambience-cache-test-song"
	first := blurredAmbientBitmap(key, encoded.Bytes())
	second := blurredAmbientBitmap(key, encoded.Bytes())
	if first == nil {
		t.Fatal("cover art did not decode and blur")
	}
	if first != second {
		t.Fatal("blurred cover was recomputed instead of cached by song key")
	}
}

func meanHorizontalContrast(img *image.RGBA) float64 {
	b := img.Bounds()
	var sum, count float64
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x+1 < b.Max.X; x++ {
			a := img.PixOffset(x, y)
			next := img.PixOffset(x+1, y)
			d := int(img.Pix[a]) - int(img.Pix[next])
			if d < 0 {
				d = -d
			}
			sum += float64(d)
			count++
		}
	}
	return sum / count
}

func TestBoxBlurSlidingPassesMatchNaive(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 9, 7))
	for i := range src.Pix {
		src.Pix[i] = byte((i*37 + 11) % 251)
	}
	for _, radius := range []int{1, 6} {
		gotH := image.NewRGBA(src.Bounds())
		wantH := image.NewRGBA(src.Bounds())
		boxBlurHorizontal(gotH, src, radius)
		naiveBoxBlurHorizontal(wantH, src, radius)
		if string(gotH.Pix) != string(wantH.Pix) {
			t.Fatalf("horizontal radius %d differs from naive blur", radius)
		}

		gotV := image.NewRGBA(src.Bounds())
		wantV := image.NewRGBA(src.Bounds())
		boxBlurVertical(gotV, gotH, radius)
		naiveBoxBlurVertical(wantV, wantH, radius)
		if string(gotV.Pix) != string(wantV.Pix) {
			t.Fatalf("vertical radius %d differs from naive blur", radius)
		}
	}
}

func naiveBoxBlurHorizontal(dst, src *image.RGBA, radius int) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	count := int32(radius*2 + 1)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b, a int32
			for dx := -radius; dx <= radius; dx++ {
				i := src.PixOffset(clampPixelIndex(x+dx, w-1), y)
				r += int32(src.Pix[i])
				g += int32(src.Pix[i+1])
				b += int32(src.Pix[i+2])
				a += int32(src.Pix[i+3])
			}
			writeBoxBlurPixel(dst, x, y, r, g, b, a, count)
		}
	}
}

func naiveBoxBlurVertical(dst, src *image.RGBA, radius int) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	count := int32(radius*2 + 1)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b, a int32
			for dy := -radius; dy <= radius; dy++ {
				i := src.PixOffset(x, clampPixelIndex(y+dy, h-1))
				r += int32(src.Pix[i])
				g += int32(src.Pix[i+1])
				b += int32(src.Pix[i+2])
				a += int32(src.Pix[i+3])
			}
			writeBoxBlurPixel(dst, x, y, r, g, b, a, count)
		}
	}
}
