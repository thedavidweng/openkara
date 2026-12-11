package uikit

import (
	"image"
	"image/color"
	"image/draw"

	"github.com/egoist/mygo/ui"
	"rsc.io/qr"
)

func QRBitmap(content string) (*ui.Bitmap, error) {
	code, err := qr.Encode(content, qr.M)
	if err != nil {
		return nil, err
	}
	scale, border := 6, 4
	size := (code.Size + border*2) * scale
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	black := &image.Uniform{C: color.RGBA{0, 0, 0, 255}}
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				draw.Draw(img, image.Rect((x+border)*scale, (y+border)*scale, (x+border+1)*scale, (y+border+1)*scale), black, image.Point{}, draw.Src)
			}
		}
	}
	return ui.NewBitmap(img), nil
}
