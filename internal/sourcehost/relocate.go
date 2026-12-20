package sourcehost

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var ErrRelocating = errors.New("streaming sources are being relocated")

func (h *Host) DataRoot() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.dataRoot
}

// MoveDataRoot stops plugin runtimes, then either adopts an existing target or
// copies the current data root to target, verifies the copy, and removes the
// old root. Package paths in host state are rewritten to the new root.
func (h *Host) MoveDataRoot(target string, adoptExisting bool) error {
	target = filepath.Clean(target)
	h.mu.Lock()
	if h.relocating {
		h.mu.Unlock()
		return ErrRelocating
	}
	if h.dataRoot == target {
		h.mu.Unlock()
		return nil
	}
	h.relocating = true
	oldRoot := h.dataRoot
	runtimes := make([]*pluginRuntime, 0, len(h.runtimes))
	for _, p := range h.runtimes {
		runtimes = append(runtimes, p)
	}
	h.runtimes = map[string]*pluginRuntime{}
	h.bumpAllSourceGenerationsLocked()
	h.mu.Unlock()

	for _, p := range runtimes {
		p.closeAndWait()
	}

	h.mu.Lock()
	defer func() {
		h.relocating = false
		h.mu.Unlock()
	}()
	targetExists := dirExists(target)
	switch {
	case adoptExisting && targetExists:
		// A second Mac adopts the shared copy. Its previous local data is left alone.
	case targetExists:
		if err := os.RemoveAll(target); err != nil {
			return err
		}
		fallthrough
	default:
		if err := copyTreeVerified(oldRoot, target); err != nil {
			return err
		}
		if err := os.RemoveAll(oldRoot); err != nil {
			return fmt.Errorf("remove old streaming sources root: %w", err)
		}
	}
	h.dataRoot = target
	for _, dir := range []string{"packages", "source-storage"} {
		if err := os.MkdirAll(filepath.Join(target, dir), 0o755); err != nil {
			return err
		}
	}
	if err := h.load(); err != nil {
		return err
	}
	if !adoptExisting || !targetExists {
		for id, source := range h.state.Sources {
			if source.Active == nil {
				continue
			}
			if rel, err := filepath.Rel(oldRoot, source.Active.PackageDir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				source.Active.PackageDir = filepath.Join(target, rel)
				h.state.Sources[id] = source
			}
		}
	}
	return h.saveLocked()
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

type treeFile struct {
	size int64
	hash string
	link string
}

func scanTree(root string) (map[string]treeFile, error) {
	out := map[string]treeFile{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." || entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		item := treeFile{size: info.Size()}
		if info.Mode()&os.ModeSymlink != 0 {
			item.link, err = os.Readlink(path)
			if err != nil {
				return err
			}
		} else if info.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			h := sha256.New()
			_, copyErr := io.Copy(h, f)
			closeErr := f.Close()
			if err := errors.Join(copyErr, closeErr); err != nil {
				return err
			}
			item.hash = hex.EncodeToString(h.Sum(nil))
		} else {
			return fmt.Errorf("unsupported file type in streaming sources: %s", path)
		}
		out[rel] = item
		return nil
	})
	return out, err
}

func copyTreeVerified(src, dst string) error {
	before, err := scanTree(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for rel, item := range before {
		from, to := filepath.Join(src, rel), filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if item.link != "" {
			_ = os.Remove(to)
			if err := os.Symlink(item.link, to); err != nil {
				return err
			}
			continue
		}
		in, err := os.Open(from)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err == nil {
			_, err = io.Copy(out, in)
		}
		closeIn := in.Close()
		if out != nil {
			err = errors.Join(err, out.Sync(), out.Close())
		}
		if err = errors.Join(err, closeIn); err != nil {
			return err
		}
	}
	after, err := scanTree(dst)
	if err != nil {
		return err
	}
	if len(after) != len(before) {
		return fmt.Errorf("verify streaming sources copy: copied %d of %d files", len(after), len(before))
	}
	for rel, want := range before {
		if after[rel] != want {
			return fmt.Errorf("verify streaming sources copy: %s differs", rel)
		}
	}
	return nil
}
