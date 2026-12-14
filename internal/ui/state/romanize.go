package state

import (
	"strings"

	lyricsengine "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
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

func romanizationLanguage(doc *model.LyricsDocument, current *model.Song, songs []model.Song) string {
	if current != nil && current.Hash == doc.SongID && current.Language != nil {
		return strings.TrimSpace(*current.Language)
	}
	for _, song := range songs {
		if song.Hash == doc.SongID && song.Language != nil {
			return strings.TrimSpace(*song.Language)
		}
	}
	return ""
}

func (s *Store) romanizationLanguage(doc *model.LyricsDocument) string {
	return romanizationLanguage(doc, s.CurrentSong.Peek(), s.Songs.Peek())
}

func (s *Store) watchedLyricsLanguage() string {
	doc := s.Lyrics.Get()
	if doc == nil {
		return ""
	}
	return romanizationLanguage(doc, s.CurrentSong.Get(), s.Songs.Get())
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
	needed := false
	for _, line := range doc.Lines {
		if lyricsengine.LineNeedsRomanization(line) && !lineRomanSupplied(line) {
			needed = true
			break
		}
	}
	if !needed {
		return
	}
	engine := s.services().Romanizer
	language := s.romanizationLanguage(doc)
	texts := make([]string, len(doc.Lines))
	for i, line := range doc.Lines {
		texts[i] = line.Text
	}
	s.romanMu.Lock()
	s.romanSeq++
	sequence := s.romanSeq
	s.romanMu.Unlock()
	go func() {
		generated, err := engine.RomanizeLines(texts, language)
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
