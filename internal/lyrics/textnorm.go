package lyrics

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Shared text normalization helpers for metadata matching. The scanners
// below replace what used to be regular expressions: they walk the input
// once with bracket-depth and word-boundary logic, using ASCII fast paths
// and exact Unicode simple-fold comparisons so non-ASCII input (including
// fold edge cases like the Kelvin sign) behaves exactly like the previous
// case-insensitive patterns.

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func asciiSpaceCollapsed(s string) bool {
	if s == "" {
		return true
	}
	if s[0] == ' ' || s[len(s)-1] == ' ' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r' {
			return false
		}
		if c == ' ' && s[i+1] == ' ' {
			return false
		}
	}
	return true
}

func collapseWhitespace(s string) string {
	if asciiSpaceCollapsed(s) {
		return s
	}
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
}

func lowerNFKC(s string) string {
	if isASCIIString(s) {
		return strings.ToLower(s)
	}
	return strings.ToLower(norm.NFKC.String(s))
}

func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// wordByteBefore reports whether the byte just before pos is an ASCII word
// byte; non-ASCII bytes count as non-word here because every noise word is
// pure ASCII and a word character adjoining it must be ASCII to affect the
// boundary.
func wordByteBefore(s string, pos int) bool {
	return pos > 0 && isWordByte(s[pos-1])
}

func wordByteAt(s string, pos int) bool {
	return pos < len(s) && isWordByte(s[pos])
}

// foldEqualFold reports whether the rune at pos in s case-folds to the
// lowercase ASCII byte want, using Unicode simple folding for non-ASCII
// input (so e.g. the Kelvin sign matches 'k' exactly like the regexp engine).
func foldRuneAt(s string, pos int, want byte) (int, bool) {
	c := s[pos]
	if c < 0x80 {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		return 1, c == want
	}
	r, size := utf8.DecodeRuneInString(s[pos:])
	target := rune(want)
	for f := unicode.SimpleFold(target); ; f = unicode.SimpleFold(f) {
		if f == r {
			return size, true
		}
		if f == target {
			break
		}
	}
	// SimpleFold cycles back to the start; one full cycle without a hit
	// means no fold matches.
	return size, false
}

// matchFoldLit matches a lowercase ASCII literal at pos with Unicode
// case-insensitive semantics; returns the end position or -1.
func matchFoldLit(s string, pos int, lit string) int {
	p := pos
	for i := 0; i < len(lit); i++ {
		if p >= len(s) {
			return -1
		}
		n, ok := foldRuneAt(s, p, lit[i])
		if !ok {
			return -1
		}
		p += n
	}
	return p
}

func isSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

// matchNoiseWord tries the featuring noise-word alternation at pos in
// exactly the regex order (feat\.?, ft\.?, featuring, with, or feat-only set
// when withSuffix is false), requiring a word boundary after the match.
// Returns the end of the match or -1.
func matchNoiseWord(s string, pos int, allowWith bool) int {
	type alt struct {
		lit    string
		dotOpt bool
	}
	alts := []alt{{"feat", true}, {"ft", true}, {"featuring", false}}
	if allowWith {
		alts = append(alts, alt{"with", false})
	}
	for _, a := range alts {
		end := matchFoldLit(s, pos, a.lit)
		if end < 0 {
			continue
		}
		if a.dotOpt {
			// feat\.? / ft\.?: prefer consuming the dot like the greedy regex,
			// then require the boundary; backtrack to the bare word.
			if end < len(s) && s[end] == '.' {
				if !wordByteAt(s, end+1) {
					return end + 1
				}
			}
			if !wordByteAt(s, end) {
				return end
			}
			continue
		}
		if !wordByteAt(s, end) {
			return end
		}
	}
	return -1
}

func boundaryBefore(s string, pos int) bool {
	return wordByteBefore(s, pos) != wordByteAt(s, pos)
}

