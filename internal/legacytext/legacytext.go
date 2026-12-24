// Package legacytext reads text written before UTF-8 was the norm: song tags
// and lyrics files that older Chinese software saved as GBK.
package legacytext

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dhowden/tag"
	"golang.org/x/text/encoding/simplifiedchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// Tag repairs the text of a tag in the given format. ID3 cannot declare GBK, so taggers stored it (or
// UTF-8) in the ISO-8859-1 field, and the tag reader returns either one rune
// per byte or, for ID3v1, the bytes themselves. Real ISO-8859-1 is
// kept, and so are the other formats, which are always UTF-8.
func Tag(format tag.Format, value string) string {
	if !strings.HasPrefix(string(format), "ID3") {
		return value
	}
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
// GBK. Data that reads as neither is returned as it is.
func File(data []byte) string {
	if text, _, err := transform.Bytes(unicodeenc.BOMOverride(transform.Nop), data); err == nil {
		data = text
	}
	if utf8.Valid(data) {
		return string(data)
	}
	if chinese, ok := decodeGBK(data); ok && !looksLatin(data) {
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
// rather than GBK pairs. An accent stands alone, as in "Motörhead", or two
// share a word, as in "Coração" and "Ääni". A few GBK characters end in an
// ASCII byte, so a lone one among pairs does not decide.
func looksLatin(data []byte) bool {
	at := func(i int) byte {
		if i < 0 || i >= len(data) {
			return 0
		}
		return data[i]
	}
	lower := func(b byte) bool { return b >= 'a' && b <= 'z' }
	letter := func(b byte) bool { return lower(b | 0x20) }
	accents, pairs := 0, 0
	for i := 0; i < len(data); {
		start := i
		for i < len(data) && data[i] >= utf8.RuneSelf {
			i++
		}
		before, after := at(start-1), at(i)
		switch run := i - start; {
		case run == 0:
			i++
		case run == 2 && data[start] >= 0xc0 && data[start+1] >= 0xc0 &&
			(lower(before) || lower(after) || letter(before) && letter(after)):
			accents++
		default:
			pairs += run / 2
			accents += run % 2
		}
	}
	return accents >= pairs
}
