package library

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dhowden/tag"
	"github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/songlang"
)

const languageScanBatch = 100

// languageTags are the names of the language field in ID3v2.2, ID3v2.3 and
// later, Vorbis comments, and iTunes-style custom atoms.
var languageTags = []string{"tla", "tlan", "language"}

func tagLanguages(md tag.Metadata) []string {
	for name, value := range md.Raw() {
		text, ok := value.(string)
		if !ok {
			continue
		}
		for _, known := range languageTags {
			if strings.EqualFold(name, known) {
				return songlang.Parse(text)
			}
		}
	}
	return nil
}

// readTagLanguages is separate from readMetadata, which decodes audio to find
// the duration and is too slow for a whole library.
func readTagLanguages(root *Root, song string) ([]string, error) {
	path := root.Resolve(song)
	var r io.ReadSeeker
	if strings.EqualFold(filepath.Ext(path), ".zip") {
		asset, err := inspectMediaGZip(path)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(asset.audio)
	} else {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	md, err := tag.ReadFrom(r)
	if err != nil {
		return nil, err
	}
	return tagLanguages(md), nil
}

// ScanLanguages finds the languages of songs that are new or have new lyrics.
// It runs in the background and reports whether the library view is out of date.
func (s *Service) ScanLanguages(ctx context.Context) (changed bool, err error) {
	s.languageScan.Lock()
	defer s.languageScan.Unlock()
	defer func() {
		if changed {
			s.InvalidateSongsCache()
		}
	}()
	after := ""
	for {
		root, db, err := s.active()
		if err != nil {
			return changed, err
		}
		scans, err := db.PendingLanguageScans(ctx, after, languageScanBatch)
		if err != nil || len(scans) == 0 {
			return changed, err
		}
		for _, scan := range scans {
			if err := ctx.Err(); err != nil {
				return changed, err
			}
			after = scan.Hash
			var fromTag []string
			if !scan.TagRead {
				found, err := readTagLanguages(root, scan.FilePath)
				// The file of a remote library may not be on this computer yet.
				scan.TagRead = !errors.Is(err, fs.ErrNotExist)
				fromTag = append([]string{}, found...)
			}
			if !scan.TagRead && !scan.NewLyrics {
				continue
			}
			var lines []string
			if scan.Lyrics != "" {
				lines = lyrics.PlainLines(scan.Lyrics)
			}
			if err := db.FinishLanguageScan(ctx, scan, fromTag, songlang.FromLyrics(lines)); err != nil {
				return changed, err
			}
			changed = true
		}
	}
}
