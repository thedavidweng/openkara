package sourcehost

import (
	"strings"

	"rsc.io/qr"
)

func QRMatrix(content string) ([][]bool, error) {
	code, err := qr.Encode(content, qr.M)
	if err != nil {
		return nil, err
	}
	matrix := make([][]bool, code.Size)
	for y := 0; y < code.Size; y++ {
		matrix[y] = make([]bool, code.Size)
		for x := 0; x < code.Size; x++ {
			matrix[y][x] = code.Black(x, y)
		}
	}
	return matrix, nil
}

func QRSVG(content string, scale int) (string, error) {
	if scale < 1 {
		scale = 4
	}
	matrix, err := QRMatrix(content)
	if err != nil {
		return "", err
	}
	size := len(matrix)
	quiet := 4
	total := (size + quiet*2) * scale
	var body strings.Builder
	for y, row := range matrix {
		for x, black := range row {
			if black {
				body.WriteString("<rect x=\"")
				body.WriteString(intString((x + quiet) * scale))
				body.WriteString("\" y=\"")
				body.WriteString(intString((y + quiet) * scale))
				body.WriteString("\" width=\"")
				body.WriteString(intString(scale))
				body.WriteString("\" height=\"")
				body.WriteString(intString(scale))
				body.WriteString("\"/>")
			}
		}
	}
	return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ` + intString(total) + ` ` + intString(total) + `" width="` + intString(total) + `" height="` + intString(total) + `"><rect width="100%" height="100%" fill="white"/><g fill="black">` + body.String() + `</g></svg>`, nil
}

func intString(v int) string {
	if v == 0 {
		return "0"
	}
	var digits [20]byte
	pos := len(digits)
	for v > 0 {
		pos--
		digits[pos] = byte('0' + v%10)
		v /= 10
	}
	return string(digits[pos:])
}
