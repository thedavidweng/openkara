package lyrics

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/thedavidweng/openkara/internal/model"
)

type LRCMetadata struct {
	Artist, Title, Album string
	OffsetMS             *int64
}

// eachLine invokes fn for every line in s without allocating a slice of the
// input; returning false stops the iteration early.
func eachLine(s string, fn func(line string) bool) {
	for {
		line, rest, found := strings.Cut(s, "\n")
		if !fn(line) || !found {
			return
		}
		s = rest
	}
}

func ParseLRCMetadata(lrc string) LRCMetadata {
	var meta LRCMetadata
	eachLine(lrc, func(line string) bool {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.HasPrefix(line, "[") {
			return true
		}
		end := findTagClose(line[1:])
		if end < 0 {
			return true
		}
		key, value, ok := strings.Cut(line[1:1+end], ":")
		if !ok {
			return true
		}
		value = strings.TrimSpace(value)
		switch key {
		case "ar":
			meta.Artist = value
		case "ti":
			meta.Title = value
		case "al":
			meta.Album = value
		case "offset":
			if offset, err := strconv.ParseInt(value, 10, 64); err == nil {
				meta.OffsetMS = &offset
			}
		}
		return true
	})
	return meta
}

func findTagClose(s string) int {
	depth := 0
	for i, r := range s {
		switch r {
		case '[':
			depth++
		case ']':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return strings.LastIndex(s, "]")
}

func ParseLRC(lrc string) ([]model.LyricLine, error) {
	var out []model.LyricLine
	var parseErr error
	eachLine(lrc, func(rawLine string) bool {
		cursor := strings.TrimSuffix(rawLine, "\r")
		var stamps []uint64
		for strings.HasPrefix(cursor, "[") {
			end := strings.IndexByte(cursor[1:], ']')
			if end < 0 {
				parseErr = fmt.Errorf("missing closing ] in LRC line: %s", rawLine)
				return false
			}
			stamp, ok, err := parseTimestampTag(cursor[1 : 1+end])
			if err != nil {
				parseErr = err
				return false
			}
			if !ok {
				stamps = nil
				break
			}
			stamps = append(stamps, stamp)
			cursor = cursor[end+2:]
		}
		if len(stamps) == 0 {
			return true
		}
		plain, words := ParseWordTokens(strings.TrimSpace(cursor))
		if len(stamps) == 1 {
			out = append(out, model.LyricLine{TimeMS: stamps[0], Text: plain, Words: words})
			return true
		}
		for _, stamp := range stamps {
			out = append(out, model.LyricLine{TimeMS: stamp, Text: plain, Words: cloneWords(words)})
		}
		return true
	})
	if parseErr != nil {
		return nil, parseErr
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TimeMS < out[j].TimeMS })
	return out, nil
}

// markJoins finds the tokens that continue the word before them: no space
// stands between the two in the source text.
func markJoins(words []model.LyricWord) {
	for i := 1; i < len(words); i++ {
		left, right := words[i-1].Text, words[i].Text
		words[i-1].JoinsNext = left != "" && right != "" && strings.TrimRightFunc(left, unicode.IsSpace) == left && strings.TrimLeftFunc(right, unicode.IsSpace) == right
	}
}

func cloneWords(words []model.LyricWord) []model.LyricWord {
	return append([]model.LyricWord(nil), words...)
}

func ParseWordTokens(text string) (string, []model.LyricWord) {
	if !strings.Contains(text, "<") {
		return text, nil
	}
	var tokens []model.LyricWord
	var plain strings.Builder
	for len(text) > 0 {
		if !strings.HasPrefix(text, "<") {
			next := strings.IndexByte(text, '<')
			if next < 0 {
				next = len(text)
			}
			plain.WriteString(text[:next])
			text = text[next:]
			continue
		}
		end := strings.IndexByte(text[1:], '>')
		if end < 0 {
			plain.WriteByte('<')
			text = text[1:]
			continue
		}
		stamp, ok, err := parseTimestampTag(text[1 : 1+end])
		if err != nil || !ok {
			plain.WriteByte('<')
			text = text[1:]
			continue
		}
		rest := text[end+2:]
		wordEnd := strings.IndexByte(rest, '<')
		if wordEnd < 0 {
			wordEnd = len(rest)
		}
		word := rest[:wordEnd]
		plain.WriteString(word)
		tokens = append(tokens, model.LyricWord{TimeMS: stamp, EndMS: stamp, Text: word})
		text = rest[wordEnd:]
	}
	if len(tokens) == 0 {
		return plain.String(), nil
	}
	markJoins(tokens)
	for i := range tokens {
		if i+1 < len(tokens) {
			tokens[i].EndMS = tokens[i+1].TimeMS
		} else {
			tokens[i].EndMS = tokens[i].TimeMS + 500
		}
	}
	return plain.String(), tokens
}

// parseUintFast parses a short all-digit ASCII string without strconv's
// overhead, falling back to strconv for anything unusual so the behavior for
// signs, overflow and invalid input is identical.
func parseUintFast(s string) (uint64, error) {
	if n := len(s); n > 0 && n <= 18 {
		var v uint64
		for i := 0; i < n; i++ {
			c := s[i]
			if c < '0' || c > '9' {
				return strconv.ParseUint(s, 10, 64)
			}
			v = v*10 + uint64(c-'0')
		}
		return v, nil
	}
	return strconv.ParseUint(s, 10, 64)
}

func parseTimestampTag(tag string) (uint64, bool, error) {
	minuteText, rest, ok := strings.Cut(tag, ":")
	if !ok {
		return 0, false, nil
	}
	secondText, fractionText, hasFraction := strings.Cut(rest, ".")
	if !hasFraction {
		secondText, fractionText, hasFraction = strings.Cut(rest, ":")
	}
	minutes, err1 := parseUintFast(minuteText)
	seconds, err2 := parseUintFast(secondText)
	if err1 != nil || err2 != nil {
		return 0, false, nil
	}
	if seconds >= 60 {
		return 0, false, fmt.Errorf("invalid LRC seconds value %d in tag %s", seconds, tag)
	}
	var fractionMS uint64
	if hasFraction {
		frac, err := parseUintFast(fractionText)
		if err != nil || len(fractionText) > 3 || len(fractionText) == 0 {
			return 0, false, nil
		}
		for scale := len(fractionText); scale < 3; scale++ {
			frac *= 10
		}
		fractionMS = frac
	}
	return minutes*60_000 + seconds*1_000 + fractionMS, true, nil
}

var nonLatinScriptSpans = [][2]rune{
	{0x3040, 0x30ff}, {0x4e00, 0x9fff}, {0xac00, 0xd7af}, {0x0400, 0x04ff},
	{0x0900, 0x097f}, {0x0a80, 0x0aff}, {0x0a00, 0x0a7f}, {0x0c00, 0x0c7f},
	{0x0c80, 0x0cff}, {0x0b00, 0x0b7f}, {0x0b80, 0x0bff}, {0x0d00, 0x0d7f},
	{0x0980, 0x09ff}, {0x0600, 0x06ff}, {0x0590, 0x05ff}, {0x0e00, 0x0e7f},
}

func nonLatinScriptRune(r rune) bool {
	if r < 0x0400 {
		return false
	}
	for _, span := range nonLatinScriptSpans {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	return false
}

func isLatinScriptText(text string) bool {
	hasLetter := false
	for _, r := range text {
		if nonLatinScriptRune(r) {
			return false
		}
		hasLetter = hasLetter || unicode.IsLetter(r)
	}
	return hasLetter
}

var nonSingableCreditPrefixes = []string{
	"作词", "作詞", "作曲", "编曲", "編曲", "词", "詞", "曲",
	"演唱", "制作人", "製作人", "混音", "母带", "母帶", "监制", "監製",
	"录音", "錄音", "出品", "发行", "發行", "和声", "和聲", "企划", "企劃",
	"统筹", "統籌", "吉他", "贝斯", "貝斯", "钢琴", "鋼琴", "弦乐", "弦樂",
	"lyricist", "composer", "arranger", "producer",
}

func isPureMusicNotice(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" {
		return false
	}
	s = strings.TrimRight(s, "。！!.,，~～ ")
	switch s {
	case "纯音乐，请欣赏", "纯音乐,请欣赏", "纯音乐 请欣赏", "纯音乐",
		"純音樂，請欣賞", "純音樂,請欣賞", "純音樂 請欣賞", "純音樂",
		"无歌词", "無歌詞", "暂无歌词", "暫無歌詞":
		return true
	}
	return strings.Contains(s, "纯音乐，请欣赏") ||
		strings.Contains(s, "純音樂，請欣賞") ||
		strings.Contains(s, "没有填词的纯音乐") ||
		strings.Contains(s, "沒有填詞的純音樂")
}

func isCreditMetadataLine(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	for _, prefix := range nonSingableCreditPrefixes {
		if strings.HasPrefix(lower, prefix) {
			rest := strings.TrimSpace(lower[len(prefix):])
			if strings.HasPrefix(rest, ":") || strings.HasPrefix(rest, "：") {
				return true
			}
		}
	}
	return false
}

func isNonSingableLyricLine(text string) bool {
	return isPureMusicNotice(text) || isCreditMetadataLine(text)
}

// IsPureMusicPlaceholderLyrics reports whether raw LRC text contains only
// pure-music notice and credit lines without actual lyrics.
func IsPureMusicPlaceholderLyrics(raw string) bool {
	lines, err := ParseLRC(raw)
	if err != nil || len(lines) == 0 {
		return false
	}
	hasNotice := false
	for _, line := range lines {
		text := strings.TrimSpace(line.Text)
		if text == "" {
			continue
		}
		if isPureMusicNotice(text) {
			hasNotice = true
			continue
		}
		if isCreditMetadataLine(text) {
			continue
		}
		return false
	}
	return hasNotice
}

// LineNeedsRomanization reports whether a line's text is non-Latin and so
// benefits from generated romanization, mirroring lyric-romanizer's detector.
func LineNeedsRomanization(line model.LyricLine) bool {
	return lineNeedsRomanization(line)
}

func lineNeedsRomanization(line model.LyricLine) bool {
	text := strings.TrimSpace(line.Text)
	return text != "" && !isLatinScriptText(text) && !isNonSingableLyricLine(text)
}

func transcriptionCandidate(line model.LyricLine) bool {
	return strings.TrimSpace(line.Text) != "" && len(line.Words) == 0 && isLatinScriptText(line.Text)
}

func companionTimestampClose(a, b uint64) bool {
	if a > b {
		return a-b <= 50
	}
	return b-a <= 50
}

func splitCompanionRomanization(lines []model.LyricLine) []model.LyricLine {
	primaryCount, pairCount := 0, 0
	for i, line := range lines {
		if lineNeedsRomanization(line) {
			primaryCount++
		}
		if i > 0 && companionTimestampClose(lines[i-1].TimeMS, line.TimeMS) && lineNeedsRomanization(lines[i-1]) && transcriptionCandidate(line) {
			pairCount++
		}
	}
	if pairCount < 3 || primaryCount == 0 || pairCount*2 < primaryCount {
		return lines
	}

	kept := make([]model.LyricLine, 0, len(lines))
	romans := make([]string, 0, len(lines))
	for _, line := range lines {
		previousIndex := len(kept) - 1
		if previousIndex >= 0 && romans[previousIndex] == "" && companionTimestampClose(kept[previousIndex].TimeMS, line.TimeMS) && lineNeedsRomanization(kept[previousIndex]) && transcriptionCandidate(line) {
			romans[previousIndex] = strings.TrimSpace(line.Text)
			continue
		}
		kept = append(kept, line)
		romans = append(romans, "")
	}
	for i := range kept {
		if romans[i] != "" && (kept[i].Roman == nil || strings.TrimSpace(*kept[i].Roman) == "") {
			roman := romans[i]
			kept[i].Roman = &roman
		}
	}
	return kept
}

func HasWordTokens(lines []model.LyricLine) bool {
	for _, line := range lines {
		if len(line.Words) > 0 {
			return true
		}
	}
	return false
}

func looksLikeLYS(raw string) bool {
	looks := false
	eachLine(raw, func(line string) bool {
		if line = strings.TrimSpace(line); line != "" {
			looks = len(line) >= 3 && line[0] == '[' && unicode.IsDigit(rune(line[1])) && line[2] == ']'
			return false
		}
		return true
	})
	return looks
}

type Format string

const (
	FormatLRC   Format = "lrc"
	FormatTTML  Format = "ttml"
	FormatLYS   Format = "lys"
	FormatPlain Format = "plain"
)

type Recognition struct {
	Format Format
	Lines  []model.LyricLine
}

// Recognize parses raw with the same format detection used for saved lyrics.
func Recognize(raw string) (Recognition, error) {
	trimmed := strings.TrimSpace(raw)
	if LooksLikeTTML(trimmed) {
		lines, err := ParseTTML(raw)
		return Recognition{Format: FormatTTML, Lines: lines}, err
	}
	if looksLikeLYS(trimmed) {
		if lines, err := ParseLYS(raw); err == nil && len(lines) > 0 {
			return Recognition{Format: FormatLYS, Lines: lines}, nil
		}
	}
	lines, err := ParseLRC(trimmed)
	if err != nil {
		return Recognition{Format: FormatLRC}, err
	}
	if len(lines) == 0 {
		return Recognition{Format: FormatPlain}, nil
	}
	return Recognition{Format: FormatLRC, Lines: lines}, nil
}

func ParseAuto(raw string) ([]model.LyricLine, error) {
	recognized, err := Recognize(raw)
	return recognized.Lines, err
}

// PlainLines returns the sung text of stored lyrics, without the lines that
// only romanize another line.
func PlainLines(raw string) []string {
	doc, err := documentFromRaw("", raw, nil, 0)
	if err != nil {
		return nil
	}
	out := make([]string, len(doc.Lines))
	for i, line := range doc.Lines {
		out[i] = line.Text
	}
	return out
}

func LooksLikeTTML(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return strings.HasPrefix(trimmed, "<?xml") || strings.HasPrefix(trimmed, "<tt")
}

func OffsetMSForRaw(raw string) int64 {
	if LooksLikeTTML(raw) {
		if offset, ok := ParseTTMLDeclaredOffsetMS(raw); ok {
			return offset
		}
		return 0
	}
	if offset := ParseLRCMetadata(raw).OffsetMS; offset != nil {
		return *offset
	}
	return 0
}

func AcceptsAsTimed(source model.LyricsSource, raw string) bool {
	if source == model.LyricsSourceAMLL {
		lines, err := ParseTTML(raw)
		return err == nil && HasWordTokens(lines)
	}
	if LooksLikeTTML(raw) || source == model.LyricsSourceLRCAPITTML || source == model.LyricsSourceSidecarTTML || source == model.LyricsSourceManualTTML {
		lines, err := ParseTTML(raw)
		return err == nil && len(lines) > 0
	}
	lines, err := ParseLRC(strings.TrimSpace(raw))
	return err == nil && len(lines) > 0
}

func isDigitByte(c byte) bool { return c >= '0' && c <= '9' }

// scanLYSLine scans content for `text(start,duration)` tokens with the same
// left-to-right, lazy-text semantics as the former `(.*?)\((\d+),(\d+)\)`
// regex: text is whatever precedes the first valid timing group, invalid
// parenthesized runs stay part of the text, and a ')' immediately after a
// token is appended to its text.
func scanLYSLine(content string) []model.LyricWord {
	var words []model.LyricWord
	pos := 0
	for pos <= len(content) {
		open := -1
		var startMS, durMS uint64
		closeIdx := 0
		for i := pos; i < len(content); i++ {
			if content[i] != '(' {
				continue
			}
			j := i + 1
			numStart := j
			var sv uint64
			sv, j = scanLYSDigits(content, j)
			if j == numStart || j >= len(content) || content[j] != ',' {
				continue
			}
			j++
			numStart = j
			var dv uint64
			dv, j = scanLYSDigits(content, j)
			if j == numStart || j >= len(content) || content[j] != ')' {
				continue
			}
			open, startMS, durMS, closeIdx = i, sv, dv, j
			break
		}
		if open < 0 {
			break
		}
		text := content[pos:open]
		end := closeIdx + 1
		if end < len(content) && content[end] == ')' {
			text += ")"
		}
		words = append(words, model.LyricWord{TimeMS: startMS, EndMS: startMS + durMS, Text: text})
		pos = end
	}
	markJoins(words)
	for i := range words {
		words[i].Text = strings.TrimSpace(words[i].Text)
	}
	return words
}

// scanLYSDigits consumes ASCII digits starting at i and returns the value with
// strconv.ParseUint-compatible overflow clamping.
func scanLYSDigits(s string, i int) (uint64, int) {
	var v uint64
	overflow := false
	for i < len(s) && isDigitByte(s[i]) {
		if !overflow {
			d := uint64(s[i] - '0')
			if v > (math.MaxUint64-d)/10 {
				overflow = true
			} else {
				v = v*10 + d
			}
		}
		i++
	}
	if overflow {
		v = math.MaxUint64
	}
	return v, i
}

func ParseLYS(lys string) ([]model.LyricLine, error) {
	var lines []model.LyricLine
	eachLine(lys, func(rawLine string) bool {
		rawLine = strings.TrimSpace(rawLine)
		if len(rawLine) < 3 || rawLine[0] != '[' || !isDigitByte(rawLine[1]) || rawLine[2] != ']' {
			return true
		}
		prop := int(rawLine[1] - '0')
		content := rawLine[3:]
		words := scanLYSLine(content)
		if len(words) == 0 {
			return true
		}
		line := model.LyricLine{TimeMS: words[0].TimeMS, EndMS: wordsEnd(words)}
		for _, word := range words[1:] {
			line.TimeMS = min(line.TimeMS, word.TimeMS)
		}
		background := prop >= 6 || prop == 0 && strings.HasPrefix(words[0].Text, "(") && strings.HasSuffix(words[len(words)-1].Text, ")")
		if background {
			for i := range words {
				words[i].Text = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(words[i].Text, "("), ")"))
			}
			line.BgWords = words
		} else {
			line.Words = words
		}
		line.Text = lysDisplayText(words)
		lines = append(lines, line)
		return true
	})
	return lines, nil
}

func lysDisplayText(tokens []model.LyricWord) string {
	var out strings.Builder
	for i, token := range tokens {
		out.WriteString(token.Text)
		if i+1 < len(tokens) && !containsCJK(token.Text) && !containsCJK(tokens[i+1].Text) {
			out.WriteByte(' ')
		}
	}
	return out.String()
}

func containsCJK(text string) bool {
	for _, r := range text {
		if r >= 0x4E00 && r <= 0x9FFF || r >= 0x3040 && r <= 0x30FF || r >= 0xAC00 && r <= 0xD7A3 {
			return true
		}
	}
	return false
}

func ParsePlainText(text string) []model.LyricLine {
	parts := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n")
	lines := make([]model.LyricLine, len(parts))
	for i, part := range parts {
		lines[i] = model.LyricLine{TimeMS: uint64(i), Text: strings.TrimSpace(part)}
	}
	return lines
}
