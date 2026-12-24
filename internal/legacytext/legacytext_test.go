package legacytext

import (
	"testing"

	"github.com/dhowden/tag"
)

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
		{latin1("\x96|\xb7\xe7\xc6\xc6"), "東风破"}, // The first character ends in an ASCII byte.
		{latin1("DJ\xb0\xe6"), "DJ版"},
		{latin1("\xe6\x99\xb4\xe5\xa4\xa9"), "晴天"}, // UTF-8 in an ISO-8859-1 field.
		{latin1("Mot\xf6rhead"), "Motörhead"},
		{latin1("\xc4\xe4ni"), "Ääni"},
		{latin1("Cora\xe7\xe3o"), "Coração"},
		{latin1("A\xc7\xc3O"), "AÇÃO"},
		{latin1("Can\xe7\xf5es"), "Canções"},
		{latin1("Gr\xf6\xdfe"), "Größe"},
		{latin1("cr\xe9\xe9e"), "créée"},
		{latin1("T\xf6\xf6l\xf6"), "Töölö"},
		{latin1("\xa1\xc9l"), "¡Él"},
		{"Caf\xe9", "Café"},
		{"Hebe 田馥甄", "Hebe 田馥甄"},
		{"plain", "plain"},
		{"", ""},
	} {
		if got := Tag(tag.ID3v2_3, c.in); got != c.want {
			t.Errorf("Tag(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestTagKeepsFormatsThatAreAlwaysUTF8(t *testing.T) {
	for _, format := range []tag.Format{tag.VORBIS, tag.MP4} {
		if got := Tag(format, "Þú"); got != "Þú" {
			t.Errorf("%s: Tag = %q, want it unchanged", format, got)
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
	for _, in := range []string{"\xff\x00", "[00:01.00]L'\xe9t\xe9 o\xf9 tu \xe9tais", "[00:01.00]Cora\xe7\xe3o"} {
		if got := File([]byte(in)); got != in {
			t.Errorf("File(%q) = %q, want it unchanged", in, got)
		}
	}
}
