package phone

import (
	"context"
	"reflect"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestLyricsStateCarriesWordTiming(t *testing.T) {
	backend := newFakeBackend()
	backend.lyricsDoc.Lines = []model.LyricLine{
		{TimeMS: 1000, Text: "hello 世界", Words: []model.LyricWord{
			{TimeMS: 1000, EndMS: 1200, Text: "hel", JoinsNext: true},
			{TimeMS: 1200, EndMS: 1500, Text: "lo "},
			{TimeMS: 1500, EndMS: 1500, Text: " "},
			{TimeMS: 1500, EndMS: 1800, Text: "世", Roman: ptr("se")},
			{TimeMS: 1800, EndMS: 2000, Text: "界", Roman: ptr("kai")},
		}},
		{TimeMS: 3000, Text: "no words"},
	}

	lines := deriveLyricsState(context.Background(), backend, "song1").Lines
	want := []lyricWord{
		{TimeMS: 1000, EndMS: 1200, Text: "hel", JoinsNext: true},
		{TimeMS: 1200, EndMS: 1500, Text: "lo"},
		{TimeMS: 1500, EndMS: 1800, Text: "世", Roman: "se"},
		{TimeMS: 1800, EndMS: 2000, Text: "界", Roman: "kai"},
	}
	if !reflect.DeepEqual(lines[0].Words, want) {
		t.Fatalf("words = %+v, want %+v", lines[0].Words, want)
	}
	if lines[1].Words != nil {
		t.Fatalf("line without word timing got words %+v", lines[1].Words)
	}
}

func TestLyricsStateEqualComparesWords(t *testing.T) {
	state := func(end uint64) *lyricsState {
		return &lyricsState{SongID: "song1", Lines: []lyricLine{{Text: "a", Words: []lyricWord{{EndMS: end, Text: "a"}}}}}
	}
	if !lyricsStateEqual(state(1), state(1)) {
		t.Fatal("equal word timing reported as a change")
	}
	if lyricsStateEqual(state(1), state(2)) {
		t.Fatal("changed word timing went unnoticed")
	}
}
