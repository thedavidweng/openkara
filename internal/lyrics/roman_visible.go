package lyrics

import (
	"strings"
	"unicode"

	"github.com/thedavidweng/openkara/internal/model"
	"golang.org/x/text/unicode/norm"
)

func romanizationComparableText(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	for _, r := range text {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			r -= 0xFEE0
		case r == 0x3000:
			r = ' '
		case r == '‘' || r == '’' || r == '‛' || r == '′':
			r = '\''
		case r == '“' || r == '”' || r == '„' || r == '″':
			r = '"'
		}
		out.WriteRune(r)
	}
	return strings.Join(strings.Fields(strings.ToLower(norm.NFC.String(out.String()))), " ")
}

func romanizationAlnumText(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			out.WriteRune(r)
		}
	}
	return out.String()
}

// SameRomanizationAsOriginal reports whether romanization adds no information
// beyond the original lyric text: case, whitespace, full-width Latin forms,
// quote style, and punctuation do not count as differences. Diacritics do,
// in either composed or decomposed form.
func SameRomanizationAsOriginal(original, roman string) bool {
	originalText := romanizationComparableText(original)
	romanText := romanizationComparableText(roman)
	if originalText == romanText {
		return true
	}
	originalAlnum := romanizationAlnumText(originalText)
	return originalAlnum != "" && originalAlnum == romanizationAlnumText(romanText)
}

// LineMissesRomanization reports whether a line needs generated romanization:
// its text is non-Latin and it carries none worth rendering.
func LineMissesRomanization(line model.LyricLine) bool {
	return LineNeedsRomanization(line) && VisibleRomanization(line.Text, line.Roman) == nil
}

// VisibleRomanization returns the romanization worth rendering, or nil when
// it is empty, duplicates the original lyric text, or belongs to a non-singable
// notice or credit line.
func VisibleRomanization(original string, roman *string) *string {
	if roman == nil || isNonSingableLyricLine(original) {
		return nil
	}
	trimmed := strings.TrimSpace(*roman)
	if trimmed == "" || SameRomanizationAsOriginal(original, trimmed) {
		return nil
	}
	if trimmed != *roman {
		return &trimmed
	}
	return roman
}
