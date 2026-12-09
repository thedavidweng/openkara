package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

var (
	ErrNotFound           = errors.New("remote object not found")
	ErrConflict           = errors.New("remote object conflict")
	ErrProviderCapability = errors.New("remote provider capability unavailable")
	ErrAuthRequired       = errors.New("remote authorization required")
	ErrIntegrity          = errors.New("remote integrity check failed")
	ErrRemoteContention   = errors.New("remote repository contention")
	ErrUnmergeable        = errors.New("remote snapshot cannot be merged")
)

// ObjectMeta is the provider-visible identity of one immutable remote object.
// Revision is opaque and provider-specific; it is only ever compared for
// equality and passed back to PutCAS.
type ObjectMeta struct {
	Size           uint64
	Revision, ETag string
	ModifiedAtMS   int64
}

// ListedObject is one object below a remote repository prefix.
type ListedObject struct {
	Path string
	Meta ObjectMeta
}

// StorageProvider is the byte-level repository storage boundary. Paths are
// repository-relative, use '/', and are validated before they reach a network
// provider. PutImmutable never replaces an existing object. PutCAS replaces an
// object only when its current revision equals expectedRevision; a nil
// expected revision means the object must be absent (create-if-absent).
type StorageProvider interface {
	List(ctx context.Context, prefix string) ([]ListedObject, error)
	Get(ctx context.Context, path string) ([]byte, ObjectMeta, error)
	GetRange(ctx context.Context, path string, offset, length uint64) ([]byte, ObjectMeta, error)
	PutImmutable(ctx context.Context, path string, data []byte) (ObjectMeta, error)
	PutCAS(ctx context.Context, path string, data []byte, expectedRevision *string) (ObjectMeta, error)
	Delete(ctx context.Context, path string) error
	EnsureDir(ctx context.Context, path string) error
	TestConnection(ctx context.Context) error
}

// ValidateObjectPath rejects paths that can escape the repository namespace.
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
func pathUnderPrefix(path, prefix string) bool {
	return prefix == "" || strings.HasPrefix(path, strings.TrimSuffix(prefix, "/")+"/")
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
func readRangeResponse(resp *http.Response, offset, length uint64) ([]byte, error) {
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	ranged := length != ^uint64(0) || offset != 0
	if ranged && resp.StatusCode != http.StatusPartialContent && (offset != 0 || uint64(len(data)) > length) {
		return nil, fmt.Errorf("%w: provider ignored Range", ErrIntegrity)
	}
	return data, nil
}
func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
