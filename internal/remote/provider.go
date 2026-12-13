package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

var (
	ErrNotFound     = errors.New("remote object not found")
	ErrConflict     = errors.New("remote object conflict")
	ErrAuthRequired = errors.New("remote authorization required")
	ErrIntegrity    = errors.New("remote integrity check failed")
	ErrChoiceNeeded = errors.New("remote choice needed")
)

type tokenProvider interface {
	token(ctx context.Context) (string, error)
}

type staticTokenProvider string

func (s staticTokenProvider) token(context.Context) (string, error) { return string(s), nil }

type Dir struct {
	Name string
	Path string
}

// ListedFile is one regular file below a remote folder. Path is relative to
// the store root and uses slashes.
type ListedFile struct {
	Path     string
	Size     int64
	Revision string
}

const defaultListFilesPageSize = 256

func listFilesPageSize(size int) int {
	if size > 0 {
		return size
	}
	return defaultListFilesPageSize
}

// Store is the revision-checked object boundary shared by cloud providers and synced folders.
type Store interface {
	Stat(ctx context.Context, path string) (rev string, size int64, err error)
	ReadRange(ctx context.Context, path string, off, n int64) (io.ReadCloser, error)
	Put(ctx context.Context, path string, r io.Reader, size int64, ifRev string) (newRev string, err error)
	ListDirs(ctx context.Context, path string) ([]Dir, error)
	// ListFiles streams regular files below folder recursively in pages. The
	// page size is a best-effort maximum because some providers batch folders
	// and files differently.
	ListFiles(ctx context.Context, folder string, pageSize int, yield func([]ListedFile) error) error
}

func ValidateObjectPath(path string) error {
	if path == "" || strings.ContainsAny(path, "\\\x00") {
		return fmt.Errorf("%w: invalid repository object path %q", ErrIntegrity, path)
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("%w: invalid repository object path %q", ErrIntegrity, path)
		}
	}
	return nil
}
func validatePrefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	return ValidateObjectPath(strings.TrimSuffix(prefix, "/"))
}
func cleanRootPath(root, fallback string) string {
	root = strings.Trim(strings.TrimSpace(root), "/")
	if root == "" {
		root = slugify(fallback)
	}
	return "/" + root
}
func httpClientOrDefault(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return http.DefaultClient
}
func doAuthorized(ctx context.Context, client *http.Client, tokens tokenProvider, method, url string, body io.Reader, headers map[string]string) (*http.Response, error) {
	if tokens == nil {
		return nil, ErrAuthRequired
	}
	token, err := tokens.token(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	return httpClientOrDefault(client).Do(req)
}
func doJSON(ctx context.Context, client *http.Client, tokens tokenProvider, method, url string, payload any, headers map[string]string) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	merged := map[string]string{"Content-Type": "application/json"}
	for key, value := range headers {
		merged[key] = value
	}
	return doAuthorized(ctx, client, tokens, method, url, body, merged)
}
func mapHTTPStatusError(resp *http.Response, service string) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	message := strings.TrimSpace(string(body))
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	if strings.Contains(message, "not_found") || resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusPreconditionFailed || strings.Contains(message, "conflict") || strings.Contains(message, "incorrect_revision") {
		return ErrConflict
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w: %s status %d: %s", ErrAuthRequired, service, resp.StatusCode, message)
	}
	return fmt.Errorf("%s request failed with status %d: %s", service, resp.StatusCode, message)
}
func rangeHeader(off, n int64) map[string]string {
	if n > 0 {
		return map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", off, off+n-1)}
	}
	if n < 0 && off != 0 {
		return map[string]string{"Range": fmt.Sprintf("bytes=%d-", off)}
	}
	return nil
}
func emptyRangeReader() io.ReadCloser { return io.NopCloser(bytes.NewReader(nil)) }

func readAllStore(r io.Reader, size int64) ([]byte, error) {
	if size >= 0 {
		data, err := io.ReadAll(io.LimitReader(r, size+1))
		if err == nil && int64(len(data)) != size {
			err = fmt.Errorf("%w: short object write", ErrIntegrity)
		}
		return data, err
	}
	return io.ReadAll(r)
}

const (
	driveAPIBase    = "https://www.googleapis.com"
	driveUploadBase = "https://www.googleapis.com"
)

func firstNonempty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
func writeFileAtomic(path string, data []byte, mode uint32) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, os.FileMode(mode)); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
