package songlang

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/abadojack/whatlanggo"
)

const (
	// Shorter text gives the statistical detector too little to go on.
	minWholeLetters = 40
	minChunkLetters = 100
	// A language needs this share of the lyrics, so that a name or a loanword
	// does not count as one.
	minShare = 0.04
	// A few misjudged lines must not add a second language.
	minDetectedShare = 0.15
	// cjkWeight is how many Latin letters one Chinese, Japanese or Korean
	// character stands for.
	cjkWeight = 2
	// minHanLines is how many lines without kana show that a Japanese song also
	// has Chinese parts.
	minHanLines = 4
)

// labeled matches a line that names who made the song or who sings the line.
var labeled = regexp.MustCompile(`^([^:：]{1,24}?)\s*[:：]`)

var singers = []string{"男", "女", "合", "男女", "合唱"}

// withoutLabels drops credits and keeps the text after the name of a singer. A
// credit occurs once; other than the usual words, a singer's name repeats.
func withoutLabels(lines []string) []string {
	uses := map[string]int{}
	for _, line := range lines {
		if label := labeled.FindStringSubmatch(strings.TrimSpace(line)); label != nil {
			uses[label[1]]++
		}
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if label := labeled.FindStringSubmatch(line); label != nil {
			if uses[label[1]] < 2 && !slices.Contains(singers, label[1]) {
				continue
			}
			line = strings.TrimSpace(line[len(label[0]):])
		}
		out = append(out, line)
	}
	return out
}

const cantoneseOnly = "嘅咗喺唔佢哋嚟冇啲嗰咁睇嘢畀啱攰瞓諗谂乜嘥咩噉"

var scripts = []struct {
	table *unicode.RangeTable
	code  string
}{
	{unicode.Hangul, "ko"},
	{unicode.Thai, "th"},
	{unicode.Devanagari, "hi"},
	{unicode.Gujarati, "gu"},
	{unicode.Gurmukhi, "pa"},
	{unicode.Tamil, "ta"},
	{unicode.Telugu, "te"},
	{unicode.Kannada, "kn"},
	{unicode.Oriya, "or"},
	{unicode.Arabic, "ar"},
	{unicode.Hebrew, "he"},
	{unicode.Greek, "el"},
}

var latin = whatlanggo.Options{Whitelist: map[whatlanggo.Lang]bool{
	whatlanggo.Eng: true, whatlanggo.Spa: true, whatlanggo.Por: true, whatlanggo.Fra: true, whatlanggo.Deu: true, whatlanggo.Ita: true,
	whatlanggo.Nld: true, whatlanggo.Pol: true, whatlanggo.Tur: true, whatlanggo.Vie: true, whatlanggo.Ind: true, whatlanggo.Swe: true,
	whatlanggo.Dan: true, whatlanggo.Nob: true, whatlanggo.Fin: true, whatlanggo.Ces: true, whatlanggo.Hun: true, whatlanggo.Ron: true, whatlanggo.Tgl: true,
}}

var cyrillic = whatlanggo.Options{Whitelist: map[whatlanggo.Lang]bool{
	whatlanggo.Rus: true, whatlanggo.Ukr: true, whatlanggo.Bul: true, whatlanggo.Srp: true, whatlanggo.Bel: true, whatlanggo.Mkd: true,
}}

var englishWords = strings.Fields("the you my your we and it's i'm don't love baby of know want let get what with never")

