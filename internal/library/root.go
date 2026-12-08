package library

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const markerFilename = ".openkara-library"
const markerIdentifier = "com.openkara.library"

type libraryMarker struct {
	Version    int    `json:"version"`
	CreatedAt  int64  `json:"created_at"`
	Identifier string `json:"identifier"`
}

type Root struct{ path string }

func CreateRoot(path string) (*Root, error) {
	marker := filepath.Join(path, markerFilename)
	if _, err := os.Stat(marker); err == nil {
		return nil, fmt.Errorf("library marker already exists at %s", marker)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, dir := range []string{"", "media", "media-g", "stems", "artwork"} {
		if err := os.MkdirAll(filepath.Join(path, dir), 0o755); err != nil {
			return nil, err
		}
	}
	m := libraryMarker{Version: 1, CreatedAt: time.Now().Unix(), Identifier: markerIdentifier}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(marker, append(b, '\n'), 0o644); err != nil {
		return nil, err
	}
	return &Root{path: filepath.Clean(path)}, nil
}
func OpenRoot(path string) (*Root, error) {
	marker := filepath.Join(path, markerFilename)
	b, err := os.ReadFile(marker)
	if err != nil {
		return nil, err
	}
	var m libraryMarker
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("invalid library marker: %w", err)
	}
	if m.Version != 1 || m.Identifier != markerIdentifier {
		return nil, errors.New("unsupported library marker")
	}
	for _, dir := range []string{"media", "media-g", "stems", "artwork"} {
		if err := os.MkdirAll(filepath.Join(path, dir), 0o755); err != nil {
			return nil, err
		}
	}
	return &Root{path: filepath.Clean(path)}, nil
}
func CreateOrOpenRoot(path string) (*Root, error) {
	r, e := OpenRoot(path)
	if e == nil {
		return r, nil
	}
	return CreateRoot(path)
}
func (r *Root) Path() string   { return r.path }
func (r *Root) DBPath() string { return filepath.Join(r.path, "openkara.db") }
func (r *Root) MediaPath(hash, ext string) string {
	return filepath.Join(r.path, "media", hash+"."+ext)
}
func (r *Root) MediaGAudioPath(hash, ext string) string {
	return filepath.Join(r.path, "media-g", hash+"."+ext)
}
func (r *Root) MediaGCDGPath(hash string) string {
	return filepath.Join(r.path, "media-g", hash+".cdg")
}
func (r *Root) MediaGZipPath(hash string) string {
	return filepath.Join(r.path, "media-g", hash+".zip")
}
func (r *Root) ArtworkPath(name string) string { return filepath.Join(r.path, "artwork", name) }
func (r *Root) Resolve(portable string) string {
	return filepath.Join(r.path, filepath.FromSlash(portable))
}
func (r *Root) IsInside(path string) bool {
	rel, err := filepath.Rel(r.path, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func (r *Root) ToRelative(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(r.path, abs)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path %s is outside library root", path)
	}
	return filepath.ToSlash(rel), nil
}
