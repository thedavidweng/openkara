package library

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png"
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
	crop := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.Draw(crop, crop.Bounds(), src, image.Pt(x0, y0), draw.Src)
	for side >= 2*size {
		crop = boxHalve(crop)
		side /= 2
	}
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), crop, crop.Bounds(), xdraw.Src, nil)
	return dst
}

func boxHalve(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx()/2, b.Dy()/2
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := dst.PixOffset(x, y)
			o0 := src.PixOffset(2*x, 2*y)
			o1, o2, o3 := o0+4, src.PixOffset(2*x, 2*y+1), src.PixOffset(2*x+1, 2*y+1)
			for c := 0; c < 4; c++ {
				dst.Pix[i+c] = uint8((int(src.Pix[o0+c]) + int(src.Pix[o1+c]) + int(src.Pix[o2+c]) + int(src.Pix[o3+c]) + 2) / 4)
			}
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
