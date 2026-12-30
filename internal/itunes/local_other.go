//go:build !darwin && !js

package itunes

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

func defaultLibraryPaths() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, "Music", "iTunes", "iTunes Music Library.xml"),
		filepath.Join(home, "Music", "Apple Music", "Apple Music Library.xml"),
		filepath.Join(home, "Music", "Music", "Library.xml"),
	}
}

func defaultMediaDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, "Music", "Apple Music", "Media", "Music"),
		filepath.Join(home, "Music", "iTunes", "iTunes Media", "Music"),
		filepath.Join(home, "Music", "Music", "Media", "Music"),
	}
}

func loadLocalLibrary(_ context.Context, customPath string) (*LocalLibrary, error) {
	if strings.TrimSpace(customPath) != "" {
		return loadLocalCustomPath(customPath)
	}
	for _, path := range defaultLibraryPaths() {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			if lib, err := parseLibraryFile(path); err == nil && lib != nil && len(lib.Tracks) > 0 {
				return lib, nil
			}
		}
	}
	for _, dir := range defaultMediaDirs() {
		if lib, err := scanLocalMediaDir(dir); err == nil && lib != nil && len(lib.Tracks) > 0 {
			return lib, nil
		}
	}
	return &LocalLibrary{}, nil
}
