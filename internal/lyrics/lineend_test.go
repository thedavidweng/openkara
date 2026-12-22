package lyrics

import "testing"

func TestTTMLLineEndsOnlyWhenTheSourceSaysSo(t *testing.T) {
	lines, err := ParseTTML(`<tt xmlns="http://www.w3.org/ns/ttml"><body><div><p begin="1s"><span begin="1s">held</span></p><p begin="10s"><span begin="10s" end="12s">sung</span></p><p begin="20s" end="24s"><span begin="20s">long</span></p></div></body></tt>`)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []uint64{0, 12000, 24000} {
		if lines[i].EndMS != want {
			t.Errorf("%q ends at %d, want %d", lines[i].Text, lines[i].EndMS, want)
		}
	}
}
