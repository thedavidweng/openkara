package lyrics

import (
	"reflect"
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
