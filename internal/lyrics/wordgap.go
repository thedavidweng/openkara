package lyrics

import (
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

// WordTokenGap is what separates two adjacent word tokens of a line: nothing
// between syllables of one word or between CJK tokens, otherwise a space.
func WordTokenGap(current, next model.LyricWord) string {
	left, right := strings.TrimSpace(current.Text), strings.TrimSpace(next.Text)
	cjk := func(text string) bool { return strings.IndexFunc(text, isCJKOrKana) >= 0 }
	if current.JoinsNext || left == "" || right == "" || (cjk(left) && cjk(right)) {
		return ""
	}
	return " "
}
