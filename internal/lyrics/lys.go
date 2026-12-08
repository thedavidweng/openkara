package lyrics

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

var (
	lysPropRE = regexp.MustCompile(`^\[(\d)\]`)
	lysWordRE = regexp.MustCompile(`(.*?)\((\d+),(\d+)\)`)
)

func ParseLYS(lys string) ([]model.LyricLine, error) {
	var lines []model.LyricLine
	for _, rawLine := range strings.Split(lys, "\n") {
		rawLine = strings.TrimSpace(rawLine)
		if rawLine == "" {
			continue
		}
		propMatch := lysPropRE.FindStringSubmatchIndex(rawLine)
		if propMatch == nil {
			continue
		}
		prop, _ := strconv.Atoi(rawLine[propMatch[2]:propMatch[3]])
		content := rawLine[propMatch[1]:]
		matches := lysWordRE.FindAllStringSubmatchIndex(content, -1)
		if len(matches) == 0 {
			continue
		}
		type rawToken struct {
			text     string
			startMS  uint64
			duration uint64
		}
		rawTokens := make([]rawToken, 0, len(matches))
		searchStart := 0
		for _, match := range matches {
			text := content[match[2]:match[3]]
			start, _ := strconv.ParseUint(content[match[4]:match[5]], 10, 64)
			duration, _ := strconv.ParseUint(content[match[6]:match[7]], 10, 64)
			searchStart = match[1]
			if searchStart < len(content) && content[searchStart] == ')' {
				text += ")"
			}
			rawTokens = append(rawTokens, rawToken{text, start, duration})
		}
		timeMS := rawTokens[0].startMS
		for _, token := range rawTokens[1:] {
			if token.startMS < timeMS {
				timeMS = token.startMS
			}
		}
		isBG := prop >= 6 || (prop == 0 && strings.HasPrefix(rawTokens[0].text, "(") && strings.HasSuffix(rawTokens[len(rawTokens)-1].text, ")"))
		line := model.LyricLine{TimeMS: timeMS}
		if isBG {
			for _, token := range rawTokens {
				text := strings.TrimSpace(token.text)
				text = strings.TrimPrefix(text, "(")
				text = strings.TrimSuffix(text, ")")
				line.BgWords = append(line.BgWords, model.LyricWord{TimeMS: token.startMS, EndMS: token.startMS + token.duration, Text: strings.TrimSpace(text)})
			}
			line.Text = lysDisplayText(line.BgWords)
		} else {
			for _, token := range rawTokens {
				line.Words = append(line.Words, model.LyricWord{TimeMS: token.startMS, EndMS: token.startMS + token.duration, Text: strings.TrimSpace(token.text)})
			}
			line.Text = lysDisplayText(line.Words)
		}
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
		if (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3040 && r <= 0x30FF) || (r >= 0xAC00 && r <= 0xD7A3) {
			return true
		}
	}
	return false
}
