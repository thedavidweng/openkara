package state

import (
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/romanize"
)

func romanizeTestStore() (*Store, *queuedPoster) {
	poster := &queuedPoster{}
	return NewStore(&app.Services{Romanizer: romanize.New()}, poster.post), poster
}

func waitForRomanizedLines(t *testing.T, store *Store, poster *queuedPoster) []string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		poster.drain()
		if lines := store.RomanizedLines.Peek(); lines != nil {
			return lines.Lines
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("romanized lines never arrived")
	return nil
}

func TestRomanizationGeneratesForNonLatinLines(t *testing.T) {
	store, poster := romanizeTestStore()
	roman := ""
	doc := &model.LyricsDocument{
		SongID: "song-1",
		Lines: []model.LyricLine{
			{TimeMS: 0, Text: "你好", Roman: &roman},
			{TimeMS: 1000, Text: "世界"},
		},
	}
	store.Lyrics.Set(doc)
	store.LyricsRomanization.Set(true)
	store.MaybeGenerateRomanization()
	got := waitForRomanizedLines(t, store, poster)
	if len(got) != 2 {
		t.Fatalf("got %q", got)
	}
	if got[0] != "nǐ hǎo" {
		t.Fatalf("line 0: got %q", got[0])
	}
	if got[1] != "shì jiè" {
		t.Fatalf("line 1: got %q", got[1])
	}
}

func TestRomanizationSkippedWhenRomanSupplied(t *testing.T) {
	store, poster := romanizeTestStore()
	supplied := "wasure rare nai hito"
	doc := &model.LyricsDocument{
		SongID: "song-1",
		Lines:  []model.LyricLine{{TimeMS: 0, Text: "忘れられない人", Roman: &supplied}},
	}
	store.Lyrics.Set(doc)
	store.LyricsRomanization.Set(true)
	store.MaybeGenerateRomanization()
	poster.drain()
	time.Sleep(200 * time.Millisecond)
	poster.drain()
	if got := store.RomanizedLines.Peek(); got != nil {
		t.Fatalf("generation ran despite complete supplied roman: %+v", got)
	}
}

func TestRomanizationSuppressesGeneratedDuplicates(t *testing.T) {
	store, poster := romanizeTestStore()
	doc := &model.LyricsDocument{
		SongID: "song-1",
		Lines: []model.LyricLine{
			{TimeMS: 0, Text: "Hello world"},
			{TimeMS: 1000, Text: "你好"},
		},
	}
	store.Lyrics.Set(doc)
	store.LyricsRomanization.Set(true)
	store.MaybeGenerateRomanization()
	got := waitForRomanizedLines(t, store, poster)
	if len(got) != 2 {
		t.Fatalf("got %q", got)
	}
	if got[0] != "" {
		t.Fatalf("Latin echo was not suppressed: %q", got[0])
	}
	if got[1] != "nǐ hǎo" {
		t.Fatalf("CJK romanization = %q", got[1])
	}
}

func TestRomanizationRegeneratesWhenSuppliedRomanOnlyDuplicatesText(t *testing.T) {
	store, poster := romanizeTestStore()
	supplied := "hello world"
	doc := &model.LyricsDocument{
		SongID: "song-1",
		Lines: []model.LyricLine{
			{TimeMS: 0, Text: "Hello world", Roman: &supplied},
			{TimeMS: 1000, Text: "你好"},
		},
	}
	store.Lyrics.Set(doc)
	store.LyricsRomanization.Set(true)
	store.MaybeGenerateRomanization()
	got := waitForRomanizedLines(t, store, poster)
	if len(got) != 2 || got[0] != "" || got[1] != "nǐ hǎo" {
		t.Fatalf("got %q", got)
	}
}

func TestRomanizationUsesSongLanguagePin(t *testing.T) {
	store, poster := romanizeTestStore()
	language := "cantonese"
	doc := &model.LyricsDocument{
		SongID: "song-1",
		Lines:  []model.LyricLine{{TimeMS: 0, Text: "你好世界"}},
	}
	store.Lyrics.Set(doc)
	store.Songs.Set([]model.Song{{Hash: "song-1", Language: &language}})
	store.LyricsRomanization.Set(true)
	store.MaybeGenerateRomanization()
	got := waitForRomanizedLines(t, store, poster)
	if len(got) != 1 || got[0] != "nei5 hou2 sai3 gaai3" {
		t.Fatalf("got %q", got)
	}
}

func TestRomanizationRefreshesWhenSongLanguageChanges(t *testing.T) {
	store, poster := romanizeTestStore()
	doc := &model.LyricsDocument{
		SongID: "song-1",
		Lines:  []model.LyricLine{{TimeMS: 0, Text: "你好世界"}},
	}
	mandarin := "mandarin"
	store.Songs.Set([]model.Song{{Hash: "song-1", Language: &mandarin}})
	store.SetCurrentSong("song-1")
	store.Lyrics.Set(doc)
	store.LyricsRomanization.Set(true)
	store.MaybeGenerateRomanization()
	if got := waitForRomanizedLines(t, store, poster); len(got) != 1 || got[0] != "nǐ hǎo shì jiè" {
		t.Fatalf("initial romanization = %q", got)
	}

	cantonese := "cantonese"
	store.Songs.Set([]model.Song{{Hash: "song-1", Language: &cantonese}})
	store.SetCurrentSong("song-1")

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		poster.drain()
		if got := store.RomanizedLines.Peek(); got != nil && len(got.Lines) == 1 && got.Lines[0] == "nei5 hou2 sai3 gaai3" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := store.RomanizedLines.Peek(); got != nil {
		t.Fatalf("romanization did not refresh after language edit: %q", got.Lines)
	}
	t.Fatal("romanization did not refresh after language edit")
}
