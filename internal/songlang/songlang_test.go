package songlang

import (
	"slices"
	"strings"
	"testing"
)

func TestParseReadsWhatTagsAndServicesWrite(t *testing.T) {
	for value, want := range map[string][]string{
		"eng": {"en"}, "jpn": {"ja"}, "chi": {"zh"}, "zho": {"zh"}, "zh-Hant-TW": {"zh"}, "zh-yue": {"yue"}, "yue": {"yue"},
		"Japanese; English": {"ja", "en"}, "korjpn": {"ko", "ja"}, "jpn\x00eng": {"ja", "en"}, "粤语": {"yue"}, "pt_BR": {"pt"},
		"cantonese": {"yue"}, "zh-yue-HK": {"yue"}, "zh-Hans-CN": {"zh"}, "cyrillic": {"ru"}, "eng/eng": {"en"},
		"": nil, "und": nil, "XXX": nil, "zxx": nil, "mul": nil, "纯音乐": nil,
	} {
		if got := Parse(value); !slices.Equal(got, want) {
			t.Errorf("Parse(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestFromLyricsMarksEveryLanguage(t *testing.T) {
	const (
		english = "I walked along the river when the morning light was low\nand every word you told me was a word I didn't know\nso leave the window open for the summer wind to blow\n"
		spanish = "camino por la calle con el corazón en la mano\nbuscando las palabras que dijiste aquel verano\ny todas las promesas que se llevó el océano\n"
		japan   = "あなたの声が聞こえる\n静かな夜の駅で\n永遠\n"
	)
	for name, test := range map[string]struct {
		lyrics string
		want   []string
	}{
		"English":                        {english, []string{"en"}},
		"Spanish is not Portuguese":      {spanish, []string{"es"}},
		"two Latin languages":            {english + spanish, []string{"en", "es"}},
		"Mandarin":                       {"我走在清晨的河边\n听见你说过的话\n", []string{"zh"}},
		"written Cantonese":              {"我哋行到河邊\n你講過嘅說話\n", []string{"yue"}},
		"kanji lines stay Japanese":      {japan, []string{"ja"}},
		"Korean with short English":      {"너를 사랑해 언제까지나\n기다릴게 여기서 너만을\nbaby you know I want your love\n", []string{"ko", "en"}},
		"credits are not lyrics":         {"作词 : 某某某某某某某\n作曲 : 某某某某某某某\n" + english, []string{"en"}},
		"singers' names are not credits": {"作词：某某某\n男：我走在清晨的河边\n女：听见你说过的话\n", []string{"zh"}},
		"sounds are not a language":      {"oh oh oh\nla la la\nyeah yeah\n", nil},
		"one foreign word in the song":   {strings.Repeat("我走在清晨的河边听见你说过的话"+"\n", 1) + "风吹过了整个夏天的窗台\n想念的人已经走远\nhello\n", []string{"zh"}},
	} {
		if got := FromLyrics(strings.Split(test.lyrics, "\n")); !slices.Equal(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}

func TestRomanizerNeedsOneScript(t *testing.T) {
	for want, codes := range map[string][]string{"cantonese": {"en", "yue"}, "cyrillic": {"ru", "uk"}, "": {"ja", "ko"}} {
		if got := Romanizer(codes); got != want {
			t.Errorf("Romanizer(%v) = %q, want %q", codes, got, want)
		}
	}
}

type fakeEngine struct{}

func (fakeEngine) RomanizeLines(lines []string, romanizer string) ([]string, error) {
	out := make([]string, len(lines))
	for i := range lines {
		out[i] = romanizer
	}
	return out, nil
}

func TestRomanizeSplitsASongInSeveralScripts(t *testing.T) {
	lines := []string{"你好世界", "사랑해요", "hello", "あなた"}
	for _, test := range []struct{ codes, want []string }{
		{[]string{"zh", "ko", "ja"}, []string{"mandarin", "korean", "hello", "japanese"}},
		{[]string{"ja", "zh"}, []string{"japanese", "korean", "hello", "japanese"}},
		{[]string{"zh", "en"}, []string{"mandarin", "mandarin", "mandarin", "mandarin"}},
	} {
		if got, err := Romanize(fakeEngine{}, lines, test.codes); err != nil || !slices.Equal(got, test.want) {
			t.Errorf("%v: %v %v, want %v", test.codes, got, err, test.want)
		}
	}
}
