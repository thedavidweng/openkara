package library

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	ThumbSize   = 80
	PreviewSize = 256
)

var ErrInvalidCoverArt = errors.New("invalid cover art")

type ArtworkDerivatives struct {
	ThumbPath   string
	PreviewPath string
}

func GenerateArtworkDerivatives(root *Root, cover []byte) (*ArtworkDerivatives, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(cover))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCoverArt, err)
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 8000 || cfg.Height > 8000 || int64(cfg.Width)*int64(cfg.Height) > 40000000 {
		return nil, fmt.Errorf("%w: dimensions exceed maximum", ErrInvalidCoverArt)
	}
	digest := SHA256Bytes(cover)
	dir := root.ArtworkPath(digest[:2])
	thumbRel := filepath.Join("artwork", digest[:2], "thumb_"+digest+"_80.jpg")
	previewRel := filepath.Join("artwork", digest[:2], "preview_"+digest+"_256.jpg")
	if validDerivativeFile(root.Resolve(thumbRel), ThumbSize) && validDerivativeFile(root.Resolve(previewRel), PreviewSize) {
		return &ArtworkDerivatives{ThumbPath: thumbRel, PreviewPath: previewRel}, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if previewJPEG, thumbJPEG, ok := nativeArtworkJPEGs(cover, cfg.Width, cfg.Height); ok {
		if err := writeDerivativeBytes(root.Resolve(previewRel), previewJPEG); err != nil {
			return nil, err
		}
		if err := writeDerivativeBytes(root.Resolve(thumbRel), thumbJPEG); err != nil {
			return nil, err
		}
		return &ArtworkDerivatives{ThumbPath: thumbRel, PreviewPath: previewRel}, nil
	}
	img, _, err := image.Decode(bytes.NewReader(cover))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCoverArt, err)
	}
	preview := squareFill(img, PreviewSize)
	if err := writeDerivative(root.Resolve(previewRel), preview); err != nil {
		return nil, err
	}
	thumb := image.NewRGBA(image.Rect(0, 0, ThumbSize, ThumbSize))
	xdraw.BiLinear.Scale(thumb, thumb.Bounds(), preview, preview.Bounds(), xdraw.Src, nil)
	if err := writeDerivative(root.Resolve(thumbRel), thumb); err != nil {
		return nil, err
	}
	return &ArtworkDerivatives{ThumbPath: thumbRel, PreviewPath: previewRel}, nil
}

func writeDerivative(path string, img image.Image) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	err = jpeg.Encode(f, img, &jpeg.Options{Quality: 82})
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func writeDerivativeBytes(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".derivative-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, writeErr := tmp.Write(data)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if writeErr == nil {
		writeErr = syncErr
	}
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = os.Remove(tmpName)
		return writeErr
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func validDerivativeFile(path string, size int) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	return err == nil && cfg.Width == size && cfg.Height == size &&
		(format == "jpeg" || format == "png" || format == "webp") &&
		!strings.HasPrefix(filepath.Base(path), "source_")
}

func squareFill(src image.Image, size int) *image.RGBA {
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	x0 := b.Min.X + (b.Dx()-side)/2
	y0 := b.Min.Y + (b.Dy()-side)/2
	sourceRect := image.Rect(x0, y0, x0+side, y0+side)
	if ycbcr, ok := src.(*image.YCbCr); ok && side < 4*size {
		return scaleYCbCrSquare(ycbcr, sourceRect, size)
	}
	var scaled image.Image = src
	if side >= 2*size {
		halved := boxHalveImage(src, sourceRect)
		for halved.Bounds().Dx() >= 2*size {
			halved = boxHalve(halved)
		}
		scaled = halved
		sourceRect = halved.Bounds()
	}
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), scaled, sourceRect, xdraw.Src, nil)
	return dst
}

type rgbPixel struct {
	r, g, b uint8
}

func ycbcrRGB(src *image.YCbCr, x, y int) rgbPixel {
	c := src.YCbCrAt(x, y)
	r, g, b := color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
	return rgbPixel{r: r, g: g, b: b}
}

func interpolateChannel(c00, c10, c01, c11 uint8, wx, wy uint32) uint8 {
	top := uint32(c00)*(256-wx) + uint32(c10)*wx
	bottom := uint32(c01)*(256-wx) + uint32(c11)*wx
	return uint8((top*(256-wy) + bottom*wy + 32768) >> 16)
}

func interpolatePixel(c00, c10, c01, c11 rgbPixel, wx, wy uint32) rgbPixel {
	return rgbPixel{
		r: interpolateChannel(c00.r, c10.r, c01.r, c11.r, wx, wy),
		g: interpolateChannel(c00.g, c10.g, c01.g, c11.g, wx, wy),
		b: interpolateChannel(c00.b, c10.b, c01.b, c11.b, wx, wy),
	}
}

