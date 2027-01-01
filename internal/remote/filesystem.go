package remote

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type FileStore struct{ Root string }

func NewFileStore(root string) *FileStore { return &FileStore{Root: root} }
func (s *FileStore) path(objectPath string) (string, error) {
	if err := ValidateObjectPath(strings.TrimSuffix(objectPath, "/")); objectPath != "" && err != nil {
		return "", err
	}
	return filepath.Join(s.Root, filepath.FromSlash(objectPath)), nil
}
func fileRev(size, nano int64) string { return fmt.Sprintf("%x:%x", size, nano) }
func (s *FileStore) Stat(ctx context.Context, objectPath string) (string, int64, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	p, err := s.path(objectPath)
	if err != nil {
		return "", 0, err
	}
	st, err := os.Stat(p)
	if os.IsNotExist(err) {
		return "", 0, ErrNotFound
	}
	if err != nil {
		return "", 0, err
	}
	if st.IsDir() {
		return "", 0, fmt.Errorf("%w: %s is a directory", ErrIntegrity, objectPath)
	}
	return fileRev(st.Size(), st.ModTime().UnixNano()), st.Size(), nil
}
func (s *FileStore) ReadRange(ctx context.Context, objectPath string, off, n int64) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := s.path(objectPath)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if os.IsNotExist(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err = f.Seek(off, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	if n < 0 {
		return f, nil
	}
	return structCloseReader{io.LimitReader(f, n), f}, nil
}

type structCloseReader struct {
	io.Reader
	io.Closer
}

func (s *FileStore) Put(ctx context.Context, objectPath string, r io.Reader, size int64, ifRev string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p, err := s.path(objectPath)
	if err != nil {
		return "", err
	}
	rev, _, statErr := s.Stat(ctx, objectPath)
	exists := statErr == nil
	if statErr != nil && statErr != ErrNotFound {
		return "", statErr
	}
	if (ifRev == "" && exists) || (ifRev != "" && (!exists || rev != ifRev)) {
		return "", ErrConflict
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".openkara-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	n, copyErr := io.Copy(tmp, r)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if err := firstError(copyErr, syncErr, closeErr); err != nil {
		return "", err
	}
	if size >= 0 && n != size {
		return "", fmt.Errorf("%w: short object write", ErrIntegrity)
	}
	// check-then-rename has the same small race as Drive: a writer arriving after Stat is not atomically excluded.
	if ifRev != "" {
		nowRev, _, err := s.Stat(ctx, objectPath)
		if err != nil || nowRev != ifRev {
			return "", ErrConflict
		}
	} else if exists {
		return "", ErrConflict
	}
	if err := os.Rename(tmpName, p); err != nil {
		return "", err
	}
	st, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	return fileRev(st.Size(), st.ModTime().UnixNano()), nil
}
func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
func (s *FileStore) ListDirs(ctx context.Context, objectPath string) ([]Dir, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := s.path(objectPath)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(p)
	if os.IsNotExist(err) {
		return []Dir{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Dir{}
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && !isIgnoredRemotePath(joinListedPath(objectPath, entry.Name())) {
			out = append(out, Dir{Name: entry.Name(), Path: strings.Trim(strings.TrimSuffix(objectPath, "/")+"/"+entry.Name(), "/")})
		}
	}
	return out, nil
}

func (s *FileStore) ListFiles(ctx context.Context, objectPath string, pageSize int, yield func([]ListedFile) error) error {
	if err := validatePrefix(objectPath); err != nil {
		return err
	}
	p, err := s.path(objectPath)
	if err != nil {
		return err
	}
	pageSize = listFilesPageSize(pageSize)
	page := make([]ListedFile, 0, pageSize)
	flush := func() error {
		if len(page) == 0 {
			return nil
		}
		out := append([]ListedFile(nil), page...)
		page = page[:0]
		return yield(out)
	}
	walkErr := filepath.WalkDir(p, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(s.Root, path)
		if err != nil {
			return err
		}
		if isIgnoredRemotePath(filepath.ToSlash(rel)) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		page = append(page, ListedFile{Path: filepath.ToSlash(rel), Size: info.Size(), Revision: fileRev(info.Size(), info.ModTime().UnixNano())})
		if len(page) == pageSize {
			return flush()
		}
		return nil
	})
	if os.IsNotExist(walkErr) {
		return ErrNotFound
	}
	if walkErr != nil {
		return walkErr
	}
	return flush()
}

func (s *FileStore) Delete(ctx context.Context, objectPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if objectPath == "" {
		return s.DeleteFolderIfEmpty(ctx, objectPath)
	}
	p, err := s.path(objectPath)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *FileStore) DeleteFolderIfEmpty(ctx context.Context, objectPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := s.path(objectPath)
	if err != nil {
		return err
	}
	if objectPath == "" {
		p = s.Root
	}
	if err := os.Remove(p); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		if entries, readErr := os.ReadDir(p); readErr == nil && len(entries) != 0 {
			return nil
		}
		return err
	}
	return nil
}
