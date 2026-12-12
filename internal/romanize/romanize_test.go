package romanize

import (
	"testing"
)

func TestRomanizeLinesChineseMandarin(t *testing.T) {
	engine := New()
	got, err := engine.RomanizeLines([]string{"你好世界"}, "mandarin")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "nǐ hǎo shì jiè" {
		t.Fatalf("got %q", got)
	}
}

func TestRomanizeLinesCantonese(t *testing.T) {
	engine := New()
	got, err := engine.RomanizeLines([]string{"你好世界"}, "cantonese")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "nei5 hou2 sai3 gaai3" {
		t.Fatalf("got %q", got)
	}
}

func TestRomanizeLinesJapanese(t *testing.T) {
	engine := New()
	got, err := engine.RomanizeLines([]string{"忘れられない人"}, "japanese")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "wasure rare nai hito" {
		t.Fatalf("got %q", got)
	}
}

func TestRomanizeLinesKoreanAndCyrillic(t *testing.T) {
	engine := New()
	got, err := engine.RomanizeLines([]string{"사랑해요"}, "korean")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "saranghaeyo" {
		t.Fatalf("got %q", got)
	}
	got, err = engine.RomanizeLines([]string{"Привет мир"}, "cyrillic")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "Privet mir" {
		t.Fatalf("got %q", got)
	}
}

func TestRomanizeLinesAutoDetect(t *testing.T) {
	engine := New()
	got, err := engine.RomanizeLines([]string{"你好世界"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] == "你好世界" {
		t.Fatalf("auto detection did not romanize: %q", got)
	}
}

func TestRomanizeLinesLatinPassesThrough(t *testing.T) {
	engine := New()
	got, err := engine.RomanizeLines([]string{"Hello world"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "Hello world" {
		t.Fatalf("got %q", got)
	}
}

func TestRomanizeLinesConcurrentCallsSerialize(t *testing.T) {
	engine := New()
	done := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() {
			_, err := engine.RomanizeLines([]string{"你好"}, "mandarin")
			done <- err
		}()
	}
	for i := 0; i < 8; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
