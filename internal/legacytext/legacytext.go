// Package legacytext reads text written before UTF-8 was the norm: song tags
// and lyrics files that older Chinese software saved as GBK.
package legacytext

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// Tag repairs a tag value. ID3 cannot declare GBK, so taggers stored it (or
// UTF-8) in the ISO-8859-1 field, and the tag reader returns either one rune
// per byte or, for ID3v1, the bytes themselves. Real ISO-8859-1 is kept.
func Tag(value string) string {
	raw := []byte(value)
	if utf8.ValidString(value) {
		raw = raw[:0:0]
		for _, r := range value {
			if r > 0xff {
				return value
			}
			raw = append(raw, byte(r))
		}
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	if chinese, ok := decodeGBK(raw); ok && !looksLatin(raw) && strings.ContainsFunc(chinese, isHan) {
		return chinese
	}
	latin := make([]rune, len(raw))
	for i, b := range raw {
		latin[i] = rune(b)
	}
	return string(latin)
}

// File decodes a text file: a byte order mark decides, then valid UTF-8, then
// GBK. Data in any other encoding is returned as it is.
func File(data []byte) string {
	if text, _, err := transform.Bytes(unicodeenc.BOMOverride(transform.Nop), data); err == nil {
		data = text
	}
	if utf8.Valid(data) {
		return string(data)
	}
	if chinese, ok := decodeGBK(data); ok {
		return chinese
	}
	return string(data)
}

func decodeGBK(data []byte) (string, bool) {
	text, err := simplifiedchinese.GBK.NewDecoder().Bytes(data)
	return string(text), err == nil && !strings.ContainsRune(string(text), utf8.RuneError)
}

func isHan(r rune) bool { return unicode.Is(unicode.Han, r) }

// looksLatin reports whether the high bytes of data read as accented letters
// rather than GBK pairs: one stands alone, as in "Motörhead", or a letter is
// doubled inside a word, as in "Ääni".
func looksLatin(data []byte) bool {
	letter := func(i int) bool {
		return i >= 0 && i < len(data) && (data[i]|0x20 >= 'a' && data[i]|0x20 <= 'z')
	}
	for i := 0; i < len(data); i++ {
		if data[i] < utf8.RuneSelf {
			continue
		}
		if i+1 == len(data) || data[i+1] < utf8.RuneSelf {
			return true
		}
		if data[i+1] >= 0xe0 && data[i]|0x20 == data[i+1] && (letter(i-1) || letter(i+2)) {
			return true
		}
		i++
	}
	return false
}
