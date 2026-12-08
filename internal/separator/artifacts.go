package separator

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxDownloadBytes        = 4 << 30
	maxArchiveMembers       = 512
	maxArchiveExpandedBytes = 2 << 30
)

type ArchiveKind int

const (
	ArchiveTarGz ArchiveKind = iota + 1
	ArchiveZip
)

func ArchiveKindForFilename(name string) (ArchiveKind, error) {
	if strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz") {
		return ArchiveTarGz, nil
	}
	if strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".nupkg") || strings.HasSuffix(name, ".whl") {
		return ArchiveZip, nil
	}
	return 0, fmt.Errorf("unsupported archive format for %s", name)
}

func uniqueTempPath(dir, stem string) string {
	return filepath.Join(dir, fmt.Sprintf("%s.download.%d.tmp", stem, time.Now().UnixNano()))
}

func DownloadVerifiedToTemp(ctx context.Context, client HTTPClient, url string, expectedSize uint64, expectedSHA256, stagingDir string, progress func(uint64, *uint64)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	var last error
	for attempt := 0; attempt < 5; attempt++ {
		path, err := downloadVerifiedToTempOnce(ctx, client, url, expectedSize, expectedSHA256, stagingDir, progress)
		if err == nil {
			return path, nil
		}
		last = err
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	return "", last
}

func downloadVerifiedToTempOnce(ctx context.Context, client HTTPClient, url string, expectedSize uint64, expectedSHA256, stagingDir string, progress func(uint64, *uint64)) (string, error) {
	if expectedSize == 0 || expectedSize > maxDownloadBytes {
		return "", fmt.Errorf("artifact declares unacceptable size %d", expectedSize)
	}
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("artifact download HTTP %s", resp.Status)
	}
	tmp := uniqueTempPath(stagingDir, "artifact")
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	h := sha256.New()
	buf := make([]byte, 64*1024)
	var got uint64
	total := expectedSize
	if progress != nil {
		progress(0, &total)
	}
	lastEmit := time.Now()
	for {
		n, er := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				return "", err
			}
			_, _ = h.Write(buf[:n])
			got += uint64(n)
			if got > expectedSize {
				return "", errors.New("artifact exceeded declared size")
			}
			if progress != nil && time.Since(lastEmit) >= 150*time.Millisecond {
				progress(got, &total)
				lastEmit = time.Now()
			}
		}
		if er == io.EOF {
			break
		}
		if er != nil {
			return "", er
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if got != expectedSize {
		return "", fmt.Errorf("artifact truncated: got %d want %d", got, expectedSize)
	}
	if actual := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(actual, expectedSHA256) {
		return "", fmt.Errorf("artifact digest mismatch: got %s want %s", actual, expectedSHA256)
	}
	if progress != nil {
		progress(got, &total)
	}
	ok = true
	return tmp, nil
}

func sanitizeMemberPath(raw string) (string, error) {
	raw = strings.ReplaceAll(raw, "\\", "/")
	if raw == "" || strings.HasPrefix(raw, "/") || strings.Contains(raw, ":") {
		return "", fmt.Errorf("archive member %q is not a safe relative path", raw)
	}
	parts := strings.Split(raw, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", fmt.Errorf("archive member %q attempts traversal", raw)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return "", errors.New("archive member has empty path")
	}
	return strings.Join(out, "/"), nil
}

type archiveMember struct {
	path    string
	data    []byte
	link    string
	symlink bool
}

func collectTarGz(path string) ([]archiveMember, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var out []archiveMember
	var expanded uint64
	for {
		h, er := tr.Next()
		if er == io.EOF {
			break
		}
		if er != nil {
			return nil, er
		}
		if h.FileInfo().IsDir() {
			continue
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeSymlink {
			if h.Typeflag == tar.TypeLink {
				return nil, errors.New("archive contains hard link")
			}
			continue
		}
		p, er := sanitizeMemberPath(h.Name)
		if er != nil {
			return nil, er
		}
		if len(out)+1 > maxArchiveMembers {
			return nil, errors.New("archive exceeds member count limit")
		}
		m := archiveMember{path: p}
		if h.Typeflag == tar.TypeSymlink {
			m.symlink = true
			m.link = h.Linkname
		} else {
			if h.Size < 0 || uint64(h.Size) > maxArchiveExpandedBytes-expanded {
				return nil, errors.New("archive exceeds expanded size limit")
			}
			m.data, er = io.ReadAll(io.LimitReader(tr, int64(h.Size)+1))
			if er != nil {
				return nil, er
			}
			if int64(len(m.data)) != h.Size {
				return nil, errors.New("archive member size mismatch")
			}
			expanded += uint64(len(m.data))
		}
		out = append(out, m)
	}
	return out, nil
}

func collectZip(path string) ([]archiveMember, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	var out []archiveMember
	var expanded uint64
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		p, er := sanitizeMemberPath(zf.Name)
		if er != nil {
			return nil, er
		}
		if len(out)+1 > maxArchiveMembers {
			return nil, errors.New("archive exceeds member count limit")
		}
		if zf.UncompressedSize64 > maxArchiveExpandedBytes-expanded {
			return nil, errors.New("archive exceeds expanded size limit")
		}
		rc, er := zf.Open()
		if er != nil {
			return nil, er
		}
		data, er := io.ReadAll(io.LimitReader(rc, int64(zf.UncompressedSize64)+1))
		_ = rc.Close()
		if er != nil {
			return nil, er
		}
		if uint64(len(data)) != zf.UncompressedSize64 {
			return nil, errors.New("zip member expands past declared size")
		}
		expanded += uint64(len(data))
		m := archiveMember{path: p, data: data}
		if zf.FileInfo().Mode()&os.ModeSymlink != 0 {
			m.symlink = true
			m.link = string(data)
			m.data = nil
		}
		out = append(out, m)
	}
	return out, nil
}

