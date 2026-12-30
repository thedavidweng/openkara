package library

import (
	"bytes"
	"context"
	"io"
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
// the duration and is too slow for a whole library. An unopened file can be
// readable later: a remote library may not have it on this computer yet.
func readTagLanguages(root *Root, song string) (languages []string, opened bool) {
	path := root.Resolve(song)
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	var r io.ReadSeeker = f
	if strings.EqualFold(filepath.Ext(path), ".zip") {
		asset, err := inspectMediaGZip(path)
		if err != nil {
			return nil, true
		}
		r = bytes.NewReader(asset.audio)
	}
	md, err := tag.ReadFrom(r)
	if err != nil {
		return nil, true
	}
	return tagLanguages(md), true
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
				if fromTag, scan.TagRead = readTagLanguages(root, scan.FilePath); fromTag == nil {
					fromTag = []string{}
				}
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
