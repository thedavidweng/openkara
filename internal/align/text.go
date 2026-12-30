package align

import (
	_ "embed"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// The syllable dictionaries and the phone numbers come from TIFA (MIT).
var (
	//go:embed dict/zh.txt
	mandarinSyllables string
	//go:embed dict/yue.txt
	cantoneseSyllables string
	//go:embed dict/phones.txt
	phoneNumbers string
)

// latinLabels are the classes of the ultrastar model, by index.
const latinLabels = "\x00|'abcdefghijklmnopqrstuvwxyzäöüß"

// unit is a part of a line that lights up as one: a Chinese character with the
// punctuation around it, or a word.
type unit struct {
	text   string
	tokens []int
}

func isHan(r rune) bool { return unicode.Is(unicode.Han, r) }

func isWordRune(r rune) bool {
	return !isHan(r) && (unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r) || r == '\'' || r == '’')
}

// splitUnits cuts a line so that the units together are the line again.
func splitUnits(line string) []unit {
	var units []unit
	start, sung, inWord, spaced := 0, false, false, false
	runes := []rune(line)
	cut := func(at int) {
		if at > start {
			units = append(units, unit{text: string(runes[start:at])})
		}
		start, sung, inWord, spaced = at, false, false, false
	}
	for i, r := range runes {
		switch {
		case isHan(r):
			if sung {
				cut(i)
			}
			sung = true
		case isWordRune(r):
			if sung && (!inWord || spaced) {
				cut(i)
			}
			sung, inWord = true, true
		case unicode.IsSpace(r):
			spaced = spaced || sung
		case spaced && slices.Contains([]rune("([{（「『“\"-"), r):
			cut(i)
		}
	}
	cut(len(runes))
	return units
}

func latinTokens(word string) []int {
	var tokens []int
	add := func(r rune) bool {
		at := slices.Index([]rune(latinLabels), r)
		if at >= 2 {
			tokens = append(tokens, at)
		}
		return at >= 2
	}
	for _, r := range norm.NFC.String(strings.ToLower(strings.ReplaceAll(word, "’", "'"))) {
		if add(r) {
			continue
		}
		for _, base := range norm.NFD.String(string(r)) {
			add(base)
		}
	}
	if !slices.ContainsFunc(tokens, func(t int) bool { return t > 2 }) {
		return nil
	}
	return tokens
}

type dialect struct {
	romanizer string
	phones    map[string][]int
}

func loadDialect(romanizer, prefix, syllables string) dialect {
	numbers := map[string]int{}
	for line := range strings.Lines(phoneNumbers) {
		name, number, _ := strings.Cut(strings.TrimSpace(line), "\t")
		numbers[name], _ = strconv.Atoi(number)
	}
	d := dialect{romanizer: romanizer, phones: map[string][]int{}}
	for line := range strings.Lines(syllables) {
		syllable, phones, _ := strings.Cut(strings.TrimSpace(line), "\t")
		for _, phone := range strings.Fields(phones) {
			d.phones[syllable] = append(d.phones[syllable], numbers[prefix+phone])
		}
	}
	return d
}

// syllable removes the tone, which the models do not use: "lǜ" is "lv" and
// "ngo5" is "ngo".
func syllable(romanized string) string {
	var out strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(romanized)) {
		switch {
		case r == '\u0308':
			text := out.String()
			out.Reset()
			out.WriteString(strings.TrimSuffix(text, "u") + "v")
		case r >= 'a' && r <= 'z':
			out.WriteRune(r)
		}
	}
	return out.String()
}

// Romanizer reads the characters of a line. It is romanize.Engine.
type Romanizer interface {
	RomanizeLines(lines []string, romanizer string) ([]string, error)
}

func (d dialect) setPhones(engine Romanizer, lines [][]unit) error {
	han := make([]string, len(lines))
	for i, units := range lines {
		for _, u := range units {
			if at := strings.IndexFunc(u.text, isHan); at >= 0 {
				han[i] += string([]rune(u.text[at:])[:1])
			}
		}
	}
	romanized, err := engine.RomanizeLines(han, d.romanizer)
	if err != nil {
		return err
	}
	for i, units := range lines {
		if i >= len(romanized) {
			break
		}
		syllables := strings.Fields(romanized[i])
		if len(syllables) != len([]rune(han[i])) {
			continue
		}
		next := 0
		for j, u := range units {
			if strings.ContainsFunc(u.text, isHan) {
				units[j].tokens = d.phones[syllable(syllables[next])]
				next++
			}
		}
	}
	return nil
}