func stripSharedRoot(members []archiveMember) []archiveMember {
	if len(members) == 0 {
		return members
	}
	root := ""
	for _, m := range members {
		parts := strings.Split(m.path, "/")
		if len(parts) < 2 {
			return members
		}
		if root == "" {
			root = parts[0]
		} else if root != parts[0] {
			return members
		}
	}
	out := make([]archiveMember, len(members))
	for i, m := range members {
		m.path = strings.TrimPrefix(m.path, root+"/")
		out[i] = m
	}
	return out
}

func safeLinkTarget(link, target string) (string, error) {
	base := strings.Split(filepath.ToSlash(filepath.Dir(link)), "/")
	if base[0] == "." {
		base = nil
	}
	for _, p := range strings.Split(strings.ReplaceAll(target, "\\", "/"), "/") {
		if p == "" || p == "." {
			continue
		}
		if p == ":" || strings.Contains(p, ":") {
			return "", errors.New("invalid archive link target")
		}
		if p == ".." {
			if len(base) == 0 {
				return "", errors.New("archive link escapes extraction directory")
			}
			base = base[:len(base)-1]
		} else {
			base = append(base, p)
		}
	}
	if len(base) == 0 {
		return "", errors.New("archive link target is empty")
	}
	return strings.Join(base, "/"), nil
}

func extractArchive(path string, kind ArchiveKind, dest string, stripRoot bool) ([]string, error) {
	if st, err := os.Lstat(dest); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("archive extraction directory is a symlink")
		}
		entries, _ := os.ReadDir(dest)
		if len(entries) > 0 {
			return nil, errors.New("archive extraction directory must be empty")
		}
	} else if err := os.MkdirAll(dest, 0o755); err != nil {
		return nil, err
	}
	var members []archiveMember
	var err error
	if kind == ArchiveTarGz {
		members, err = collectTarGz(path)
	} else {
		members, err = collectZip(path)
	}
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, errors.New("archive contains no files")
	}
	if stripRoot {
		members = stripSharedRoot(members)
	}
	seen := map[string]archiveMember{}
	for _, m := range members {
		if _, dup := seen[m.path]; dup {
			return nil, fmt.Errorf("archive contains duplicate path %s", m.path)
		}
		seen[m.path] = m
	}
	for _, m := range members {
		for parent := filepath.Dir(m.path); parent != "." && parent != "/"; parent = filepath.Dir(parent) {
			if _, bad := seen[filepath.ToSlash(parent)]; bad {
				return nil, fmt.Errorf("archive member has file as parent %s", parent)
			}
		}
	}
	var written []string
	for _, m := range members {
		full := filepath.Join(dest, filepath.FromSlash(m.path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return nil, err
		}
		if m.symlink {
			resolved, er := safeLinkTarget(m.path, m.link)
			if er != nil {
				return nil, er
			}
			target, ok := seen[resolved]
			if !ok || target.symlink {
				return nil, errors.New("archive link target is not a file in archive")
			}
			if er := os.WriteFile(full, target.data, 0o755); er != nil {
				return nil, er
			} // materialize links: same bytes, no escape possible
		} else if er := os.WriteFile(full, m.data, 0o644); er != nil {
			return nil, er
		}
		written = append(written, m.path)
	}
	return written, nil
}
func ExtractArchiveSafely(p string, k ArchiveKind, d string) ([]string, error) {
	return extractArchive(p, k, d, true)
}
func ExtractArchivePreservingRoot(p string, k ArchiveKind, d string) ([]string, error) {
	return extractArchive(p, k, d, false)
}

func VerifyExtractedFiles(dest string, declared map[string]CatalogFileDigest, extracted []string) ([]InstalledFileRecord, error) {
	set := map[string]bool{}
	for _, p := range extracted {
		set[filepath.ToSlash(p)] = true
	}
	out := make([]InstalledFileRecord, 0, len(declared))
	for p, d := range declared {
		if !set[p] {
			return nil, fmt.Errorf("archive is missing declared file %s", p)
		}
		full := filepath.Join(dest, filepath.FromSlash(p))
		st, er := os.Stat(full)
		if er != nil {
			return nil, er
		}
		if uint64(st.Size()) != d.Size {
			return nil, fmt.Errorf("extracted file %s size mismatch", p)
		}
		sum, er := sha256File(full)
		if er != nil {
			return nil, er
		}
		if !strings.EqualFold(sum, d.SHA256) {
			return nil, fmt.Errorf("extracted file %s digest mismatch", p)
		}
		out = append(out, InstalledFileRecord{Path: p, Size: d.Size, SHA256: d.SHA256})
	}
	return out, nil
}
