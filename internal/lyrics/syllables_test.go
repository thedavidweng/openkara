package lyrics

import (
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func joinedText(words []model.LyricWord) string {
	var out strings.Builder
	for _, word := range words {
		out.WriteString(word.Text)
		if !word.JoinsNext {
			out.WriteString("|")
		}
	}
	return out.String()
}

func TestSyllablesOfAWordStayJoined(t *testing.T) {
	span := func(text string) string { return `<span begin="1s" end="2s">` + text + `</span>` }
	for name, body := range map[string]string{
		"space between spans": span("li") + span("ttle") + " " + span("ba") + span("by"),
		"space inside a span": span("li") + span("ttle ") + span("ba") + span("by"),
		"space leads a span":  span("li") + span("ttle") + span(" ba") + span("by"),
		"timed space":         span("li") + span("ttle") + span(" ") + span("ba") + span("by"),
		"pretty printed":      span("li") + span("ttle") + "\n    " + span("ba") + span("by"),
	} {
		lines, err := ParseTTML(`<tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttm="http://www.w3.org/ns/ttml#metadata"><body><div><p begin="1s" end="2s">` + body + `<span ttm:role="x-bg">` + body + `</span></p></div></body></tt>`)
		if err != nil || len(lines) != 1 {
			t.Fatalf("%s: lines=%+v err=%v", name, lines, err)
		}
		if got := joinedText(lines[0].Words); got != "little|baby|" {
			t.Errorf("%s: words = %q", name, got)
		}
		if got := joinedText(lines[0].BgWords); got != "little|baby|" {
			t.Errorf("%s: background words = %q", name, got)
		}
	}
	if _, words := ParseWordTokens("<00:01.00>li<00:01.20>ttle <00:01.40>ba<00:01.60>by"); joinedText([]model.LyricWord{words[0], {Text: strings.TrimSpace(words[1].Text), JoinsNext: words[1].JoinsNext}, words[2], words[3]}) != "little|baby|" {
		t.Errorf("enhanced LRC words = %+v", words)
	}
}
