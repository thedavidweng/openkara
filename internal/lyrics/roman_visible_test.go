package lyrics

import "testing"

func TestSameRomanizationAsOriginalSuppressesDuplicates(t *testing.T) {
	tests := []struct {
		original, roman string
	}{
		{"Don’t stop!", "don't stop"},
		{"Hello, world", "Hello world"},
		{"Yeah", "yeah"},
		{"...", "..."},
		{"  hello   world ", "Hello world"},
		{"Ｈｅｌｌｏ！", "hello"},
		{"", ""},
		{"   ", ""},
		{"\u00e9", "e\u0301"},
		{"“Hello”", "\"hello\""},
		{"Ｈｅｌｌｏ　ｗｏｒｌｄ", "hello world"},
	}
	for _, test := range tests {
		if !SameRomanizationAsOriginal(test.original, test.roman) {
			t.Errorf("%q vs %q was not treated as duplicate", test.original, test.roman)
		}
	}
}

func TestSameRomanizationAsOriginalKeepsRealRomanization(t *testing.T) {
	tests := []struct {
		original, roman string
	}{
		{"你好", "ni hao"},
		{"你好", "nǐ hǎo"},
		{"東京", "tokyo"},
		{"I love 你好", "I love ni hao"},
		{"hello", "helloo"},
		{"hello", "hell0"},
		{"...", "…"},
		{"e", "\u00e9"},
		{"e", "e\u0301"},
	}
	for _, test := range tests {
		if SameRomanizationAsOriginal(test.original, test.roman) {
			t.Errorf("%q vs %q was incorrectly treated as duplicate", test.original, test.roman)
		}
	}
}

func TestVisibleRomanization(t *testing.T) {
	if got := VisibleRomanization("你好", nil); got != nil {
		t.Fatalf("nil roman gave %q", *got)
	}
	for _, roman := range []string{"", "   "} {
		if got := VisibleRomanization("你好", &roman); got != nil {
			t.Fatalf("blank roman %q gave %q", roman, *got)
		}
	}
	duplicate := " don't STOP "
	if got := VisibleRomanization("Don’t stop!", &duplicate); got != nil {
		t.Fatalf("duplicate roman gave %q", *got)
	}
	roman := "  nǐ hǎo  "
	got := VisibleRomanization("你好", &roman)
	if got == nil || *got != "nǐ hǎo" {
		t.Fatalf("trimmed roman = %v", got)
	}
	exact := "nǐ hǎo"
	got = VisibleRomanization("你好", &exact)
	if got != &exact {
		t.Fatalf("already-trimmed roman was copied")
	}
	noticeRoman := "chún yīn yuè , qǐng xīn shǎng"
	for _, notice := range []string{"纯音乐，请欣赏", "纯音乐，请欣赏。", "此歌曲为没有填词的纯音乐，请您欣赏", "作词：Dorham", "作曲：某人", "编曲：某人"} {
		if VisibleRomanization(notice, &noticeRoman) != nil {
			t.Errorf("non-singable line %q should not show romanization", notice)
		}
	}
}

func TestCleanLookupTitleAndPureMusicPlaceholder(t *testing.T) {
	cases := map[string]string{
		"Thriller (instrumental)": "Thriller",
		"Song (Karaoke)":          "Song",
		"告白气球（伴奏）":                "告白气球",
		"A+B":                     "A+B",
	}
	for raw, want := range cases {
		if got := CleanLookupTitle(raw); got != want {
			t.Errorf("CleanLookupTitle(%q) = %q, want %q", raw, got, want)
		}
	}
	if !IsPureMusicPlaceholderLyrics("[00:00.00]作词：Dorham\n[00:01.00]纯音乐，请欣赏") {
		t.Fatal("expected pure-music placeholder LRC to be detected")
	}
	if IsPureMusicPlaceholderLyrics("[00:00.00]作词：某人\n[00:05.00]真正的歌词") {
		t.Fatal("real lyrics must not be flagged as pure-music placeholder")
	}
}
