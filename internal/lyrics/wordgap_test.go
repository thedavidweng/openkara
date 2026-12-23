package lyrics

import (
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestWordTokenGap(t *testing.T) {
	if got := WordTokenGap(model.LyricWord{Text: "hello"}, model.LyricWord{Text: "world"}); got != " " {
		t.Fatalf("latin gap=%q", got)
	}
	if got := WordTokenGap(model.LyricWord{Text: "你"}, model.LyricWord{Text: "好"}); got != "" {
		t.Fatalf("cjk gap=%q", got)
	}
	if got := WordTokenGap(model.LyricWord{Text: "hel", JoinsNext: true}, model.LyricWord{Text: "lo"}); got != "" {
		t.Fatalf("syllable gap=%q", got)
	}
}
