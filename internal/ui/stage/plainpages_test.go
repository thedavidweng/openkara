package stage

import (
	"reflect"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestBuildPlainTextPageStartIndices(t *testing.T) {
	tests := []struct {
		name      string
		heights   []float32
		available float32
		gap       float32
		want      []int
	}{
		{"empty", nil, 500, 10, []int{0}},
		{"single page", []float32{20, 20, 20}, 500, 10, []int{0}},
		{"breaks into pages", []float32{30, 30, 30, 30}, 80, 10, []int{0, 2}},
		{"zero gap", []float32{40, 40, 40}, 100, 0, []int{0, 2}},
		{"tall line", []float32{200}, 100, 10, []int{0}},
		{"varying heights", []float32{50, 60, 30}, 100, 5, []int{0, 1}},
		{"zero available", []float32{10, 10}, 0, 5, []int{0, 1}},
		{"negative gap", []float32{30, 30}, 100, -5, []int{0}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := buildPlainTextPageStartIndices(tc.heights, tc.available, tc.gap); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPlainAudiencePageStartsCountsRomanizationRow(t *testing.T) {
	roman := "ni hao"
	doc := &model.LyricsDocument{Lines: []model.LyricLine{
		{Text: "你好", Roman: &roman}, {Text: "你好", Roman: &roman}, {Text: "你好", Roman: &roman},
	}}
	plain := plainAudiencePageStarts(doc, lyricsViewKey{}, 1000, 400, 48)
	withRoman := plainAudiencePageStarts(doc, lyricsViewKey{roman: true}, 1000, 400, 48)
	if len(withRoman) <= len(plain) {
		t.Fatalf("romanization rows did not add pages: %v vs %v", withRoman, plain)
	}
}
