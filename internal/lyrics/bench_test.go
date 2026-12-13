package lyrics

import (
	"fmt"
	"strings"
	"testing"
)

func benchmarkLYS100Lines() string {
	var b strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, "[1]Hello(%d,300)beautiful(%d,400)world(%d,500)of(%d,250)karaoke(%d,600)\n",
			i*1000, i*1000+300, i*1000+700, i*1000+1200, i*1000+1450)
	}
	return b.String()
}

func benchmarkLRCWordTimed100Lines() string {
	var b strings.Builder
	for i := 0; i < 100; i++ {
		base := i * 1000
		fmt.Fprintf(&b, "[%02d:%02d.%02d]", base/60000, (base/1000)%60, (base%1000)/10)
		for w := 0; w < 8; w++ {
			t := base + w*120
			fmt.Fprintf(&b, "<%02d:%02d.%02d>word%d ", t/60000, (t/1000)%60, (t%1000)/10, w)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func benchmarkTTML100Lines() string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<tt xmlns="http://www.w3.org/ns/ttml" xmlns:ttm="http://www.w3.org/ns/ttml#metadata">
<head><metadata><ttm:agent xml:id="v1" type="person"><ttm:name type="full">Alice</ttm:name></ttm:agent></metadata></head>
<body><div>
`)
	for i := 0; i < 100; i++ {
		base := i * 2000
		fmt.Fprintf(&b, `<p begin="00:%02d.%03d" end="00:%02d.%03d" ttm:agent="v1" itunes:key="L%d">`,
			(base/1000)%60, base%1000, ((base+1800)/1000)%60, (base+1800)%1000, i)
		for w := 0; w < 6; w++ {
			t := base + w*300
			fmt.Fprintf(&b, `<span begin="00:%02d.%03d" end="00:%02d.%03d">word%d</span>`,
				(t/1000)%60, t%1000, ((t+280)/1000)%60, (t+280)%1000, w)
		}
		b.WriteString("</p>\n")
	}
	b.WriteString("</div></body></tt>")
	return b.String()
}

func BenchmarkParseLYS_100Lines(b *testing.B) {
	raw := benchmarkLYS100Lines()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseLYS(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseLRC_WordTimed_100Lines(b *testing.B) {
	raw := benchmarkLRCWordTimed100Lines()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseLRC(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseTTML_100Lines(b *testing.B) {
	raw := benchmarkTTML100Lines()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ParseTTML(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkExactTitleArtist_Batch(b *testing.B) {
	type pair struct {
		track, artist  string
		names, artists []string
	}
	pairs := make([]pair, 0, 64)
	for i := 0; i < 64; i++ {
		pairs = append(pairs, pair{
			track:   fmt.Sprintf("Song Title %d (feat. Guest)", i),
			artist:  fmt.Sprintf("Artist %d, Someone", i),
			names:   []string{fmt.Sprintf("Song Title %d", i), "Other"},
			artists: []string{fmt.Sprintf("Artist %d", i), "Someone"},
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := pairs[i%len(pairs)]
		ExactTitleArtist(p.track, p.artist, p.names, p.artists)
	}
}
