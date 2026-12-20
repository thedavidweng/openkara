package lyrics

import (
	"strings"
	"testing"
)

func TestStreamingTTMLEscapedMetadataNamespace(t *testing.T) {
	ttml := `<?xml version="1.0"?><tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttm="http://www.w3.org/ns/ttml&#x23;metadata"><head><metadata><ttm:agent xml:id="v1" type="person"><ttm:name>Alice</ttm:name></ttm:agent></metadata></head><body><div><p begin="00:01.000" end="00:02.000" agent="v1">hello</p></div></body></tt>`
	lines, err := ParseTTML(ttml)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("expected 1 line, got %d", len(lines))
	}
	if lines[0].Agent == nil || lines[0].Agent.Label == nil || *lines[0].Agent.Label != "Alice" {
		t.Fatalf("agent not resolved: %+v", lines[0].Agent)
	}

}

func TestStreamingTTMLRejectsControlCharacters(t *testing.T) {
	ttml := "<tt xmlns=\"http://www.w3.org/ns/ttml\"><body><div><p begin=\"00:01.000\">bad\x01text</p></div></body></tt>"
	if _, err := ParseTTML(ttml); err == nil {
		t.Fatal("control character in character data should be rejected")
	}
}

func TestStreamingTTMLDoctypeWithQuotedGt(t *testing.T) {
	ttml := `<!DOCTYPE tt SYSTEM "http://example.com/a>b"><tt xmlns="http://www.w3.org/ns/ttml"><body><div><p begin="00:01.000" end="00:02.000">hello</p></div></body></tt>`
	lines, err := ParseTTML(ttml)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(lines) != 1 || strings.TrimSpace(lines[0].Text) != "hello" {
		t.Fatalf("unexpected lines %+v", lines)
	}
}

func TestStreamingTTMLUnsupportedSpanTimestampDropsTiming(t *testing.T) {
	ttml := `<tt xmlns="http://www.w3.org/ns/ttml"><body><div><p begin="00:01.000" end="00:09.000"><span begin="00:01.000" end="00:02.000">one</span><span begin="unsupported" end="00:03.000">two</span><span begin="00:03.000" end="00:04.000">three</span></p></div></body></tt>`
	lines, err := ParseTTML(ttml)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("expected 1 line, got %d", len(lines))
	}
	for _, w := range lines[0].Words {
		if w.Text == "two" {
			t.Fatalf("word with unsupported timestamp should lose word timing: %+v", w)
		}
	}
}

func TestDoctypeCommentApostrophe(t *testing.T) {
	ttml := `<!DOCTYPE tt [ <!-- don't --> ]><tt xmlns="http://www.w3.org/ns/ttml"><body><div><p begin="00:01.000" end="00:02.000">hi</p></div></body></tt>`
	lines, err := ParseTTML(ttml)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("lines=%d", len(lines))
	}
}

func TestDoctypeSubsetQuotedGt(t *testing.T) {
	ttml := `<!DOCTYPE tt [ <!ENTITY x "y>z"> ]><tt xmlns="http://www.w3.org/ns/ttml"><body><div><p begin="00:01.000" end="00:02.000">hi</p></div></body></tt>`
	lines, err := ParseTTML(ttml)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("lines=%d", len(lines))
	}
}
