package lyrics

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/dhowden/tag"
	"github.com/thedavidweng/openkara/internal/legacytext"
	"github.com/thedavidweng/openkara/internal/model"
)

// fetchLocal returns the lyrics stored with the song: its tag and every
// readable sidecar file.
func (s *Service) fetchLocal(song songRow) []timedLyrics {
	if song.filePath == "" || song.container == "zip" || s.libraryRoot == "" {
		return nil
	}
	var found []timedLyrics
	add := func(raw string, source model.LyricsSource) {
		if lyrics := newTimedLyrics(raw, source); lyrics != nil {
			found = append(found, *lyrics)
		}
	}
	path := filepath.Join(s.libraryRoot, filepath.FromSlash(song.filePath))
	if file, err := os.Open(path); err == nil {
		metadata, readErr := tag.ReadFrom(file)
		file.Close()
		if readErr == nil {
			add(legacytext.Tag(metadata.Format(), metadata.Lyrics()), model.LyricsSourceEmbedded)
		}
	}
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return found
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.TrimSuffix(name, filepath.Ext(name)) != stem {
			continue
		}
		var source model.LyricsSource
		switch strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")) {
		case "ttml":
			source = model.LyricsSourceSidecarTTML
		case "lys":
			source = model.LyricsSourceSidecarLYS
		case "lrc":
			source = model.LyricsSourceSidecar
		default:
			continue
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(path), name))
		if err != nil {
			continue
		}
		raw := strings.TrimSpace(legacytext.File(data))
		if lines, err := ParseAuto(raw); err == nil && len(lines) > 0 {
			add(raw, source)
		}
	}
	return found
}

func (s *Service) ExtractEmbedded(ctx context.Context, songID string) (model.LyricsDocument, error) {
	song, err := s.song(ctx, songID)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	if song.filePath == "" || song.container == "zip" || s.libraryRoot == "" {
		return model.LyricsDocument{}, errors.New("embedded lyrics are unavailable for this song")
	}
	path := filepath.Join(s.libraryRoot, filepath.FromSlash(song.filePath))
	file, err := os.Open(path)
	if err != nil {
		return model.LyricsDocument{}, err
	}
	metadata, readErr := tag.ReadFrom(file)
	closeErr := file.Close()
	if readErr != nil {
		return model.LyricsDocument{}, readErr
	}
	if closeErr != nil {
		return model.LyricsDocument{}, closeErr
	}
	raw := strings.TrimSpace(legacytext.Tag(metadata.Format(), metadata.Lyrics()))
	if raw == "" {
		return model.LyricsDocument{}, errors.New("no embedded lyrics found")
	}
	return s.storeDocument(ctx, songID, raw, model.LyricsSourceEmbedded, nil)
}

func (s *Service) Save(ctx context.Context, songID string, rawLRC string) error {
	rawLRC = strings.TrimSpace(rawLRC)
	if rawLRC == "" {
		return errors.New("lyrics must not be empty")
	}
	if _, err := ParseAuto(rawLRC); err != nil {
		return err
	}
	source := model.LyricsSourceManual
	if LooksLikeTTML(rawLRC) {
		source = model.LyricsSourceManualTTML
	} else if looksLikeLYS(rawLRC) {
		source = model.LyricsSourceManualLYS
	}
	_, err := s.storeDocument(ctx, songID, rawLRC, source, nil)
	return err
}

func (s *Service) Import(ctx context.Context, songID, sourcePath string) error {
	data, err := os.ReadFile(sourcePath)
	if err != nil {
		return err
	}
	text := legacytext.File(data)
	if strings.TrimSpace(text) == "" {
		return errors.New("lyrics file is empty")
	}
	return s.Save(ctx, songID, text)
}
