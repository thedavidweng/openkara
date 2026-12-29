//go:build !js

package itunes

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dhowden/tag"
)

const maxScannedLocalTracks = 25000

func scanLocalMediaDir(root string) (*LocalLibrary, error) {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, err
	}
	lib := &LocalLibrary{}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if len(lib.Tracks) >= maxScannedLocalTracks {
			return filepath.SkipAll
		}
		ext, ok := isUnencryptedLocalAudio("", path, false, false)
		if !ok {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			rel = path
		}
		sum := sha256.Sum256([]byte(filepath.ToSlash(rel)))
		id := hex.EncodeToString(sum[:12])

		tr := LocalTrack{
			ID:           id,
			PersistentID: id,
			Title:        strings.TrimSuffix(name, filepath.Ext(name)),
			FilePath:     path,
			Extension:    ext,
		}
		if fi, statErr := d.Info(); statErr == nil && fi.Size() > 0 {
			tr.SizeBytes = uint64(fi.Size())
		}
		if f, openErr := os.Open(path); openErr == nil {
			if meta, tagErr := tag.ReadFrom(f); tagErr == nil && meta != nil {
				if title := strings.TrimSpace(meta.Title()); title != "" {
					tr.Title = title
				}
				tr.Artist = strings.TrimSpace(meta.Artist())
				tr.Album = strings.TrimSpace(meta.Album())
				if year := meta.Year(); year > 0 {
					tr.Year = uint32(year)
				}
				if lyr := strings.TrimSpace(meta.Lyrics()); lyr != "" {
					tr.Lyrics = lyr
				}
			}
			_ = f.Close()
		}
		// Infer artist/album from standard iTunes Artist/Album/Track layout when tags are empty.
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if tr.Artist == "" && len(parts) >= 3 {
			tr.Artist = parts[len(parts)-3]
		}
		if tr.Album == "" && len(parts) >= 2 {
			tr.Album = parts[len(parts)-2]
		}
		lib.Tracks = append(lib.Tracks, tr)
		return nil
	})
	sort.Slice(lib.Tracks, func(i, j int) bool {
		if lib.Tracks[i].Artist != lib.Tracks[j].Artist {
			return lib.Tracks[i].Artist < lib.Tracks[j].Artist
		}
		if lib.Tracks[i].Album != lib.Tracks[j].Album {
			return lib.Tracks[i].Album < lib.Tracks[j].Album
		}
		return lib.Tracks[i].Title < lib.Tracks[j].Title
	})
	return lib, nil
}

func loadLocalCustomPath(customPath string) (*LocalLibrary, error) {
	p := strings.TrimSpace(customPath)
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return scanLocalMediaDir(p)
	}
	return parseLibraryFile(p)
}

func readEmbeddedTagLyrics(filePath string) string {
	if filePath == "" {
		return ""
	}
	f, err := os.Open(filePath)
	if err != nil {
		return ""
	}
	defer f.Close()
	meta, err := tag.ReadFrom(f)
	if err != nil || meta == nil {
		return ""
	}
	return strings.TrimSpace(meta.Lyrics())
}
