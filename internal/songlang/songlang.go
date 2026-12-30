// Package songlang names the languages a song is sung in with BCP 47 base
// codes, such as "zh" (Mandarin), "yue", or "en".
package songlang

import (
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/language"
)

// Common lists the languages offered for a manual choice.
var Common = []string{
	"zh", "yue", "nan", "ja", "ko", "en", "es", "pt", "fr", "de", "it", "nl", "pl", "ru", "uk", "tr", "vi", "th", "id", "hi", "pa", "gu", "ta", "te", "kn", "or", "ar",
}

// names holds what tags use besides codes: names, ISO 639-2/B codes, and the
// identifiers OpenKara stored before it used codes.
var names = map[string]string{
	"chi": "zh", "cmn": "zh", "chinese": "zh", "mandarin": "zh", "国语": "zh", "國語": "zh", "普通话": "zh", "普通話": "zh", "中文": "zh", "华语": "zh", "華語": "zh",
	"cantonese": "yue", "粤语": "yue", "粵語": "yue", "zh-yue": "yue", "zh-cantonese": "yue",
	"hokkien": "nan", "taiwanese": "nan", "闽南语": "nan", "閩南語": "nan", "台语": "nan", "台語": "nan", "zh-min-nan": "nan",
	"japanese": "ja", "jp": "ja", "日语": "ja", "日語": "ja", "日本語": "ja", "korean": "ko", "kr": "ko", "韩语": "ko", "韓語": "ko", "한국어": "ko",
	"english": "en", "英语": "en", "英語": "en", "spanish": "es", "西班牙语": "es", "portuguese": "pt", "葡萄牙语": "pt",
	"french": "fr", "fre": "fr", "法语": "fr", "german": "de", "ger": "de", "德语": "de", "italian": "it", "意大利语": "it",
	"dutch": "nl", "dut": "nl", "polish": "pl", "russian": "ru", "俄语": "ru", "ukrainian": "uk", "turkish": "tr",
	"vietnamese": "vi", "越南语": "vi", "thai": "th", "泰语": "th", "indonesian": "id", "hindi": "hi", "arabic": "ar",
	"cze": "cs", "gre": "el", "rum": "ro", "per": "fa", "may": "ms", "slo": "sk", "ice": "is", "tl": "fil",
	"gujarati": "gu", "gurmukhi": "pa", "telugu": "te", "kannada": "kn", "odia": "or", "tamil": "ta",
	// The old choice named a script. Its most common language stands for it.
	"cyrillic": "ru", "devanagari": "hi",
}

// notLanguages are codes for no, several, or an unknown language.
var notLanguages = []string{"und", "mul", "zxx", "mis"}

// Parse reads a language tag. One value can hold several languages, in a
// separated list or as the joined three-letter codes of ID3v2.3.
func Parse(value string) []string {
	var out []string
	for _, field := range strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune(",;/|&+、\x00\n", r) }) {
		field = strings.ToLower(strings.TrimSpace(field))
		codes := []string{code(field)}
		if codes[0] == "" && len(field) > 3 && len(field)%3 == 0 {
			codes = codes[:0]
			for i := 0; i < len(field); i += 3 {
				codes = append(codes, code(field[i:i+3]))
			}
			if slices.Contains(codes, "") {
				continue
			}
		}
		for _, c := range codes {
			if c != "" && !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	return out
}

func code(field string) string {
	field = strings.ReplaceAll(field, "_", "-")
	if known, ok := names[field]; ok {
		return known
	}
	base := field
	for i := strings.LastIndex(base, "-"); i >= 0; i = strings.LastIndex(base, "-") {
		base = base[:i]
		if known, ok := names[base]; ok {
			return known
		}
	}
	parsed, err := language.ParseBase(base)
	if err != nil || slices.Contains(notLanguages, parsed.String()) {
		return ""
	}
	if known, ok := names[parsed.String()]; ok {
		return known
	}
	return parsed.String()
}

// Merge combines what the sources of evidence say, the most trusted first.
// Cantonese lyrics are mostly written as standard Chinese, so "zh" beside
// "yue" only repeats the same language with less detail.
func Merge(evidence ...[]string) []string {
	var out []string
	for _, codes := range evidence {
		for _, c := range codes {
			if !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	if slices.Contains(out, "yue") || slices.Contains(out, "nan") {
		out = slices.DeleteFunc(out, func(c string) bool { return c == "zh" })
	}
	return out
}

var romanizers = map[string]string{
	"zh": "mandarin", "yue": "cantonese", "ja": "japanese", "ko": "korean", "th": "thai",
	"ru": "cyrillic", "uk": "cyrillic", "be": "cyrillic", "bg": "cyrillic", "sr": "cyrillic", "mk": "cyrillic",
	"hi": "devanagari", "mr": "devanagari", "ne": "devanagari",
	"gu": "gujarati", "pa": "gurmukhi", "te": "telugu", "kn": "kannada", "or": "odia", "ta": "tamil",
}

// Romanizer returns the romanizer for a song in one script, or "" when it
// needs none or more than one.
func Romanizer(codes []string) string {
	if ids := romanizersOf(codes); len(ids) == 1 {
		return ids[0]
	}
	return ""
}

func romanizersOf(codes []string) []string {
	var ids []string
	for _, c := range codes {
		if id := romanizers[c]; id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// Engine romanizes lines that are all in the script of one romanizer.
type Engine interface {
	RomanizeLines(lines []string, romanizer string) ([]string, error)
}

// Romanize romanizes the lyrics of a song in the given languages. The engine
// uses one romanizer for a whole call, so a song that needs several is split.
func Romanize(engine Engine, lines, codes []string) ([]string, error) {
	ids := romanizersOf(codes)
	if len(ids) < 2 {
		return engine.RomanizeLines(lines, Romanizer(codes))
	}
	out := slices.Clone(lines)
	groups := map[string][]int{}
	for i, line := range lines {
		if id := lineRomanizer(line, ids); id != "" {
			groups[id] = append(groups[id], i)
		}
	}
	for id, at := range groups {
		texts := make([]string, len(at))
		for i, line := range at {
			texts[i] = lines[line]
		}
		romanized, err := engine.RomanizeLines(texts, id)
		if err != nil {
			return nil, err
		}
		for i, line := range at {
			if i < len(romanized) {
				out[line] = romanized[i]
			}
		}
	}
	return out, nil
}

func lineRomanizer(line string, ids []string) string {
	han := false
	for _, r := range line {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			return "japanese"
		case unicode.Is(unicode.Cyrillic, r):
			return "cyrillic"
		case unicode.Is(unicode.Han, r):
			han = true
		default:
			for _, script := range scripts {
				if unicode.Is(script.table, r) {
					return romanizers[script.code]
				}
			}
		}
	}
	if han {
		// Chinese and Japanese share these characters; the main language wins.
		for _, id := range ids {
			if id == "mandarin" || id == "cantonese" || id == "japanese" {
				return id
			}
		}
	}
	return ""
}
