package library

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	ThumbSize   = 80
	PreviewSize = 256
)

type ArtworkDerivatives struct{ ThumbPath, PreviewPath, Digest string }

func GenerateArtworkDerivatives(root *Root, cover []byte) (*ArtworkDerivatives, error) {
	if len(cover) > 20*1024*1024 {
		return nil, errors.New("cover art input exceeds maximum size")
	}
	img, format, err := image.Decode(bytes.NewReader(cover))
	if err != nil {
		return nil, fmt.Errorf("decode cover art: %w", err)
	}
	_ = format
	if w, h := img.Bounds().Dx(), img.Bounds().Dy(); w > 8000 || h > 8000 || int64(w)*int64(h) > 40000000 {
		return nil, errors.New("cover art dimensions exceed maximum")
	}
	sum := sha256.Sum256(cover)
	digest := hex.EncodeToString(sum[:])
	thumbName := "thumb_" + digest + "_80.webp"
	previewName := "preview_" + digest + "_256.webp"
	if err := writeDerivative(root.ArtworkPath(thumbName), img, ThumbSize); err != nil {
		return nil, err
	}
	if err := writeDerivative(root.ArtworkPath(previewName), img, PreviewSize); err != nil {
		return nil, err
	}
	return &ArtworkDerivatives{ThumbPath: "artwork/" + thumbName, PreviewPath: "artwork/" + previewName, Digest: digest}, nil
}
func writeDerivative(path string, src image.Image, size int) error {
	if validDerivativeFile(path, size) {
		return nil
	}
	img := squareFill(src, size)
	var b bytes.Buffer
	if err := encodeWebP(&b, img); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, b.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
func validDerivativeFile(path string, size int) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	return err == nil && format == "webp" && cfg.Width == size && cfg.Height == size
}

func squareFill(src image.Image, size int) *image.NRGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	side := min(sw, sh)
	x := b.Min.X + (sw-side)/2
	y := b.Min.Y + (sh-side)/2
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	lanczos := &xdraw.Kernel{Support: 3, At: func(t float64) float64 {
		if t == 0 {
			return 1
		}
		if t >= 3 {
			return 0
		}
		t = math.Abs(t)
		return 3 * math.Sin(math.Pi*t) * math.Sin(math.Pi*t/3) / (math.Pi * math.Pi * t * t)
	}}
	lanczos.Scale(dst, dst.Bounds(), src, image.Rect(x, y, x+side, y+side), xdraw.Over, nil)
	return dst
}

// encodeWebP writes a simple valid lossless VP8L stream. It intentionally uses
// fixed eight-bit literal Huffman codes; compression is modest but deterministic
// and fully decodable by the standard WebP decoder.
func encodeWebP(w *bytes.Buffer, img *image.NRGBA) error {
	width, height := img.Bounds().Dx(), img.Bounds().Dy()
	if width < 1 || height < 1 || width > 16384 || height > 16384 {
		return errors.New("invalid webp dimensions")
	}
	var payload bytes.Buffer
	bw := &bitWriter{w: &payload}
	bw.bits(0x2f, 8)
	bw.bits(uint32(width-1), 14)
	bw.bits(uint32(height-1), 14)
	bw.bits(1, 1)
	bw.bits(0, 3)
	bw.bits(0, 1) // no transforms
	bw.bits(0, 1) // no color cache
	bw.bits(0, 1) // no meta huffman image
	writeFixedTree(bw, 280)
	writeFixedTree(bw, 256)
	writeFixedTree(bw, 256)
	writeFixedTree(bw, 256)
	writeDistanceTree(bw)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			i := y*img.Stride + x*4
			bw.huff(uint32(img.Pix[i+1]), 8)
			bw.huff(uint32(img.Pix[i]), 8)
			bw.huff(uint32(img.Pix[i+2]), 8)
			bw.huff(uint32(img.Pix[i+3]), 8)
		}
	}
	bw.flush()
	vp8l := payload.Bytes()
	w.WriteString("RIFF")
	binary.Write(w, binary.LittleEndian, uint32(4+8+len(vp8l)+len(vp8l)%2))
	w.WriteString("WEBPVP8L")
	binary.Write(w, binary.LittleEndian, uint32(len(vp8l)))
	w.Write(vp8l)
	if len(vp8l)%2 == 1 {
		w.WriteByte(0)
	}
	return nil
}

var reverse8 [256]uint32

func init() {
	for i := 0; i < 256; i++ {
		v := uint32(i)
		r := uint32(0)
		for j := 0; j < 8; j++ {
			r = r<<1 | v&1
			v >>= 1
		}
		reverse8[i] = r
	}
}

type bitWriter struct {
	w   *bytes.Buffer
	acc uint32
	n   uint
}

func (b *bitWriter) bits(v uint32, n uint) {
	b.acc |= v << b.n
	b.n += n
	for b.n >= 8 {
		b.w.WriteByte(byte(b.acc))
		b.acc >>= 8
		b.n -= 8
	}
}
func (b *bitWriter) huff(v uint32, n uint) {
	if n == 8 {
		b.bits(reverse8[v&0xff], 8)
		return
	}
	for i := int(n) - 1; i >= 0; i-- {
		b.bits((v>>uint(i))&1, 1)
	}
}
func (b *bitWriter) flush() {
	if b.n > 0 {
		b.w.WriteByte(byte(b.acc))
		b.acc = 0
		b.n = 0
	}
}
func writeCodeLengthHeader(b *bitWriter) {
	b.bits(0, 1)
	b.bits(8, 4)                                            // normal tree, twelve code-length codes
	lengths := []uint32{0, 0, 1, 2, 0, 0, 0, 0, 0, 0, 0, 2} // symbols 17,18,0,1,2,3,4,5,16,6,7,8
	for _, v := range lengths {
		b.bits(v, 3)
	}
	b.bits(0, 1) // literal code lengths, no max-symbol shortening
}
func writeCL(b *bitWriter, v uint32) {
	switch v {
	case 0:
		b.huff(0, 1)
	case 1:
		b.huff(2, 2)
	case 8:
		b.huff(3, 2)
	default:
		panic("unsupported code length")
	}
}
func writeFixedTree(b *bitWriter, alphabet int) {
	writeCodeLengthHeader(b)
	for i := 0; i < alphabet; i++ {
		if i < 256 {
			writeCL(b, 8)
		} else {
			writeCL(b, 0)
		}
	}
}
func writeDistanceTree(b *bitWriter) {
	writeCodeLengthHeader(b)
	for i := 0; i < 40; i++ {
		if i == 0 {
			writeCL(b, 1)
		} else {
			writeCL(b, 0)
		}
	}
}

func DeleteArtworkIfUnreferenced(root *Root, path string, referenced bool) error {
	if referenced {
		return nil
	}
	if !root.IsInside(root.Resolve(path)) {
		return errors.New("artwork path outside root")
	}
	err := os.Remove(root.Resolve(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
