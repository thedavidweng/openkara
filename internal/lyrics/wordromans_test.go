package lyrics

import (
	"reflect"
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func roman(text string) *string { return &text }

func TestResolveWordRomansUsesSuppliedWordRoman(t *testing.T) {
	got := ResolveWordRomans([]model.LyricWord{
		{Text: "君", TimeMS: 0, EndMS: 500, Roman: roman("kimi")},
		{Text: "の", TimeMS: 500, EndMS: 800},
	}, "ignored line")
	want := []*string{roman("kimi"), nil}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", romanPtrs(got), romanPtrs(want))
	}
}

func romanPtrs(in []*string) []string {
	out := make([]string, len(in))
	for i, v := range in {
		if v != nil {
			out[i] = *v
		}
	}
	return out
}

func TestResolveWordRomansPairsSpacedLineRoman(t *testing.T) {
	got := ResolveWordRomans([]model.LyricWord{
		{Text: "忘", TimeMS: 0, EndMS: 200},
		{Text: "れ", TimeMS: 200, EndMS: 400},
	}, "wa re")
	want := []*string{roman("wa"), roman("re")}
	if !reflect.DeepEqual(romanPtrs(got), romanPtrs(want)) {
		t.Fatalf("got %v want %v", romanPtrs(got), romanPtrs(want))
	}
}

func TestResolveWordRomansPacksLeftoverMora(t *testing.T) {
	got := ResolveWordRomans([]model.LyricWord{
		{Text: "忘れられない人", TimeMS: 0, EndMS: 2000},
	}, "wasurerarenai hito")
	if len(got) != 1 || got[0] == nil || *got[0] != "wasurerarenai hito" {
		t.Fatalf("got %v", romanPtrs(got))
	}
}

func TestResolveWordRomansPacksPinyin(t *testing.T) {
	got := ResolveWordRomans([]model.LyricWord{
		{Text: "你好", TimeMS: 0, EndMS: 400},
		{Text: "世界", TimeMS: 400, EndMS: 800},
	}, "ni hao shi jie")
	want := []string{"ni hao", "shi jie"}
	if !reflect.DeepEqual(romanPtrs(got), want) {
		t.Fatalf("got %v want %v", romanPtrs(got), want)
	}
}

func TestResolveWordRomansAlignsMixedLatinAndCJKRegardlessOfDuration(t *testing.T) {
	got := ResolveWordRomans([]model.LyricWord{
		{Text: "I", TimeMS: 0, EndMS: 1000},
		{Text: "love", TimeMS: 1000, EndMS: 1500},
		{Text: "你好", TimeMS: 1500, EndMS: 2000},
	}, "I love ni hao")
	want := []string{"I", "love", "ni hao"}
	if !reflect.DeepEqual(romanPtrs(got), want) {
		t.Fatalf("got %v want %v", romanPtrs(got), want)
	}

	gotJP := ResolveWordRomans([]model.LyricWord{
		{Text: "I", TimeMS: 0, EndMS: 1000},
		{Text: "love", TimeMS: 1000, EndMS: 1500},
		{Text: "東京", TimeMS: 1500, EndMS: 2000},
		{Text: "の", TimeMS: 2000, EndMS: 2200},
	}, "I love to kyo no")
	wantJP := []string{"I", "love", "to kyo", "no"}
	if !reflect.DeepEqual(romanPtrs(gotJP), wantJP) {
		t.Fatalf("got %v want %v", romanPtrs(gotJP), wantJP)
	}

	gotNoLatinEcho := ResolveWordRomans([]model.LyricWord{
		{Text: "I", TimeMS: 0, EndMS: 1000},
		{Text: "love", TimeMS: 1000, EndMS: 1500},
		{Text: "你好", TimeMS: 1500, EndMS: 2000},
	}, "ni hao")
	wantNoLatinEcho := []string{"", "", "ni hao"}
	if !reflect.DeepEqual(romanPtrs(gotNoLatinEcho), wantNoLatinEcho) {
		t.Fatalf("got %v want %v", romanPtrs(gotNoLatinEcho), wantNoLatinEcho)
	}
}

