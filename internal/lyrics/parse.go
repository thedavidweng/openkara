package lyrics

import (
	"fmt"
	"regexp"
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

func ParseLRCMetadata(lrc string) LRCMetadata {
	var meta LRCMetadata
	for _, line := range strings.Split(lrc, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.HasPrefix(line, "[") {
			continue
		}
		end := findTagClose(line[1:])
		if end < 0 {
			continue
		}
		key, value, ok := strings.Cut(line[1:1+end], ":")
		if !ok {
			continue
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
	}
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
	for _, rawLine := range strings.Split(lrc, "\n") {
		cursor := strings.TrimSuffix(rawLine, "\r")
		var stamps []uint64
		for strings.HasPrefix(cursor, "[") {
			end := strings.IndexByte(cursor[1:], ']')
			if end < 0 {
				return nil, fmt.Errorf("missing closing ] in LRC line: %s", rawLine)
			}
			stamp, ok, err := parseTimestampTag(cursor[1 : 1+end])
			if err != nil {
				return nil, err
			}
			if !ok {
				stamps = nil
				break
			}
			stamps = append(stamps, stamp)
			cursor = cursor[end+2:]
		}
		if len(stamps) == 0 {
			continue
		}
		plain, words := ParseWordTokens(strings.TrimSpace(cursor))
		for _, stamp := range stamps {
			out = append(out, model.LyricLine{TimeMS: stamp, Text: plain, Words: cloneWords(words)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TimeMS < out[j].TimeMS })
	return out, nil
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
	for i := range tokens {
		if i+1 < len(tokens) {
			tokens[i].EndMS = tokens[i+1].TimeMS
		} else {
			tokens[i].EndMS = tokens[i].TimeMS + 500
		}
	}
	return plain.String(), tokens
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
	minutes, err1 := strconv.ParseUint(minuteText, 10, 64)
	seconds, err2 := strconv.ParseUint(secondText, 10, 64)
	if err1 != nil || err2 != nil {
		return 0, false, nil
	}
	if seconds >= 60 {
		return 0, false, fmt.Errorf("invalid LRC seconds value %d in tag %s", seconds, tag)
	}
	var fractionMS uint64
	if hasFraction {
		frac, err := strconv.ParseUint(fractionText, 10, 64)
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

func HasWordTokens(lines []model.LyricLine) bool {
	for _, line := range lines {
		if len(line.Words) > 0 {
			return true
		}
	}
	return false
}

func looksLikeLYS(raw string) bool {
	for _, line := range strings.Split(raw, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return len(line) >= 3 && line[0] == '[' && unicode.IsDigit(rune(line[1])) && line[2] == ']'
		}
	}
	return false
}

func ParseAuto(raw string) ([]model.LyricLine, error) {
	trimmed := strings.TrimSpace(raw)
	if LooksLikeTTML(trimmed) {
		return ParseTTML(raw)
	}
	if looksLikeLYS(trimmed) {
		if lines, err := ParseLYS(raw); err == nil && len(lines) > 0 {
			return lines, nil
		}
	}
	return ParseLRC(raw)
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
	if source == model.LyricsSourceLRCAPITTML || source == model.LyricsSourceSidecarTTML || source == model.LyricsSourceManualTTML || strings.HasPrefix(string(source), "streaming:") && LooksLikeTTML(raw) {
		lines, err := ParseTTML(raw)
		return err == nil && len(lines) > 0
	}
	lines, err := ParseLRC(raw)
	return err == nil && len(lines) > 0
}

var (
	lysPropRE = regexp.MustCompile(`^\[(\d)\]`)
	lysWordRE = regexp.MustCompile(`(.*?)\((\d+),(\d+)\)`)
)

func ParseLYS(lys string) ([]model.LyricLine, error) {
	var lines []model.LyricLine
	for _, rawLine := range strings.Split(lys, "\n") {
		rawLine = strings.TrimSpace(rawLine)
		propMatch := lysPropRE.FindStringSubmatchIndex(rawLine)
		if rawLine == "" || propMatch == nil {
			continue
		}
		prop, _ := strconv.Atoi(rawLine[propMatch[2]:propMatch[3]])
		content := rawLine[propMatch[1]:]
		matches := lysWordRE.FindAllStringSubmatchIndex(content, -1)
		if len(matches) == 0 {
			continue
		}
		words := make([]model.LyricWord, 0, len(matches))
		for i, match := range matches {
			text := content[match[2]:match[3]]
			start, _ := strconv.ParseUint(content[match[4]:match[5]], 10, 64)
			duration, _ := strconv.ParseUint(content[match[6]:match[7]], 10, 64)
			if match[1] < len(content) && content[match[1]] == ')' {
				text += ")"
			}
			words = append(words, model.LyricWord{TimeMS: start, EndMS: start + duration, Text: strings.TrimSpace(text)})
			_ = i
		}
		line := model.LyricLine{TimeMS: words[0].TimeMS}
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
	}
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

func BuildPlainTextPageStartIndices(lineHeights []int, availableHeight, gap int) []int {
	if len(lineHeights) == 0 {
		return []int{0}
	}
	availableHeight, gap = max(availableHeight, 1), max(gap, 0)
	starts := []int{0}
	start, used := 0, 0
	for index, height := range lineHeights {
		height = max(height, 1)
		next := height
		if index != start {
			next = used + gap + height
		}
		if index != start && next > availableHeight {
			start = index
			starts = append(starts, index)
			used = height
		} else {
			used = next
		}
	}
	return starts
}

func PlainTextPageState(lineCount int, starts []int, pageIndex int) model.PlainTextPageState {
	if len(starts) == 0 {
		starts = []int{0}
	}
	pageIndex = min(max(pageIndex, 0), len(starts)-1)
	start, end := starts[pageIndex], lineCount
	if pageIndex+1 < len(starts) {
		end = starts[pageIndex+1]
	}
	visible := make([]int, 0, max(0, end-start))
	for i := start; i < end && i < lineCount; i++ {
		visible = append(visible, i)
	}
	active := start
	if len(visible) > 0 {
		active = visible[0]
	}
	return model.PlainTextPageState{PageIndex: pageIndex, PageCount: len(starts), PageStartIndices: append([]int(nil), starts...), VisibleLines: visible, ActiveLineIndex: active}
}