// stripFeatNoise removes featuring noise exactly like the former featNoise
// pattern: any bracket pair whose content mentions a featuring word, and any
// whitespace-joined featuring tail reaching the end of the string.
func stripFeatNoise(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	i := 0
	for i < len(s) {
		c := s[i]
		if c == '(' || c == '[' {
			close := -1
			for j := i + 1; j < len(s); j++ {
				if s[j] == ')' || s[j] == ']' {
					close = j
					break
				}
			}
			if close > 0 {
				content := s[i+1 : close]
				if scanNoiseInContent(content, true) {
					i = close + 1
					continue
				}
			}
		}
		if isSpaceByte(c) {
			// \s+(feat|ft|featuring)\b.*$ — the tail must reach the end of
			// the string without a newline, as the dot never matches one.
			j := i
			for j < len(s) && isSpaceByte(s[j]) {
				j++
			}
			if end := matchNoiseWord(s, j, false); end >= 0 && boundaryBefore(s, j) && !strings.ContainsRune(s[end:], '\n') {
				break
			}
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}

// scanNoiseInContent reports whether content contains a featuring noise word
// with regex word boundaries on both sides.
func scanNoiseInContent(content string, allowWith bool) bool {
	for pos := 0; pos < len(content); pos++ {
		c := content[pos]
		if c >= 0x80 {
			_, size := utf8.DecodeRuneInString(content[pos:])
			if end := matchNoiseWord(content, pos, allowWith); end >= 0 && boundaryBefore(content, pos) {
				return true
			}
			pos += size - 1
			continue
		}
		if c != 'f' && c != 'F' && c != 'w' && c != 'W' {
			continue
		}
		if end := matchNoiseWord(content, pos, allowWith); end >= 0 && boundaryBefore(content, pos) {
			return true
		}
	}
	return false
}

// stripVersionNoise removes bracket pairs whose entire content is one
// version noise phrase.
func stripVersionNoise(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	i := 0
	for i < len(s) {
		c := s[i]
		if c == '(' || c == '[' {
			close := -1
			for j := i + 1; j < len(s); j++ {
				if s[j] == ')' || s[j] == ']' {
					close = j
					break
				}
			}
			if close > 0 && matchVersionNoiseContent(s[i+1:close]) {
				i = close + 1
				continue
			}
		}
		out.WriteByte(c)
		i++
	}
	return out.String()
}

type noiseCursor struct {
	s   string
	pos int
}

func (c *noiseCursor) lit(word string) bool {
	end := matchFoldLit(c.s, c.pos, word)
	if end < 0 {
		return false
	}
	c.pos = end
	return true
}

func (c *noiseCursor) ws1() bool {
	start := c.pos
	for c.pos < len(c.s) && isSpaceByte(c.s[c.pos]) {
		c.pos++
	}
	return c.pos > start
}

func (c *noiseCursor) digits4() bool {
	if c.pos+4 > len(c.s) {
		return false
	}
	for k := 0; k < 4; k++ {
		if c.s[c.pos+k] < '0' || c.s[c.pos+k] > '9' {
			return false
		}
	}
	c.pos += 4
	return true
}

func (c *noiseCursor) end() bool { return c.pos == len(c.s) }

func (c *noiseCursor) save() int { return c.pos }

func (c *noiseCursor) restore(pos int) { c.pos = pos }

// matchVersionBody reports whether body is exactly one version noise phrase,
// reproducing the former regex alternatives with their greedy backtracking.
func matchVersionBody(body string) bool {
	c := &noiseCursor{s: body}
	// official(?:\s+(?:music\s+)?video)?
	{
		c.pos = 0
		if c.lit("official") {
			if c.end() {
				return true
			}
			save := c.save()
			if c.ws1() {
				music := c.save()
				if !c.lit("music") || !c.ws1() {
					c.restore(music)
				}
				if c.lit("video") && c.end() {
					return true
				}
			}
			c.restore(save)
		}
	}
	// lyric\s+video
	if matchFixedPhrase(body, "lyric", "video") {
		return true
	}
	switch body {
	case "伴奏", "纯音乐", "純音樂", "カラオケ", "オフボーカル":
		return true
	}
	for _, single := range []string{"audio", "mv", "karaoke", "instrumental", "inst", "inst.", "live", "deluxe", "explicit", "clean", "version", "edit", "mono", "stereo"} {
		c.pos = 0
		if c.lit(single) && c.end() {
			return true
		}
	}
	// off[\s-]?vocal
	c.pos = 0
	if c.lit("off") {
		if c.pos < len(body) && (body[c.pos] == '-' || isSpaceByte(body[c.pos])) {
			c.pos++
		}
		if c.lit("vocal") && c.end() {
			return true
		}
	}
	// radio\s+edit
	if matchFixedPhrase(body, "radio", "edit") {
		return true
	}
	// remaster(?:ed)?(?:\s+\d{4})?
	c.pos = 0
	if c.lit("remaster") {
		if c.end() {
			return true
		}
		ed := c.save()
		c.lit("ed")
		if c.end() {
			return true
		}
		afterEd := c.save()
		if c.ws1() && c.digits4() && c.end() {
			return true
		}
		c.restore(afterEd)
		if c.end() {
			return true
		}
		// backtrack the optional ed and retry the year without it
		c.restore(ed)
		if c.ws1() && c.digits4() && c.end() {
			return true
		}
		if c.end() {
			return true
		}
	}
	// bonus(?:\s+track)?
	c.pos = 0
	if c.lit("bonus") {
		if c.end() {
			return true
		}
		save := c.save()
		if c.ws1() && c.lit("track") && c.end() {
			return true
		}
		c.restore(save)
	}
	// re-?record(?:ed)?
	c.pos = 0
	if c.lit("re") {
		if c.pos < len(body) && body[c.pos] == '-' {
			c.pos++
		}
		if c.lit("record") {
			if c.end() {
				return true
			}
			c.lit("ed")
			if c.end() {
				return true
			}
		}
	}
	return false
}

// matchFixedPhrase matches two literals joined by \s+ and nothing else.
func matchFixedPhrase(body, first, second string) bool {
	c := &noiseCursor{s: body}
	return c.lit(first) && c.ws1() && c.lit(second) && c.end()
}

// matchVersionNoiseContent reports whether content, trimmed of leading and
// trailing whitespace, is exactly one version noise phrase — the same
// language the former versionNoise pattern matched inside brackets.
func matchVersionNoiseContent(content string) bool {
	start := 0
	for start < len(content) && isSpaceByte(content[start]) {
		start++
	}
	end := len(content)
	for end > start && isSpaceByte(content[end-1]) {
		end--
	}
	if end <= start {
		return false
	}
	return matchVersionBody(content[start:end])
}

// CleanLookupTitle strips bracketed version/instrumental suffixes (such as
// "(instrumental)", "（伴奏）", "[Karaoke]") while preserving the original
// casing so karaoke/instrumental tracks match the original vocal lyrics.
func CleanLookupTitle(title string) string {
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return ""
	}
	normalizedBrackets := strings.NewReplacer("（", "(", "）", ")", "【", "[", "】", "]").Replace(trimmed)
	cleaned := strings.TrimSpace(collapseWhitespace(stripVersionNoise(normalizedBrackets)))
	if cleaned == "" {
		return trimmed
	}
	return cleaned
}

// splitArtistsNoise splits on the former artistSplit separators: comma,
// slash, ampersand, semicolon, plus (with optional surrounding whitespace),
// x/× surrounded by whitespace, and featuring words surrounded by
// whitespace.
func splitArtistsNoise(s string) []string {
	var out []string
	start := 0
	i := 0
	for i < len(s) {
		c := s[i]
		sepEnd := -1
		switch c {
		case ',', '/', '&', ';', '+':
			sepEnd = i + 1
			for sepEnd < len(s) && isSpaceByte(s[sepEnd]) {
				sepEnd++
			}
			// include leading whitespace of the separator in the cut
			for i > start && isSpaceByte(s[i-1]) {
				i--
			}
		case ' ', '\t', '\n', '\f', '\r':
			j := i
			for j < len(s) && isSpaceByte(s[j]) {
				j++
			}
			rest := s[j:]
			if len(rest) > 0 {
				if rest[0] == 'x' || rest[0] == 0xC3 && len(rest) > 1 && rest[1] == 0x97 {
					n := 1
					if rest[0] == 0xC3 {
						n = 2
					}
					after := j + n
					if after < len(s) && isSpaceByte(s[after]) {
						sepEnd = after + 1
						for sepEnd < len(s) && isSpaceByte(s[sepEnd]) {
							sepEnd++
						}
					}
				} else if end := matchNoiseWord(s, j, true); end >= 0 && end < len(s) && isSpaceByte(s[end]) {
					sepEnd = end + 1
					for sepEnd < len(s) && isSpaceByte(s[sepEnd]) {
						sepEnd++
					}
				}
			}
		}
		if sepEnd >= 0 {
			out = append(out, s[start:i])
			start = sepEnd
			i = sepEnd
			continue
		}
		i++
	}
	out = append(out, s[start:])
	return out
}
