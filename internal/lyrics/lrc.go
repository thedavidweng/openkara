package lyrics

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/thedavidweng/openkara/internal/model"
)

type LRCMetadata struct {
	Artist   string
	Title    string
	Album    string
	OffsetMS *int64
}

func ParseLRCMetadata(lrc string) LRCMetadata {
	var meta LRCMetadata
	for _, line := range strings.Split(lrc, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.HasPrefix(line, "[") {
			continue
		}
		stripped := line[1:]
		close := findTagClose(stripped)
		if close < 0 {
			continue
		}
		tag := stripped[:close]
		if value, ok := strings.CutPrefix(tag, "ar:"); ok {
			meta.Artist = strings.TrimSpace(value)
		} else if value, ok := strings.CutPrefix(tag, "ti:"); ok {
			meta.Title = strings.TrimSpace(value)
		} else if value, ok := strings.CutPrefix(tag, "al:"); ok {
			meta.Album = strings.TrimSpace(value)
		} else if value, ok := strings.CutPrefix(tag, "offset:"); ok {
			if offset, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil {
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
		rawLine = strings.TrimSuffix(rawLine, "\r")
		cursor := rawLine
		var timestamps []uint64
		for strings.HasPrefix(cursor, "[") {
			stripped := cursor[1:]
			closing := strings.IndexByte(stripped, ']')
			if closing < 0 {
				return nil, fmt.Errorf("missing closing ] in LRC line: %s", rawLine)
			}
			tag := stripped[:closing]
			timestamp, ok, err := parseTimestampTag(tag)
			if err != nil {
				return nil, err
			}
			if !ok {
				timestamps = nil
				break
			}
			timestamps = append(timestamps, timestamp)
			cursor = stripped[closing+1:]
		}
		if len(timestamps) == 0 {
			continue
		}
		trimmed := strings.TrimSpace(cursor)
		plain, words := ParseWordTokens(trimmed)
		for _, timestamp := range timestamps {
			out = append(out, model.LyricLine{
				TimeMS: timestamp,
				Text:   plain,
				Words:  cloneWords(words),
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TimeMS < out[j].TimeMS })
	return out, nil
}

func cloneWords(words []model.LyricWord) []model.LyricWord {
	if len(words) == 0 {
		return nil
	}
	out := make([]model.LyricWord, len(words))
	copy(out, words)
	return out
}

func ParseWordTokens(text string) (string, []model.LyricWord) {
	if !strings.Contains(text, "<") {
		return text, nil
	}
	var tokens []model.LyricWord
	var plain strings.Builder
	remaining := text
	for len(remaining) > 0 {
		if strings.HasPrefix(remaining, "<") {
			stripped := remaining[1:]
			close := strings.IndexByte(stripped, '>')
			if close < 0 {
				plain.WriteByte('<')
				remaining = stripped
				continue
			}
			tag := stripped[:close]
			timeMS, ok, err := parseTimestampTag(tag)
			if err != nil || !ok {
				plain.WriteByte('<')
				remaining = stripped
				continue
			}
			rest := stripped[close+1:]
			wordEnd := strings.IndexByte(rest, '<')
			if wordEnd < 0 {
				wordEnd = len(rest)
			}
			wordText := rest[:wordEnd]
			plain.WriteString(wordText)
			tokens = append(tokens, model.LyricWord{TimeMS: timeMS, EndMS: timeMS, Text: wordText})
			remaining = rest[wordEnd:]
			continue
		}
		next := strings.IndexByte(remaining, '<')
		if next < 0 {
			next = len(remaining)
		}
		plain.WriteString(remaining[:next])
		remaining = remaining[next:]
	}
	if len(tokens) == 0 {
		return text, nil
	}
	for i := range tokens {
		if tokens[i].EndMS == tokens[i].TimeMS {
			if i+1 < len(tokens) {
				tokens[i].EndMS = tokens[i+1].TimeMS
			} else {
				tokens[i].EndMS = tokens[i].TimeMS + 500
			}
		}
	}
	return plain.String(), tokens
}

func parseTimestampTag(tag string) (uint64, bool, error) {
	minutesText, remainder, ok := strings.Cut(tag, ":")
	if !ok {
		return 0, false, nil
	}
	var secondsText, fractionText string
	hasFraction := false
	if s, f, ok := strings.Cut(remainder, "."); ok {
		secondsText, fractionText, hasFraction = s, f, true
	} else if s, f, ok := strings.Cut(remainder, ":"); ok {
		secondsText, fractionText, hasFraction = s, f, true
	} else {
		secondsText = remainder
	}
	minutes, err := strconv.ParseUint(minutesText, 10, 64)
	if err != nil {
		return 0, false, nil
	}
	seconds, err := strconv.ParseUint(secondsText, 10, 64)
	if err != nil {
		return 0, false, nil
	}
	if seconds >= 60 {
		return 0, false, fmt.Errorf("invalid LRC seconds value %d in tag %s", seconds, tag)
	}
	var fractionMS uint64
	if hasFraction {
		frac, err := strconv.ParseUint(fractionText, 10, 64)
		if err != nil {
			return 0, false, nil
		}
		switch len(fractionText) {
		case 1:
			fractionMS = frac * 100
		case 2:
			fractionMS = frac * 10
		case 3:
			fractionMS = frac
		default:
			return 0, false, nil
		}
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
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		return len(line) >= 3 && line[0] == '[' && unicode.IsDigit(rune(line[1])) && line[2] == ']'
	}
	return false
}

func ParseAuto(raw string) ([]model.LyricLine, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "<?xml") || strings.HasPrefix(trimmed, "<tt") {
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
	switch source {
	case model.LyricsSourceAMLL:
		lines, err := ParseTTML(raw)
		return err == nil && HasWordTokens(lines)
	case model.LyricsSourceLRCAPITTML, model.LyricsSourceSidecarTTML, model.LyricsSourceManualTTML:
		lines, err := ParseTTML(raw)
		return err == nil && len(lines) > 0
	default:
		if strings.HasPrefix(string(source), "streaming:") && LooksLikeTTML(raw) {
			lines, err := ParseTTML(raw)
			return err == nil && len(lines) > 0
		}
		lines, err := ParseLRC(raw)
		return err == nil && len(lines) > 0
	}
}
