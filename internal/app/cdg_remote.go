package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/cdg"
	"github.com/thedavidweng/openkara/internal/model"
)

type remoteCDGObject interface {
	io.ReaderAt
	Size() uint64
	Revision() string
	Close() error
}

type remoteCDGOpenFunc func(context.Context, string) (remoteCDGObject, error)

const (
	remoteCDGCacheMaxBytes = 128 << 20
	remoteCDGCacheMinAge   = 10 * time.Minute
)

func cdgPortablePath(root, absolute string) (string, bool) {
	if root == "" || absolute == "" {
		return "", false
	}
	rel, err := filepath.Rel(root, absolute)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func pruneRemoteCDGCache(cacheDir, keepPath string, maxBytes int64, minAge time.Duration) {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	type cachedFile struct {
		path    string
		size    int64
		modTime time.Time
	}
	files := []cachedFile{}
	var total int64
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".cdg" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, cachedFile{path: filepath.Join(cacheDir, entry.Name()), size: info.Size(), modTime: info.ModTime()})
		total += info.Size()
	}
	if total <= maxBytes {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.Before(files[j].modTime) })
	cutoff := time.Now().Add(-minAge)
	for _, file := range files {
		if total <= maxBytes {
			return
		}
		if file.path == keepPath || file.modTime.After(cutoff) {
			continue
		}
		if err := os.Remove(file.path); err == nil {
			total -= file.size
		}
	}
}

func writeRemoteCDGCache(cacheDir, objectPath, revision string, data []byte) (string, error) {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(objectPath + "\x00" + revision))
	path := filepath.Join(cacheDir, hex.EncodeToString(sum[:])+".cdg")
	tmp, err := os.CreateTemp(cacheDir, ".cdg-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	_, writeErr := tmp.Write(data)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if writeErr == nil {
		writeErr = syncErr
	}
	if writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = os.Remove(tmpName)
		return "", writeErr
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	pruneRemoteCDGCache(cacheDir, path, remoteCDGCacheMaxBytes, remoteCDGCacheMinAge)
	return path, nil
}

func readRemoteCDG(object remoteCDGObject) ([]byte, error) {
	if int64(object.Size()) > cdg.MaxGraphicsBytes {
		return nil, cdg.ErrGraphicsTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(io.NewSectionReader(object, 0, int64(object.Size())), cdg.MaxGraphicsBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > cdg.MaxGraphicsBytes {
		return nil, cdg.ErrGraphicsTooLarge
	}
	return data, nil
}

func materializeRemoteCDG(object remoteCDGObject, cacheDir, objectPath string) (string, error) {
	defer object.Close()
	var data []byte
	var err error
	if strings.EqualFold(filepath.Ext(objectPath), ".zip") {
		data, err = cdg.ExtractCDGZipReader(object, int64(object.Size()))
		if err != nil {
			err = cdg.ZipError{Err: err}
		}
	} else {
		data, err = readRemoteCDG(object)
	}
	if err != nil {
		return "", err
	}
	return writeRemoteCDGCache(cacheDir, objectPath, object.Revision(), data)
}

func resolveCDGPath(ctx context.Context, song model.Song, root string, cloudRemote bool, openRemote remoteCDGOpenFunc, cacheDir string) (string, error) {
	source := ""
	if song.IsMediaGZip() && song.FilePath != nil {
		source = *song.FilePath
	} else if song.CdgPath != nil {
		source = *song.CdgPath
	}
	if source == "" {
		return "", os.ErrNotExist
	}
	if existingRegularFile(&source) || !cloudRemote {
		return source, nil
	}
	objectPath, ok := cdgPortablePath(root, source)
	if !ok {
		return source, nil
	}
	object, err := openRemote(ctx, objectPath)
	if err != nil {
		return "", err
	}
	return materializeRemoteCDG(object, cacheDir, objectPath)
}
