// Package songlang names the languages a song is sung in with BCP 47 base
// codes, such as "zh" (Mandarin), "yue", or "en".
package songlang

import (
	"slices"
	"strings"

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
	base, _, _ := strings.Cut(field, "-")
	if known, ok := names[base]; ok {
		return known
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

// Romanizer returns the romanizer to use for every line, or "" to let each
// line decide: a song in two scripts needs two romanizers.
func Romanizer(codes []string) string {
	found := ""
	for _, c := range codes {
		if id := romanizers[c]; id != "" && id != found {
			if found != "" {
				return ""
			}
			found = id
		}
	}
	return found
}
