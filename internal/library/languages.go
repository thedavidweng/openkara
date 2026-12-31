package library

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/dhowden/tag"
	"github.com/thedavidweng/openkara/internal/cache"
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
		asset, err := inspectMediaGZipAudio(path)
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

func scanSongLanguage(root *Root, scan cache.LanguageScan) (cache.LanguageScanResult, bool) {
	var fromTag []string
	if !scan.TagRead {
		if fromTag, scan.TagRead = readTagLanguages(root, scan.FilePath); fromTag == nil {
			fromTag = []string{}
		}
	}
	if !scan.TagRead && !scan.NewLyrics {
		return cache.LanguageScanResult{Scan: scan}, false
	}
	var lines []string
	if scan.Lyrics != "" {
		lines = lyrics.PlainLines(scan.Lyrics)
	}
	return cache.LanguageScanResult{
		Scan:   scan,
		Tag:    fromTag,
		Lyrics: songlang.FromLyrics(lines),
	}, true
}

// ScanSongLanguage scans a single song when its lyrics or tag need language
// detection, without scanning the full songs table.
func (s *Service) ScanSongLanguage(ctx context.Context, hash string) (changed bool, err error) {
	if hash == "" {
		return false, nil
	}
	s.languageScan.Lock()
	defer s.languageScan.Unlock()
	defer func() {
		if changed {
			s.InvalidateSongsCache()
		}
	}()
	root, db, err := s.active()
	if err != nil {
		return false, err
	}
	scan, ok, err := db.PendingLanguageScan(ctx, hash)
	if err != nil || !ok {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	res, ok := scanSongLanguage(root, scan)
	if !ok {
		return false, nil
	}
	if err := db.FinishLanguageScan(ctx, res.Scan, res.Tag, res.Lyrics); err != nil {
		return false, err
	}
	return true, nil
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
	var checkedDB *cache.DB
	var token cache.LanguageScanToken
	after := ""
	skippedUnread := false
	for {
		root, db, err := s.active()
		if err != nil {
			return changed, err
		}
		if db != checkedDB {
			clean, err := db.LanguageScanClean(ctx)
			if err != nil {
				return changed, err
			}
			if clean {
				return changed, nil
			}
			token, err = db.BeginLanguageScanCheck(ctx)
			if err != nil {
				return changed, err
			}
			checkedDB = db
			after = ""
			skippedUnread = false
		}
		scans, err := db.PendingLanguageScans(ctx, after, languageScanBatch)
		if err != nil {
			return changed, err
		}
		if len(scans) == 0 {
			if !skippedUnread {
				if err := db.MarkLanguageScanClean(ctx, token); err != nil {
					return changed, err
				}
			}
			return changed, nil
		}
		results := make([]cache.LanguageScanResult, 0, len(scans))
		for _, scan := range scans {
			if err := ctx.Err(); err != nil {
				return changed, err
			}
			after = scan.Hash
			res, ok := scanSongLanguage(root, scan)
			if !res.Scan.TagRead {
				skippedUnread = true
			}
			if !ok {
				continue
			}
			results = append(results, res)
		}
		if len(results) > 0 {
			if err := db.FinishLanguageScans(ctx, results); err != nil {
				return changed, err
			}
			changed = true
		}
	}
}
