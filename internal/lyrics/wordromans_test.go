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

func fillUnitTexts(units []RomanFillUnit) []string {
	out := make([]string, len(units))
	for i, unit := range units {
		out[i] = unit.Text
	}
	return out
}

func TestResolveRomanFillUnitsWipesEveryMora(t *testing.T) {
	units := ResolveRomanFillUnits([]model.LyricWord{
		{Text: "私", TimeMS: 86780, EndMS: 87158},
		{Text: "の", TimeMS: 87158, EndMS: 87283},
		{Text: "心", TimeMS: 87283, EndMS: 87680},
		{Text: "の", TimeMS: 87680, EndMS: 87836},
		{Text: "プ", TimeMS: 87836, EndMS: 87967},
		{Text: "ロ", TimeMS: 87967, EndMS: 88108},
		{Text: "ジェク", TimeMS: 88108, EndMS: 88488},
		{Text: "ター", TimeMS: 88636, EndMS: 88971},
	}, "wa ta shi no ko ko ro no pu ro je ku ta a")
	want := []string{"wa", "ta", "shi", "no", "ko", "ko", "ro", "no", "pu", "ro", "je", "ku", "ta", "a"}
	if !reflect.DeepEqual(fillUnitTexts(units), want) {
		t.Fatalf("got %v want %v", fillUnitTexts(units), want)
	}
}

func TestResolveRomanFillUnitsIgnoresQuoteMarks(t *testing.T) {
	units := ResolveRomanFillUnits([]model.LyricWord{
		{Text: "「写", TimeMS: 80585, EndMS: 80851},
		{Text: "真", TimeMS: 80851, EndMS: 80952},
		{Text: "は", TimeMS: 80952, EndMS: 81080},
		{Text: "苦", TimeMS: 81080, EndMS: 81472},
		{Text: "手", TimeMS: 81472, EndMS: 81588},
		{Text: "な", TimeMS: 81588, EndMS: 81728},
		{Text: "ん", TimeMS: 81728, EndMS: 81843},
		{Text: "だ」", TimeMS: 81843, EndMS: 82209},
	}, "sha shi n wa ni ga te na n da")
	want := []string{"sha", "shi", "n", "wa", "ni", "ga", "te", "na", "n", "da"}
	if !reflect.DeepEqual(fillUnitTexts(units), want) {
		t.Fatalf("got %v want %v", fillUnitTexts(units), want)
	}
}

func TestResolveRomanFillUnitsFallsBackToWordRomans(t *testing.T) {
	units := ResolveRomanFillUnits([]model.LyricWord{
		{Text: "君", TimeMS: 0, EndMS: 500, Roman: roman("ki mi")},
	}, "")
	if len(units) != 2 || units[0].Text != "ki" || units[1].Text != "mi" {
		t.Fatalf("got %+v", units)
	}
	if units[0].TimeMS != 0 || units[0].EndMS != 250 || units[1].TimeMS != 250 || units[1].EndMS != 500 {
		t.Fatalf("unit timing mismatch: %+v", units)
	}
}

func TestResolveRomanFillUnitsNilWithoutRoman(t *testing.T) {
	if units := ResolveRomanFillUnits([]model.LyricWord{{Text: "あ", TimeMS: 0, EndMS: 5}}, ""); units != nil {
		t.Fatalf("expected nil, got %+v", units)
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
