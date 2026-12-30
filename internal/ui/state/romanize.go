package state

import (
	"slices"
	"strings"

	lyricsengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songlang"
)

// RomanizationResult is the generated overlay for the current lyrics
// document: per line, the romanization to show when the line does not carry
// its own. A new pointer is published per generation, so key comparisons
// notice the update.
type RomanizationResult struct {
	Lines []string
}

func lineRomanSupplied(line model.LyricLine) bool {
	return lyricsengine.VisibleRomanization(line.Text, line.Roman) != nil
}

func romanizationLanguages(doc *model.LyricsDocument, current *model.Song, songs []model.Song) []string {
	if current != nil && current.Hash == doc.SongID && len(current.Languages) > 0 {
		return current.Languages
	}
	for _, song := range songs {
		if song.Hash == doc.SongID {
			return song.Languages
		}
	}
	return nil
}

func (s *Store) romanizationLanguages(doc *model.LyricsDocument) []string {
	return romanizationLanguages(doc, s.CurrentSong.Peek(), s.Songs.Peek())
}

func (s *Store) watchedLyricsLanguage() string {
	doc := s.Lyrics.Get()
	if doc == nil {
		return ""
	}
	return strings.Join(romanizationLanguages(doc, s.CurrentSong.Get(), s.Songs.Get()), ",")
}

// MaybeGenerateRomanization mirrors main's romanizeCurrentLyrics: with the
// overlay on and any non-Latin line missing a supplied romanization, generate
// romanization for the whole document and overlay it only where lines carry
// none of their own.
func (s *Store) MaybeGenerateRomanization() {
	if !s.LyricsRomanization.Peek() {
		return
	}
	doc := s.Lyrics.Peek()
	if doc == nil || len(doc.Lines) == 0 || s.services().Romanizer == nil {
		return
	}
	if !slices.ContainsFunc(doc.Lines, lyricsengine.LineMissesRomanization) {
		return
	}
	engine := s.services().Romanizer
	languages := s.romanizationLanguages(doc)
	texts := make([]string, len(doc.Lines))
	for i, line := range doc.Lines {
		texts[i] = line.Text
	}
	s.romanMu.Lock()
	s.romanSeq++
	sequence := s.romanSeq
	s.romanMu.Unlock()
	go func() {
		generated, err := songlang.Romanize(engine, texts, languages)
		if err != nil || len(generated) != len(texts) {
			return
		}
		// A new document can load between the worker and the UI thread, so the
		// check repeats where the overlay is installed.
		stale := func() bool {
			s.romanMu.Lock()
			defer s.romanMu.Unlock()
			return s.romanSeq != sequence || !s.LyricsRomanization.Peek() || s.Lyrics.Peek() != doc
		}
		if stale() {
			return
		}
		overlay := make([]string, len(doc.Lines))
		for i, line := range doc.Lines {
			if lineRomanSupplied(line) {
				continue
			}
			if roman := lyricsengine.VisibleRomanization(line.Text, &generated[i]); roman != nil {
				overlay[i] = *roman
			}
		}
		s.dispatch(func() {
			if !stale() {
				s.RomanizedLines.Set(&RomanizationResult{Lines: overlay})
			}
		})
	}()
}
