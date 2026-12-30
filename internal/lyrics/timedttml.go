package lyrics

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type timedWord struct {
	StartMS, EndMS uint64
	Text           string
}

type timedLine struct {
	StartMS, EndMS uint64
	Text           string
	Words          []timedWord
}

var timedTTMLEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&#34;",
	"'", "&#39;",
)

func formatTimedTTMLTimestamp(ms uint64) string {
	hours := ms / 3_600_000
	ms %= 3_600_000
	minutes := ms / 60_000
	ms %= 60_000
	seconds := ms / 1_000
	return fmt.Sprintf("%02d:%02d:%02d.%03d", hours, minutes, seconds, ms%1_000)
}

func splitTimedWordSpace(text string) (leading, core, trailing string) {
	start := 0
	for start < len(text) {
		r, size := utf8.DecodeRuneInString(text[start:])
		if !unicode.IsSpace(r) {
			break
		}
		start += size
	}
	end := len(text)
	for end > start {
		r, size := utf8.DecodeLastRuneInString(text[:end])
		if !unicode.IsSpace(r) {
			break
		}
		end -= size
	}
	return text[:start], text[start:end], text[end:]
}

func timedWordEnds(line timedLine) []uint64 {
	ends := make([]uint64, len(line.Words))
	for i, word := range line.Words {
		end := word.EndMS
		if end == 0 {
			if i+1 < len(line.Words) {
				end = line.Words[i+1].StartMS
			} else {
				end = line.EndMS
			}
		}
		ends[i] = max(end, word.StartMS)
	}
	return ends
}

func blankTimedLine(line timedLine) bool {
	if strings.TrimSpace(line.Text) != "" {
		return false
	}
	for _, word := range line.Words {
		if strings.TrimSpace(word.Text) != "" {
			return false
		}
	}
	return true
}

func alignedTimedWordPositions(text string, words []timedWord) ([]int, bool) {
	positions := make([]int, len(words))
	cursor := 0
	for i, word := range words {
		if word.Text == "" {
			positions[i] = cursor
			continue
		}
		at := strings.Index(text[cursor:], word.Text)
		if at < 0 {
			return nil, false
		}
		positions[i] = cursor + at
		cursor = positions[i] + len(word.Text)
	}
	return positions, true
}

func writeTimedWord(out *strings.Builder, word timedWord, end uint64) {
	leading, core, trailing := splitTimedWordSpace(word.Text)
	out.WriteString(timedTTMLEscaper.Replace(leading))
	if core != "" {
		out.WriteString(`<span begin="`)
		out.WriteString(formatTimedTTMLTimestamp(word.StartMS))
		out.WriteString(`" end="`)
		out.WriteString(formatTimedTTMLTimestamp(end))
		out.WriteString(`">`)
		out.WriteString(timedTTMLEscaper.Replace(core))
		out.WriteString(`</span>`)
	}
	out.WriteString(timedTTMLEscaper.Replace(trailing))
}

func writeTimedWordLine(out *strings.Builder, line timedLine) {
	ends := timedWordEnds(line)
	text := line.Text
	positions, aligned := alignedTimedWordPositions(text, line.Words)
	if text == "" || !aligned {
		for i, word := range line.Words {
			writeTimedWord(out, word, ends[i])
		}
		return
	}
	cursor := 0
	for i, word := range line.Words {
		out.WriteString(timedTTMLEscaper.Replace(text[cursor:positions[i]]))
		writeTimedWord(out, word, ends[i])
		cursor = positions[i] + len(word.Text)
	}
	out.WriteString(timedTTMLEscaper.Replace(text[cursor:]))
}

func encodeTimedTTML(lines []timedLine) string {
	var out strings.Builder
	out.WriteString(`<tt xmlns="http://www.w3.org/ns/ttml"><body><div>`)
	for _, line := range lines {
		if blankTimedLine(line) {
			continue
		}
		out.WriteString(`<p begin="`)
		out.WriteString(formatTimedTTMLTimestamp(line.StartMS))
		out.WriteByte('"')
		if line.EndMS != 0 {
			out.WriteString(` end="`)
			out.WriteString(formatTimedTTMLTimestamp(line.EndMS))
			out.WriteByte('"')
		}
		out.WriteByte('>')
		if len(line.Words) == 0 {
			out.WriteString(timedTTMLEscaper.Replace(line.Text))
		} else {
			writeTimedWordLine(&out, line)
		}
		out.WriteString(`</p>`)
	}
	out.WriteString(`</div></body></tt>`)
	return out.String()
}
