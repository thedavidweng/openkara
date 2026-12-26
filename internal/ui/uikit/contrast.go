package uikit

import (
	"math"

	"github.com/egoist/mygo/style"
)

// Contrast is the contrast ratio of two opaque colors, as WCAG 2.2 defines
// it: 1 for the same color, 21 for black on white.
func Contrast(a, b style.Color) float64 {
	la, lb := luminance(a), luminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

func luminance(c style.Color) float64 {
	channel := func(v uint8) float64 {
		if s := float64(v) / 255; s > 0.04045 {
			return math.Pow((s+0.055)/1.055, 2.4)
		} else {
			return s / 12.92
		}
	}
	return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
}

// Readable moves c toward ink, black or white, until it reads as text on
// ground (WCAG 1.4.3).
func Readable(c, ink, ground style.Color) style.Color {
	for t := float32(0); t < 1; t += 0.05 {
		if mixed := c.Mix(ink, t); Contrast(mixed, ground) >= 4.5 {
			return mixed
		}
	}
	return ink
}