func TestResolveWordRomansReservesPartsOnlyForEchoedLatinWords(t *testing.T) {
	got := ResolveWordRomans([]model.LyricWord{
		{Text: "a", TimeMS: 0, EndMS: 500},
		{Text: "love", TimeMS: 500, EndMS: 1000},
		{Text: "朝焼け", TimeMS: 1000, EndMS: 2000},
		{Text: "の", TimeMS: 2000, EndMS: 2200},
	}, "a sa ya ke no")
	want := []string{"", "", "a sa ya ke", "no"}
	if !reflect.DeepEqual(romanPtrs(got), want) {
		t.Fatalf("got %v want %v", romanPtrs(got), want)
	}
}

// timedWords splits a line at the bars. Each word is longer than the one before,
// so sharing the parts out by time puts them in the wrong place.
func timedWords(line string) []model.LyricWord {
	texts := strings.Split(line, "|")
	words := make([]model.LyricWord, len(texts))
	for i, text := range texts {
		words[i] = model.LyricWord{Text: text, TimeMS: uint64(i*i) * 100, EndMS: uint64((i+1)*(i+1)) * 100}
	}
	return words
}

func TestResolveWordRomansSokuon(t *testing.T) {
	for _, tc := range []struct{ name, words, roman, want string }{
		{"with its kana", "なん|て|こ|と|は|な|か|った|わ", "na n te ko to wa na ka tta wa", "na n|te|ko|to|wa|na|ka|tta|wa"},
		{"a word of its own", "なん|て|こ|と|は|な|か|っ|た|わ", "na n te ko to wa na ka tta wa", "na n|te|ko|to|wa|na|ka||tta|wa"},
		{"every word one part", "な|か|っ|た|わ", "na ka tta wa", "na|ka||tta|wa"},
		{"katakana", "ベッド|の|うえ", "be ddo no u e", "be ddo|no|u e"},
		{"katakana, a word of its own", "ロ|ケ|ッ|ト|だ", "ro ke tto da", "ro|ke||tto|da"},
		{"with kanji", "もう|と|っく|に|出|会|って|た|か|ら", "mo u to kku ni de a tte ta ka ra", "mo u|to|kku|ni|de|a|tte|ta|ka|ra"},
		{"with kanji, a word of its own", "もう|と|っ|く|に|出|会|っ|て|た|か|ら", "mo u to kku ni de a tte ta ka ra", "mo u|to||kku|ni|de|a||tte|ta|ka|ra"},
		{"with an echoed Latin word", "OK|だ|っ|た", "OK da tta", "OK|da||tta"},
		{"with a Latin word left out", "OK|だ|っ|た", "da tta", "|da||tta"},
		{"with a Latin letter at the end", "だ|った|よ|B", "da tta yo B", "da|tta|yo|B"},
		{"with kanji and a Latin letter at the end", "私|だ|っ|た|B", "wa ta shi da tta B", "wa ta shi|da||tta|B"},
		{"attached to a Latin word", "OKっ|て", "OK tte", "OK|tte"},

		// Romanization that gives っ a part keeps it there.
		{"own part", "なん|て|こ|と|は|な|か|っ|た|わ", "na n te ko to wa na ka t ta wa", "na n|te|ko|to|wa|na|ka|t|ta|wa"},
		{"own part within a word", "なん|て|な|か|った|わ", "na n te na ka t ta wa", "na n|te|na|ka|t ta|wa"},
		{"own part, one part for each word", "なん|て|っ|た", "nan te t ta", "nan|te|t|ta"},
		{"own part before ch", "ま|っ|ち|で", "ma t chi de", "ma|t|chi|de"},
		{"own part with kanji", "私|だ|っ|た", "wa ta shi da t ta", "wa ta shi|da|t|ta"},
		{"own part at the end", "出|会|っ", "de a t", "de|a|t"},
		{"own part written tsu", "か|っ|た", "ka tsu ta", "ka|tsu|ta"},

		// The counts fit nothing here, so the time decides.
		{"shared out by time", "なか|っ|た", "naka tta yo ne e", "naka||tta yo ne e"},
		{"alone", "っ", "t", "t"},
		{"alone with more parts", "っ|っ", "a b c d", "a|b c d"},

		{"no sokuon", "初|め|て|の|ルー|ブ|ル|は", "ha ji me te no ru u bu ru wa", "ha ji|me|te|no|ru u|bu|ru|wa"},
		{"no sokuon, only kana", "きょう|は|ね", "kyo u wa ne", "kyo u|wa|ne"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(romanPtrs(ResolveWordRomans(timedWords(tc.words), tc.roman)), "|")
			if got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}