// FromLyrics returns the languages of the lines, the most used first. It cannot
// tell Cantonese from Mandarin when the words are written as standard Chinese.
func FromLyrics(lines []string) []string {
	letters := map[string]int{}
	total, kana, cantonese := 0, false, false
	var hanLines []int
	seen := map[string]bool{}
	var latinLines, cyrillicLines []string
	for _, line := range withoutLabels(lines) {
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		han, kanaHere, latinHere, cyrillicHere := 0, 0, 0, 0
		for _, r := range line {
			switch {
			case !unicode.IsLetter(r):
				continue
			case unicode.Is(unicode.Han, r):
				han += cjkWeight
				total += cjkWeight - 1
				cantonese = cantonese || strings.ContainsRune(cantoneseOnly, r)
			case unicode.In(r, unicode.Hiragana, unicode.Katakana):
				kanaHere += cjkWeight
				total += cjkWeight - 1
			case unicode.Is(unicode.Latin, r):
				latinHere++
			case unicode.Is(unicode.Cyrillic, r):
				cyrillicHere++
			default:
				for _, script := range scripts {
					if unicode.Is(script.table, r) {
						weight := 1
						if script.code == "ko" {
							weight = cjkWeight
						}
						letters[script.code] += weight
						total += weight - 1
						break
					}
				}
			}
			total++
		}
		if kanaHere > 0 {
			kana = true
			letters["ja"] += kanaHere + han
		} else if han > 0 {
			hanLines = append(hanLines, han)
		}
		if latinHere > 0 {
			latinLines = append(latinLines, onlyScript(line, unicode.Latin))
		}
		if cyrillicHere > 0 {
			cyrillicLines = append(cyrillicLines, onlyScript(line, unicode.Cyrillic))
		}
	}
	chinese := "zh"
	if cantonese {
		chinese = "yue"
	}
	long := 0
	for _, han := range hanLines {
		if han >= 5*cjkWeight {
			long++
		}
	}
	if kana && long < minHanLines {
		chinese = "ja"
	}
	for _, han := range hanLines {
		letters[chinese] += han
	}
	if !addDetected(letters, latinLines, latin) {
		letters["en"] = englishLetters(latinLines)
	}
	addDetected(letters, cyrillicLines, cyrillic)

	var out []string
	for c, n := range letters {
		if n > cjkWeight && float64(n) >= minShare*float64(total) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		if letters[a] != letters[b] {
			return letters[b] - letters[a]
		}
		return strings.Compare(a, b)
	})
	return out
}

func onlyScript(line string, table *unicode.RangeTable) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.Is(table, r) || unicode.IsMark(r) || r == '\'' || r == '’' {
			return r
		}
		return ' '
	}, line)), " ")
}

func letterCount(text string) (n int) {
	for _, r := range text {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// similar groups the languages that the detector mistakes for each other in a
// few lines. The song as a whole decides between them.
var similar = [][]string{{"es", "pt", "it", "ro"}, {"nb", "da", "sv"}, {"id", "tl"}, {"ru", "uk", "be", "bg", "sr", "mk"}, {"cs", "pl"}}

func alike(a, b string) bool {
	return a == b || slices.ContainsFunc(similar, func(group []string) bool { return slices.Contains(group, a) && slices.Contains(group, b) })
}

// addDetected judges the lines in groups, so that a verse in another language
// is not lost in the average of the song. It reports whether it found any.
func addDetected(letters map[string]int, lines []string, options whatlanggo.Options) bool {
	size := letterCount(strings.Join(lines, " "))
	if size < minWholeLetters {
		return false
	}
	whole := whatlanggo.DetectWithOptions(strings.Join(lines, "\n"), options)
	main := whole.Lang.Iso6391()
	found := map[string]int{}
	var chunk []string
	chunkSize, judged := 0, 0
	for _, line := range lines {
		chunk, chunkSize = append(chunk, line), chunkSize+letterCount(line)
		if chunkSize < minChunkLetters {
			continue
		}
		if info := whatlanggo.DetectWithOptions(strings.Join(chunk, "\n"), options); info.IsReliable() {
			c := info.Lang.Iso6391()
			if alike(c, main) {
				c = main
			}
			found[c] += chunkSize
			judged += chunkSize
		}
		chunk, chunkSize = nil, 0
	}
	if len(found) == 0 && whole.IsReliable() {
		found[main], judged = size, size
	}
	for c, n := range found {
		if float64(n) >= minDetectedShare*float64(judged) {
			for _, c := range Parse(c) {
				letters[c] += size * n / judged
			}
		}
	}
	return len(found) > 0
}

// englishLetters finds the short English parts common in Asian songs.
func englishLetters(lines []string) int {
	found, letters := map[string]bool{}, 0
	for _, line := range lines {
		here := false
		for _, word := range strings.Fields(strings.ToLower(strings.ReplaceAll(line, "’", "'"))) {
			if slices.Contains(englishWords, word) {
				found[word], here = true, true
			}
		}
		if here {
			letters += letterCount(line)
		}
	}
	if len(found) < 3 {
		return 0
	}
	return letters
}