func scaleYCbCrSquare(src *image.YCbCr, bounds image.Rectangle, size int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	scale := float64(bounds.Dx()) / float64(size)
	minX, maxX := float64(bounds.Min.X), float64(bounds.Max.X-1)
	minY, maxY := float64(bounds.Min.Y), float64(bounds.Max.Y-1)
	for y := 0; y < size; y++ {
		fy := (float64(y)+0.5)*scale - 0.5 + minY
		fy = min(max(fy, minY), maxY)
		y0 := int(math.Floor(fy))
		y1 := min(y0+1, bounds.Max.Y-1)
		wy := uint32((fy - float64(y0)) * 256)
		row := y * dst.Stride
		for x := 0; x < size; x++ {
			fx := (float64(x)+0.5)*scale - 0.5 + minX
			fx = min(max(fx, minX), maxX)
			x0 := int(math.Floor(fx))
			x1 := min(x0+1, bounds.Max.X-1)
			wx := uint32((fx - float64(x0)) * 256)
			c00 := ycbcrRGB(src, x0, y0)
			c10 := ycbcrRGB(src, x1, y0)
			c01 := ycbcrRGB(src, x0, y1)
			c11 := ycbcrRGB(src, x1, y1)
			c := interpolatePixel(c00, c10, c01, c11, wx, wy)
			i := row + x*4
			dst.Pix[i] = c.r
			dst.Pix[i+1] = c.g
			dst.Pix[i+2] = c.b
			dst.Pix[i+3] = 0xff
		}
	}
	return dst
}

func boxHalveImage(src image.Image, bounds image.Rectangle) *image.RGBA {
	if ycbcr, ok := src.(*image.YCbCr); ok {
		return boxHalveYCbCr(ycbcr, bounds)
	}
	w, h := bounds.Dx()/2, bounds.Dy()/2
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			x0, y0 := bounds.Min.X+2*x, bounds.Min.Y+2*y
			r1, g1, b1, a1 := src.At(x0, y0).RGBA()
			r2, g2, b2, a2 := src.At(x0+1, y0).RGBA()
			r3, g3, b3, a3 := src.At(x0, y0+1).RGBA()
			r4, g4, b4, a4 := src.At(x0+1, y0+1).RGBA()
			i := y*dst.Stride + x*4
			dst.Pix[i] = uint8((uint32(r1>>8) + uint32(r2>>8) + uint32(r3>>8) + uint32(r4>>8) + 2) / 4)
			dst.Pix[i+1] = uint8((uint32(g1>>8) + uint32(g2>>8) + uint32(g3>>8) + uint32(g4>>8) + 2) / 4)
			dst.Pix[i+2] = uint8((uint32(b1>>8) + uint32(b2>>8) + uint32(b3>>8) + uint32(b4>>8) + 2) / 4)
			dst.Pix[i+3] = uint8((uint32(a1>>8) + uint32(a2>>8) + uint32(a3>>8) + uint32(a4>>8) + 2) / 4)
		}
	}
	return dst
}

func boxHalveYCbCr(src *image.YCbCr, bounds image.Rectangle) *image.RGBA {
	w, h := bounds.Dx()/2, bounds.Dy()/2
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			x0, y0 := bounds.Min.X+2*x, bounds.Min.Y+2*y
			c1 := src.YCbCrAt(x0, y0)
			c2 := src.YCbCrAt(x0+1, y0)
			c3 := src.YCbCrAt(x0, y0+1)
			c4 := src.YCbCrAt(x0+1, y0+1)
			r1, g1, b1 := color.YCbCrToRGB(c1.Y, c1.Cb, c1.Cr)
			r2, g2, b2 := color.YCbCrToRGB(c2.Y, c2.Cb, c2.Cr)
			r3, g3, b3 := color.YCbCrToRGB(c3.Y, c3.Cb, c3.Cr)
			r4, g4, b4 := color.YCbCrToRGB(c4.Y, c4.Cb, c4.Cr)
			i := y*dst.Stride + x*4
			dst.Pix[i] = uint8((uint32(r1) + uint32(r2) + uint32(r3) + uint32(r4) + 2) / 4)
			dst.Pix[i+1] = uint8((uint32(g1) + uint32(g2) + uint32(g3) + uint32(g4) + 2) / 4)
			dst.Pix[i+2] = uint8((uint32(b1) + uint32(b2) + uint32(b3) + uint32(b4) + 2) / 4)
			dst.Pix[i+3] = 0xff
		}
	}
	return dst
}

func boxHalve(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx()/2, b.Dy()/2
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		i := y * dst.Stride
		row0 := (2*y-b.Min.Y)*src.Stride - b.Min.X*4
		row1 := (2*y+1-b.Min.Y)*src.Stride - b.Min.X*4
		for x := 0; x < w; x++ {
			o0 := row0 + x*8
			o1 := o0 + 4
			o2 := row1 + x*8
			o3 := o2 + 4
			dst.Pix[i] = uint8((int(src.Pix[o0]) + int(src.Pix[o1]) + int(src.Pix[o2]) + int(src.Pix[o3]) + 2) / 4)
			dst.Pix[i+1] = uint8((int(src.Pix[o0+1]) + int(src.Pix[o1+1]) + int(src.Pix[o2+1]) + int(src.Pix[o3+1]) + 2) / 4)
			dst.Pix[i+2] = uint8((int(src.Pix[o0+2]) + int(src.Pix[o1+2]) + int(src.Pix[o2+2]) + int(src.Pix[o3+2]) + 2) / 4)
			dst.Pix[i+3] = uint8((int(src.Pix[o0+3]) + int(src.Pix[o1+3]) + int(src.Pix[o2+3]) + int(src.Pix[o3+3]) + 2) / 4)
			i += 4
		}
	}
	return dst
}

func DeleteArtworkIfUnreferenced(root *Root, path string, referenced bool) error {
	if referenced || strings.TrimSpace(path) == "" {
		return nil
	}
	resolved := root.Resolve(path)
	artworkRoot := filepath.Join(root.Path(), "artwork")
	if resolved != artworkRoot && strings.HasPrefix(resolved+string(os.PathSeparator), artworkRoot+string(os.PathSeparator)) {
		return os.Remove(resolved)
	}
	return nil
}
