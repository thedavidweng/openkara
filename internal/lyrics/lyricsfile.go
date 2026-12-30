package lyrics

import (
	"fmt"
	"sort"

	"go.yaml.in/yaml/v3"
)

type lyricsfileDocument struct {
	Lines []lyricsfileLine `yaml:"lines"`
}

type lyricsfileLine struct {
	Text    string           `yaml:"text"`
	StartMS *int64           `yaml:"start_ms"`
	EndMS   *int64           `yaml:"end_ms"`
	Words   []lyricsfileWord `yaml:"words"`
}

type lyricsfileWord struct {
	Text    string `yaml:"text"`
	StartMS *int64 `yaml:"start_ms"`
	EndMS   *int64 `yaml:"end_ms"`
}

func optionalLyricsfileMS(value *int64, what string) (uint64, error) {
	if value == nil {
		return 0, nil
	}
	if *value < 0 {
		return 0, fmt.Errorf("lyricsfile %s is negative", what)
	}
	return uint64(*value), nil
}

func requiredLyricsfileMS(value *int64, what string) (uint64, error) {
	if value == nil {
		return 0, fmt.Errorf("lyricsfile %s is missing", what)
	}
	return optionalLyricsfileMS(value, what)
}

func lyricsfileLineEndAnchor(line timedLine) uint64 {
	if len(line.Words) > 0 {
		return line.Words[len(line.Words)-1].StartMS
	}
	return line.StartMS
}

func fillLyricsfileLineEnds(lines []timedLine) {
	for i := range lines {
		if lines[i].EndMS != 0 {
			continue
		}
		anchor := lyricsfileLineEndAnchor(lines[i])
		if i+1 < len(lines) {
			lines[i].EndMS = min(lines[i+1].StartMS, anchor+10_000)
		} else {
			lines[i].EndMS = anchor + 2_000
		}
	}
}

// lyricsfileToTTML returns "" when the file has no word timing.
func lyricsfileToTTML(raw string) (string, error) {
	var doc lyricsfileDocument
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return "", fmt.Errorf("failed to parse lyricsfile YAML: %w", err)
	}
	hasWords := false
	for _, line := range doc.Lines {
		// Some contributors time each line as a single word.
		hasWords = hasWords || len(line.Words) > 1
	}
	if !hasWords {
		return "", nil
	}

	lines := make([]timedLine, 0, len(doc.Lines))
	for lineIndex, source := range doc.Lines {
		if len(source.Words) == 0 && source.StartMS == nil {
			continue
		}
		what := fmt.Sprintf("line %d start_ms", lineIndex)
		start, err := requiredLyricsfileMS(source.StartMS, what)
		if err != nil {
			return "", err
		}
		end, err := optionalLyricsfileMS(source.EndMS, fmt.Sprintf("line %d end_ms", lineIndex))
		if err != nil {
			return "", err
		}
		line := timedLine{StartMS: start, EndMS: end, Text: source.Text}
		for wordIndex, sourceWord := range source.Words {
			wordWhat := fmt.Sprintf("line %d word %d start_ms", lineIndex, wordIndex)
			wordStart, err := requiredLyricsfileMS(sourceWord.StartMS, wordWhat)
			if err != nil {
				return "", err
			}
			wordEnd, err := optionalLyricsfileMS(sourceWord.EndMS, fmt.Sprintf("line %d word %d end_ms", lineIndex, wordIndex))
			if err != nil {
				return "", err
			}
			line.Words = append(line.Words, timedWord{StartMS: wordStart, EndMS: wordEnd, Text: sourceWord.Text})
		}
		lines = append(lines, line)
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].StartMS < lines[j].StartMS })
	fillLyricsfileLineEnds(lines)
	return encodeTimedTTML(lines), nil
}
