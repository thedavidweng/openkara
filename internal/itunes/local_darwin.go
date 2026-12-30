//go:build darwin

package itunes

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func defaultLibraryPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, "Music", "Music", "Library.xml"),
		filepath.Join(home, "Music", "iTunes", "iTunes Music Library.xml"),
		filepath.Join(home, "Music", "iTunes", "iTunes Library.xml"),
	}
}

func defaultMediaDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, "Music", "Music", "Media.localized", "Music"),
		filepath.Join(home, "Music", "Music", "Media", "Music"),
		filepath.Join(home, "Music", "iTunes", "iTunes Media", "Music"),
	}
}

// loadLocalLibrary reads an explicit XML/directory path first, then Apple's
// native iTunesLibrary.framework when bundled with NSAppleMusicUsageDescription,
// then standard iTunes/Music XML exports, then a live macOS Music.app snapshot
// when running, and finally scans the standard local Music media folders.
func loadLocalLibrary(ctx context.Context, customPath string) (*LocalLibrary, error) {
	if strings.TrimSpace(customPath) != "" {
		return loadLocalCustomPath(customPath)
	}
	var native *LocalLibrary
	if lib, ok := loadMacOSITLibrary(); ok && lib != nil && (len(lib.Tracks) > 0 || len(lib.CloudItems) > 0) {
		if len(lib.Tracks) > 0 {
			return lib, nil
		}
		native = lib
	}
	if lib, ok, err := loadLocalLibraryXML(""); err == nil && ok && lib != nil && len(lib.Tracks) > 0 {
		return mergeNativeCloudLibrary(native, lib), nil
	}
	if lib, err := loadMacOSMusicAppLibrary(ctx); err == nil && lib != nil && len(lib.Tracks) > 0 {
		return mergeNativeCloudLibrary(native, lib), nil
	}
	for _, dir := range defaultMediaDirs() {
		if lib, err := scanLocalMediaDir(dir); err == nil && lib != nil && len(lib.Tracks) > 0 {
			return mergeNativeCloudLibrary(native, lib), nil
		}
	}
	if native != nil {
		return native, nil
	}
	return &LocalLibrary{}, nil
}

func mergeNativeCloudLibrary(native, local *LocalLibrary) *LocalLibrary {
	if native == nil {
		return local
	}
	merged := *native
	merged.Tracks = append(append([]LocalTrack{}, native.Tracks...), local.Tracks...)
	merged.Playlists = append(append([]LocalPlaylist{}, native.Playlists...), local.Playlists...)
	return &merged
}

func loadLocalLibraryXML(customPath string) (*LocalLibrary, bool, error) {
	if strings.TrimSpace(customPath) != "" {
		lib, err := parseLibraryFile(strings.TrimSpace(customPath))
		return lib, true, err
	}
	for _, path := range defaultLibraryPaths() {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			lib, err := parseLibraryFile(path)
			if err == nil && lib != nil && len(lib.Tracks) > 0 {
				return lib, true, nil
			}
		}
	}
	return nil, false, nil
}

const macOSMusicJXAScript = `
(() => {
  const sys = Application("System Events");
  if (!sys.processes.byName("Music").exists()) {
    return JSON.stringify({ tracks: [], playlists: [] });
  }
  const app = Application("Music");
  const tracks = [];
  const trackById = {};
  for (const t of app.fileTracks()) {
    try {
      const cloud = String(t.cloudStatus() || "").toLowerCase();
      if (cloud === "subscription") continue;
      const loc = t.location();
      if (!loc) continue;
      const p = loc.toString();
      const id = String(t.persistentID() || t.databaseID());
      const item = {
        id,
        title: String(t.name() || ""),
        artist: String(t.artist() || ""),
        album: String(t.album() || ""),
        duration_ms: Math.round(Number(t.duration() || 0) * 1000),
        year: Number(t.year() || 0),
        path: p,
        kind: String(t.kind() || ""),
        bit_rate: Number(t.bitRate() || 0) * 1000,
        lyrics: String(t.lyrics() || "")
      };
      tracks.push(item);
      trackById[id] = true;
    } catch (_) {}
  }
  const playlists = [];
  for (const pl of app.userPlaylists()) {
    try {
      if (pl.specialKind && String(pl.specialKind()) !== "none") continue;
      const ids = [];
      for (const t of pl.tracks()) {
        try {
          const tid = String(t.persistentID() || t.databaseID());
          if (trackById[tid]) ids.push(tid);
        } catch (_) {}
      }
      if (ids.length > 0) {
        playlists.push({
          id: String(pl.persistentID() || pl.id()),
          name: String(pl.name() || ""),
          track_ids: ids
        });
      }
    } catch (_) {}
  }
  return JSON.stringify({ tracks, playlists });
})()
`

func loadMacOSMusicAppLibrary(ctx context.Context) (*LocalLibrary, error) {
	runCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "/usr/bin/osascript", "-l", "JavaScript", "-e", macOSMusicJXAScript).Output()
	if err != nil {
		// Automation access denied or Music unavailable: return empty local library
		// rather than breaking the source when iCloud may still be signed in.
		return &LocalLibrary{}, nil
	}
	var payload struct {
		Tracks []struct {
			ID         string `json:"id"`
			Title      string `json:"title"`
			Artist     string `json:"artist"`
			Album      string `json:"album"`
			DurationMS uint64 `json:"duration_ms"`
			Year       uint32 `json:"year"`
			Path       string `json:"path"`
			Kind       string `json:"kind"`
			BitRate    uint32 `json:"bit_rate"`
			Lyrics     string `json:"lyrics"`
		} `json:"tracks"`
		Playlists []struct {
			ID       string   `json:"id"`
			Name     string   `json:"name"`
			TrackIDs []string `json:"track_ids"`
		} `json:"playlists"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return &LocalLibrary{}, nil
	}
	lib := &LocalLibrary{}
	allowed := map[string]bool{}
	for _, t := range payload.Tracks {
		ext, ok := isUnencryptedLocalAudio(t.Kind, t.Path, false, false)
		if !ok {
			continue
		}
		allowed[t.ID] = true
		lib.Tracks = append(lib.Tracks, LocalTrack{
			ID:           t.ID,
			PersistentID: t.ID,
			Title:        t.Title,
			Artist:       t.Artist,
			Album:        t.Album,
			DurationMS:   t.DurationMS,
			Year:         t.Year,
			FilePath:     t.Path,
			Extension:    ext,
			Kind:         t.Kind,
			BitRate:      t.BitRate,
			Lyrics:       t.Lyrics,
		})
	}
	for _, pl := range payload.Playlists {
		var ids []string
		for _, id := range pl.TrackIDs {
			if allowed[id] {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 && strings.TrimSpace(pl.Name) != "" {
			lib.Playlists = append(lib.Playlists, LocalPlaylist{ID: pl.ID, Name: pl.Name, TrackIDs: ids})
		}
	}
	return lib, nil
}
