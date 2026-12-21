package lyrics

import (
	"regexp"
	"strings"
	"testing"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var (
	refFeatNoise    = regexp.MustCompile(`(?i)([\(\[][^\)\]]*\b(?:feat\.?|ft\.?|featuring|with)\b[^\)\]]*[\)\]]|\s+(?:feat\.?|ft\.?|featuring)\b.*$)`)
	refVersionNoise = regexp.MustCompile(`(?i)[\(\[]\s*(?:official(?:\s+(?:music\s+)?video)?|lyric\s+video|audio|mv|karaoke|instrumental|off[\s-]?vocal|live|radio\s+edit|remaster(?:ed)?(?:\s+\d{4})?|deluxe|explicit|clean|bonus(?:\s+track)?|version|edit|mono|stereo|re-?record(?:ed)?)\s*[\)\]]`)
	refArtistSplit  = regexp.MustCompile(`\s*[,/&;+]\s*|\s+[x×]\s+|\s+(?i:feat\.?|ft\.?|featuring|with)\s+`)
)

func refNormalize(s string) string {
	if isASCIIString(s) {
		lower := strings.ToLower(s)
		if !strings.ContainsAny(lower, "([") && !strings.Contains(lower, "feat") && !strings.Contains(lower, "ft") {
			return collapseWhitespace(lower)
		}
		s = refVersionNoise.ReplaceAllString(refFeatNoise.ReplaceAllString(lower, ""), "")
		return collapseWhitespace(s)
	}
	s = strings.ToLower(norm.NFKC.String(s))
	s = refVersionNoise.ReplaceAllString(refFeatNoise.ReplaceAllString(s, ""), "")
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
}

func refSplitArtists(s string) []string {
	var out []string
	for _, part := range refArtistSplit.Split(lowerNFKC(s), -1) {
		if part = refNormalize(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func TestDifferentialFuzz(t *testing.T) {
	rng := []byte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 ()[]featwihxlor,.&;+-×K\t\n")
	seed := uint32(12345)
	next := func() byte { seed = seed*1664525 + 1013904223; return rng[seed%uint32(len(rng))] }
	for iter := 0; iter < 200000; iter++ {
		n := 1 + int(seed%24)
		buf := make([]byte, 0, n)
		for k := 0; k < n; k++ {
			buf = append(buf, next())
		}
		in := string(buf)
		if got, want := normalizeAMLLName(in), refNormalize(in); got != want {
			t.Fatalf("normalize(%q) = %q, want %q", in, got, want)
		}
		if got, want := splitAMLLArtists(in), refSplitArtists(in); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("split(%q) = %v, want %v", in, got, want)
		}
	}
	// targeted noise-rich fuzz
	toks := []string{"feat", "ft", "featuring", "with", "feat.", "(", ")", "[", "]", " ", "live", "edit", "remaster", "ed", "2020", "x", "a", "off", "vocal", "-", "official", "video", "music", "bonus", "track", "record", "re", "\t"}
	seed = 999
	for iter := 0; iter < 100000; iter++ {
		n := 1 + int(seed%8)
		parts := make([]string, 0, n)
		for k := 0; k < n; k++ {
			seed = seed*1664525 + 1013904223
			parts = append(parts, toks[seed%uint32(len(toks))])
		}
		in := strings.Join(parts, "")
		if got, want := normalizeAMLLName(in), refNormalize(in); got != want {
			t.Fatalf("normalize(%q) = %q, want %q", in, got, want)
		}
		if got, want := splitAMLLArtists(in), refSplitArtists(in); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("split(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestDifferentialNormalize(t *testing.T) {
	words := []string{"song", "feat", "ft", "featuring", "with", "feat.", "ft.", "title", "love", "x", "remix"}
	noise := []string{"official", "official video", "official music video", "lyric video", "audio", "mv", "karaoke", "instrumental", "off vocal", "off-vocal", "offvocal", "live", "radio edit", "remaster", "remastered", "remaster 2020", "remastered 2020", "deluxe", "explicit", "clean", "bonus", "bonus track", "version", "edit", "mono", "stereo", "re-record", "rerecord", "re-recorded", "rerecorded", "OFFICIAL  VIDEO", "Remastered 1999"}
	var inputs []string
	for _, w := range words {
		inputs = append(inputs, w)
		inputs = append(inputs, "song "+w)
		inputs = append(inputs, "song "+w+" guest")
		inputs = append(inputs, "song ("+w+" guest)")
		inputs = append(inputs, "song ["+w+"]")
		inputs = append(inputs, w+" (feat. someone) more")
		inputs = append(inputs, "title feat")
		inputs = append(inputs, "title feat.")
		inputs = append(inputs, "title featuring")
		inputs = append(inputs, "title with someone")
		inputs = append(inputs, "prefix ("+w+") suffix")
	}
	for _, n := range noise {
		inputs = append(inputs, "song ("+n+")")
		inputs = append(inputs, "song ["+n+"]")
		inputs = append(inputs, "song (  "+n+"  )")
		inputs = append(inputs, "("+n+") song")
		inputs = append(inputs, "song (x "+n+")")
		inputs = append(inputs, "song ("+n+"")
	}
	inputs = append(inputs,
		"song (feat. artist) [remastered]",
		"featuring",
		"with",
		"song (unrelated) more",
		"song (paren (nested) deep)",
		"song [bracket) mixed",
		"song (paren] mixed",
		"a (feat x) b (remaster) c",
		"K饭 feat",        // non-ascii
		"ﬀeated (bonus)", // ligature ff + NFKC fold to 'ff'
		"KELVIN remix",   // no Kelvin sign here; pure ascii
		"k remix",
		"K remix", // Kelvin sign
		"Karaoke", // Kelvin-initial word inside parens below
		"song (Karaoke)",
		"song (fEaT. guest)",
		"song feat. guest\nnext",
		"song feat guest\nnext",
		"song\tfeat.\tguest",
		"song (feat) (live)",
		"",
		"(remaster)",
		"song (remaster2020)",
		"song (remastered2020)",
		"song (remastered 202)",
		"song (remastered 20202)",
		"song (remastere)",
		"song (off  vocal)",
		"song (officially)",
		"song (official video x)",
		"song (bonus tracks)",
		"song (music)",
		"song (official music)",
	)
	for _, in := range inputs {
		got := normalizeAMLLName(in)
		want := refNormalize(in)
		if got != want {
			t.Errorf("normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDifferentialArtistSplit(t *testing.T) {
	inputs := []string{
		"artist one, artist two",
		"a/b", "a & b", "a;b", "a+b", "a x b", "a × b",
		"a X b", "a feat b", "a feat. b", "a ft b", "a featuring b", "a with b",
		"a feat.  b", "a  feat b", "a feat123 b", "a featuring", "feat b",
		"a, b, c", "a ,  b", " , lead", "trailing , ", "a xb", "ax b",
		"a feat. b x c & d", "ABCDEF", "a feat", "x", "a x", "x b",
		"K x 饭", "a K b", "a×b", "a ×  b",
	}
	for _, in := range inputs {
		got := splitAMLLArtists(in)
		want := refSplitArtists(in)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("split(%q) = %v, want %v", in, got, want)
		}
	}
}
