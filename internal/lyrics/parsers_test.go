package lyrics

import (
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestLRCMetadataAndMultiTimestamp(t *testing.T) {
	raw := "[ti:Song]\n[ar:Artist]\n[al:Album]\n[offset:+120]\n[00:01.00][00:05.00]Hello\n[00:02.00]World"
	meta := ParseLRCMetadata(raw)
	if meta.Title != "Song" || meta.Artist != "Artist" || meta.Album != "Album" || meta.OffsetMS == nil || *meta.OffsetMS != 120 {
		t.Fatalf("bad metadata: %+v", meta)
	}
	lines, err := ParseLRC(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 3 {
		t.Fatalf("want 3 lines, got %d", len(lines))
	}
	if lines[0].TimeMS != 1000 || lines[0].Text != "Hello" || lines[1].TimeMS != 2000 || lines[2].TimeMS != 5000 {
		t.Fatalf("bad lines: %+v", lines)
	}
}

func TestEnhancedWordTimedLRC(t *testing.T) {
	lines, err := ParseLRC("[00:01.00]<00:01.00>Hel<00:01.25>lo <00:01.50>world")
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || len(lines[0].Words) != 3 {
		t.Fatalf("bad words: %+v", lines)
	}
	words := lines[0].Words
	if words[0].Text != "Hel" || words[0].TimeMS != 1000 || words[0].EndMS != 1250 {
		t.Fatalf("bad first word: %+v", words[0])
	}
	if words[1].Text != "lo " || words[1].EndMS != 1500 || words[2].Text != "world" || lines[0].Text != "Hello world" {
		t.Fatalf("bad words: %+v", words)
	}
	if !HasWordTokens(lines) {
		t.Fatal("expected word tokens")
	}
}

func TestPlainTextAndPaging(t *testing.T) {
	lines := ParsePlainText("one\n\nthree")
	if len(lines) != 3 || lines[1].Text != "" {
		t.Fatalf("bad plain lines: %+v", lines)
	}
	starts := BuildPlainTextPageStartIndices([]int{10, 10, 10, 10}, 25, 5)
	if len(starts) != 2 || starts[0] != 0 || starts[1] != 2 {
		t.Fatalf("bad starts: %v", starts)
	}
	state := PlainTextPageState(4, starts, 1)
	if state.PageCount != 2 || len(state.VisibleLines) != 2 || state.VisibleLines[0] != 2 {
		t.Fatalf("bad page state: %+v", state)
	}
}

func TestTTMLWordBackgroundAgentsAndTranslations(t *testing.T) {
	raw := `<?xml version="1.0" encoding="UTF-8"?>
<tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttm="http://www.w3.org/ns/ttml#metadata" xmlns:itunes="http://music.apple.com/lyric-ttml-internal">
<head><metadata><ttm:agent xml:id="v1" type="person"><ttm:name type="full">Alice</ttm:name></ttm:agent><ttm:agent xml:id="v2" type="person"><ttm:name type="full">Bob</ttm:name></ttm:agent></metadata></head>
<body><div>
<p begin="00:01.000" end="00:04.000" ttm:agent="v1" itunes:key="L1"><span begin="00:01.000" end="00:02.000">Hello</span><span begin="00:02.000" end="00:03.000">world</span><span ttm:role="x-bg"><span begin="00:02.500" end="00:03.500">backing</span></span><span ttm:role="x-translation">你好世界</span><span ttm:role="x-roman">hello world</span></p>
<p begin="00:05.000" end="00:06.000" ttm:agent="v2">Second</p>
</div></body></tt>`
	lines, err := ParseTTML(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %d: %+v", len(lines), lines)
	}
	line := lines[0]
	if len(line.Words) != 2 || len(line.BgWords) != 1 || line.Text != "Helloworld" {
		t.Fatalf("bad first line: %+v", line)
	}
	if line.Agent == nil || line.Agent.Slot != model.LyricAgentSinger1 || line.Agent.Label == nil || *line.Agent.Label != "Alice" {
		t.Fatalf("bad agent: %+v", line.Agent)
	}
	if lines[1].Agent == nil || lines[1].Agent.Slot != model.LyricAgentSinger2 {
		t.Fatalf("bad second agent: %+v", lines[1].Agent)
	}
	if line.Roman == nil || !strings.Contains(*line.Roman, "hello") {
		t.Fatalf("bad roman: %+v", line.Roman)
	}
}

func TestRomanize(t *testing.T) {
	if got := Romanize("日本語", "ja"); got == "" || got == "日本語" {
		t.Fatalf("japanese not romanized: %q", got)
	}
	if got := Romanize("안녕", "ko"); got == "" || got == "안녕" {
		t.Fatalf("korean not romanized: %q", got)
	}
	if got := Romanize("hello", "en"); got != "hello" {
		t.Fatalf("latin changed: %q", got)
	}
}
