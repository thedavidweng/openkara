package legacytext

import "testing"

func latin1(raw string) string {
	runes := make([]rune, len(raw))
	for i := range len(raw) {
		runes[i] = rune(raw[i])
	}
	return string(runes)
}

func TestTag(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{latin1("\xc7\xe7\xcc\xec"), "晴天"},
		{"\xd6\xdc\xbd\xdc\xc2\xd7", "周杰伦"}, // ID3v1 arrives as bytes.
		{latin1("\xc4\xe4\xc3\xfb\xb5\xc4\xba\xc3\xd3\xd1"), "匿名的好友"},
		{latin1("DJ\xb0\xe6"), "DJ版"},
		{latin1("\xe6\x99\xb4\xe5\xa4\xa9"), "晴天"}, // UTF-8 in an ISO-8859-1 field.
		{latin1("Mot\xf6rhead"), "Motörhead"},
		{latin1("\xc4\xe4ni"), "Ääni"},
		{latin1("T\xf6\xf6l\xf6"), "Töölö"},
		{latin1("\xa1\xc9l"), "¡Él"},
		{"Caf\xe9", "Café"},
		{"Hebe 田馥甄", "Hebe 田馥甄"},
		{"plain", "plain"},
		{"", ""},
	} {
		if got := Tag(c.in); got != c.want {
			t.Errorf("Tag(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFile(t *testing.T) {
	const want = "[00:01.00]晴天"
	for name, in := range map[string]string{
		"UTF-8":          want,
		"UTF-8 with BOM": "\xef\xbb\xbf" + want,
		"GBK":            "[00:01.00]\xc7\xe7\xcc\xec",
		"UTF-16LE":       "\xff\xfe[\x000\x000\x00:\x000\x001\x00.\x000\x000\x00]\x00\x74\x66\x29\x59",
	} {
		if got := File([]byte(in)); got != want {
			t.Errorf("%s: File = %q, want %q", name, got, want)
		}
	}
	if in := "\xff\x00"; File([]byte(in)) != in {
		t.Error("undecodable data must stay as it is")
	}
}
