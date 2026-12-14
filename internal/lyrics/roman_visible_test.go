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
}
