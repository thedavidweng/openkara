package lyrics

import (
	"strings"
	"testing"
)

func parseSingleTimedLine(t *testing.T, line timedLine) (string, []byte) {
	t.Helper()
	encoded := encodeTimedTTML([]timedLine{line})
	parsed, err := ParseTTML(encoded)
	if err != nil {
		t.Fatalf("ParseTTML(%s): %v", encoded, err)
	}
	if len(parsed) != 1 {
		t.Fatalf("want one parsed line, got %+v", parsed)
	}
	return encoded, []byte(parsed[0].Text)
}

func TestTimedTTMLRoundTripEnglishSpaces(t *testing.T) {
	input := timedLine{
		StartMS: 33370,
		EndMS:   34667,
		Text:    "Look at the stars",
		Words: []timedWord{
			{StartMS: 33370, EndMS: 33500, Text: "Look"},
			{StartMS: 33500, EndMS: 33800, Text: "at"},
			{StartMS: 33800, EndMS: 34100, Text: "the"},
			{StartMS: 34152, EndMS: 34600, Text: "stars"},
		},
	}
	encoded := encodeTimedTTML([]timedLine{input})
	parsed, err := ParseTTML(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 {
		t.Fatalf("want one line, got %+v", parsed)
	}
	line := parsed[0]
	if line.TimeMS != input.StartMS || line.EndMS != input.EndMS || line.Text != input.Text {
		t.Fatalf("bad line round trip: %+v", line)
	}
	if len(line.Words) != len(input.Words) {
		t.Fatalf("bad words: %+v", line.Words)
	}
	for i, word := range input.Words {
		got := line.Words[i]
		if got.TimeMS != word.StartMS || got.EndMS != word.EndMS || got.Text != word.Text {
			t.Fatalf("word %d = %+v, want start %d end %d text %q", i, got, word.StartMS, word.EndMS, word.Text)
		}
		if i+1 < len(input.Words) && got.JoinsNext {
			t.Fatalf("English word %d unexpectedly joins the next word", i)
		}
	}
}

func TestTimedTTMLRoundTripCJKWithoutSpaces(t *testing.T) {
	input := timedLine{
		StartMS: 1000,
		EndMS:   2000,
		Text:    "君の名は",
		Words: []timedWord{
			{StartMS: 1000, EndMS: 1200, Text: "君"},
			{StartMS: 1200, EndMS: 1400, Text: "の"},
			{StartMS: 1400, EndMS: 1600, Text: "名"},
			{StartMS: 1600, EndMS: 2000, Text: "は"},
		},
	}
	parsed, err := ParseTTML(encodeTimedTTML([]timedLine{input}))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || parsed[0].Text != input.Text || len(parsed[0].Words) != len(input.Words) {
		t.Fatalf("bad CJK round trip: %+v", parsed)
	}
	for i, word := range parsed[0].Words {
		if word.Text != input.Words[i].Text || word.TimeMS != input.Words[i].StartMS || word.EndMS != input.Words[i].EndMS {
			t.Fatalf("bad CJK word %d: %+v", i, word)
		}
		if word.JoinsNext != (i+1 < len(input.Words)) {
			t.Fatalf("CJK word %d JoinsNext = %v: %+v", i, word.JoinsNext, parsed[0].Words)
		}
	}
}

func TestTimedTTMLEscapesText(t *testing.T) {
	input := timedLine{
		StartMS: 1000,
		EndMS:   2000,
		Text:    `&<>"'`,
		Words:   []timedWord{{StartMS: 1000, EndMS: 2000, Text: `&<>"'`}},
	}
	encoded := encodeTimedTTML([]timedLine{input})
	for _, want := range []string{"&amp;", "&lt;", "&gt;", "&#34;", "&#39;"} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("encoded TTML lacks %s: %s", want, encoded)
		}
	}
	parsed, err := ParseTTML(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || parsed[0].Text != input.Text || len(parsed[0].Words) != 1 || parsed[0].Words[0].Text != input.Text {
		t.Fatalf("bad escaping round trip: %+v", parsed)
	}
}

func TestTimedTTMLInfersAndClampsWordEnds(t *testing.T) {
	input := timedLine{
		StartMS: 1000,
		EndMS:   1400,
		Text:    "ab",
		Words: []timedWord{
			{StartMS: 1000, Text: "a"},
			{StartMS: 1500, Text: "b"},
		},
	}
	parsed, err := ParseTTML(encodeTimedTTML([]timedLine{input}))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || len(parsed[0].Words) != 2 {
		t.Fatalf("bad parse: %+v", parsed)
	}
	words := parsed[0].Words
	if words[0].EndMS != 1500 || words[1].EndMS != 1500 {
		t.Fatalf("bad inferred ends: %+v", words)
	}
}

func TestTimedTTMLPlainLineAndBlankLines(t *testing.T) {
	encoded := encodeTimedTTML([]timedLine{
		{StartMS: 1000, EndMS: 2000, Text: "Plain & simple"},
		{StartMS: 3000, EndMS: 4000, Text: "   "},
	})
	parsed, err := ParseTTML(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || parsed[0].Text != "Plain & simple" || len(parsed[0].Words) != 0 {
		t.Fatalf("bad plain lines: %+v", parsed)
	}
}

func TestTimedTTMLMovesWordEdgeWhitespaceOutsideSpans(t *testing.T) {
	input := timedLine{
		StartMS: 1000,
		EndMS:   2000,
		Text:    "Look at",
		Words: []timedWord{
			{StartMS: 1000, EndMS: 1200, Text: "Look "},
			{StartMS: 1200, EndMS: 2000, Text: "at"},
		},
	}
	encoded := encodeTimedTTML([]timedLine{input})
	if strings.Contains(encoded, ">Look </span>") {
		t.Fatalf("edge whitespace stayed inside the span: %s", encoded)
	}
	parsed, err := ParseTTML(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || parsed[0].Text != input.Text || len(parsed[0].Words) != 2 || parsed[0].Words[0].JoinsNext {
		t.Fatalf("bad whitespace round trip: %+v", parsed)
	}
	if parsed[0].Words[0].Text != "Look" {
		t.Fatalf("parser-trimmed word = %q", parsed[0].Words[0].Text)
	}
}
