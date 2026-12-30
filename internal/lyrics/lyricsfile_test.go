package lyrics

import (
	"strings"
	"testing"
)

func TestLyricsfileConvertsWordTimedYAML(t *testing.T) {
	raw := `version: '1.0'
metadata: {title: Yellow, duration_ms: 267000, instrumental: false}
lines:
- text: Look at the stars
  start_ms: 33370
  end_ms: null
  words:
  - {text: 'Look ', start_ms: 33370}
  - {text: stars, start_ms: 34152, end_ms: 34600}
plain: |
  Look at the stars
`
	ttml, err := lyricsfileToTTML(raw)
	if err != nil {
		t.Fatal(err)
	}
	if ttml == "" {
		t.Fatal("expected TTML")
	}
	lines, err := ParseTTML(ttml)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 {
		t.Fatalf("want one line, got %+v", lines)
	}
	line := lines[0]
	if line.TimeMS != 33370 || line.EndMS != 36152 || line.Text != "Look at the stars" {
		t.Fatalf("bad converted line: %+v", line)
	}
	if len(line.Words) != 2 {
		t.Fatalf("bad converted words: %+v", line.Words)
	}
	if line.Words[0].TimeMS != 33370 || line.Words[0].EndMS != 34152 || line.Words[0].Text != "Look" {
		t.Fatalf("bad first word: %+v", line.Words[0])
	}
	if line.Words[1].TimeMS != 34152 || line.Words[1].EndMS != 34600 || line.Words[1].Text != "stars" {
		t.Fatalf("bad second word: %+v", line.Words[1])
	}
}

func TestLyricsfileSortsLinesAndCapsInferredEnds(t *testing.T) {
	raw := `lines:
- text: final
  start_ms: 50000
  words:
  - {text: final, start_ms: 50000}
- text: first
  start_ms: 1000
  words:
  - {text: fir, start_ms: 1000}
  - {text: st, start_ms: 1000}
`
	ttml, err := lyricsfileToTTML(raw)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := ParseTTML(ttml)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0].Text != "first" || lines[1].Text != "final" {
		t.Fatalf("bad sorted lines: %+v", lines)
	}
	if lines[0].EndMS != 11000 {
		t.Fatalf("first end = %d, want 11000", lines[0].EndMS)
	}
	if lines[1].EndMS != 52000 {
		t.Fatalf("final end = %d, want 52000", lines[1].EndMS)
	}
}

func TestLyricsfileKeepsStartedLineTimedLinesAndDropsStartlessOnes(t *testing.T) {
	raw := `lines:
- text: dropped
- text: chorus
  start_ms: 5000
  end_ms: null
- text: worded
  start_ms: 1000
  words:
  - {text: wor, start_ms: 1000}
  - {text: ded, start_ms: 1000}
`
	ttml, err := lyricsfileToTTML(raw)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := ParseTTML(ttml)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0].Text != "worded" || lines[1].Text != "chorus" {
		t.Fatalf("bad mixed lines: %+v", lines)
	}
	if len(lines[1].Words) != 0 || lines[1].EndMS != 7000 {
		t.Fatalf("bad line-timed line: %+v", lines[1])
	}
	for _, line := range lines {
		if line.Text == "dropped" {
			t.Fatalf("startless line was kept: %+v", lines)
		}
	}
}

func TestLyricsfileWithoutWordTimedLinesReturnsEmpty(t *testing.T) {
	raw := `lines:
- text: line timed
  start_ms: 1000
  end_ms: 2000
plain: plain words
`
	ttml, err := lyricsfileToTTML(raw)
	if err != nil || ttml != "" {
		t.Fatalf("ttml = %q, err = %v", ttml, err)
	}
}

func TestLyricsfileRejectsMalformedYAMLAndBadStarts(t *testing.T) {
	badInputs := []string{
		`lines: [unclosed`,
		`lines: [{text: x, words: [{text: w, start_ms: 1}, {text: v, start_ms: 2}]}]`,
		`lines: [{text: x, start_ms: -1, words: [{text: w, start_ms: 1}, {text: v, start_ms: 2}]}]`,
		`lines: [{text: x, start_ms: 1, words: [{text: w}, {text: v, start_ms: 2}]}]`,
		`lines: [{text: x, start_ms: 1, words: [{text: w, start_ms: -2}, {text: v, start_ms: 2}]}]`,
	}
	for _, raw := range badInputs {
		if ttml, err := lyricsfileToTTML(raw); err == nil {
			t.Fatalf("lyricsfileToTTML(%q) = %q without an error", raw, ttml)
		}
	}
}

func TestLyricsfileAcceptsNullEnds(t *testing.T) {
	raw := `lines:
- text: hi
  start_ms: 1000
  end_ms: null
  words:
  - {text: h, start_ms: 1000, end_ms: null}
  - {text: i, start_ms: 1000}
`
	ttml, err := lyricsfileToTTML(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ttml, `<p begin="00:00:01.000" end="00:00:03.000"`) {
		t.Fatalf("null ends were not inferred: %s", ttml)
	}
}
