package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/sourcehost"
)

const ArtworkScheme = "openkara-artwork"

type artworkEntry struct {
	URL     string
	Headers map[string]string
	MIME    string
	Path    string
}

type ArtworkCache struct {
	mu            sync.Mutex
	dir           string
	capacity      int
	client        *http.Client
	entries       map[string]*artworkEntry
	order         []string
	allowLoopback bool
}

func NewArtworkCache(dir string, capacity int, client *http.Client) *ArtworkCache {
	if capacity <= 0 {
		capacity = 20000
	}
	_ = os.MkdirAll(dir, 0o755)
	cache := &ArtworkCache{dir: dir, capacity: capacity, entries: map[string]*artworkEntry{}}
	if client == nil {
		cache.client = sourcehost.NewSecureHTTPClient(30*time.Second, cache.allowsLoopback)
	} else {
		cache.client = sourcehost.WrapSecureHTTPClient(client, cache.allowsLoopback)
	}
	return cache
}

func (c *ArtworkCache) allowsLoopback() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.allowLoopback
}

func artworkKey(sourceID, rawurl string, headers map[string]string) string {
	if headers == nil {
		headers = map[string]string{}
	}
	var identity bytes.Buffer
	encoder := json.NewEncoder(&identity)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode([]any{sourceID, rawurl, headers})
	sum := sha256.Sum256(bytes.TrimSuffix(identity.Bytes(), []byte("\n")))
	return hex.EncodeToString(sum[:])
}

func (c *ArtworkCache) Register(sourceID, rawurl string, headers map[string]string) string {
	k := artworkKey(sourceID, rawurl, headers)
	copied := make(map[string]string, len(headers))
	for name, value := range headers {
		copied[name] = value
	}
	c.mu.Lock()
	if _, ok := c.entries[k]; !ok {
		c.entries[k] = &artworkEntry{URL: rawurl, Headers: copied, Path: filepath.Join(c.dir, k+".img")}
		c.order = append(c.order, k)
		for len(c.order) > c.capacity {
			old := c.order[0]
			c.order = c.order[1:]
			delete(c.entries, old)
			_ = os.Remove(filepath.Join(c.dir, old+".img"))
		}
	}
	c.mu.Unlock()
	return ArtworkScheme + "://" + k
}

func ParseArtworkURL(rawurl string) (string, bool) {
	u, err := url.Parse(rawurl)
	if err != nil || u.Scheme != ArtworkScheme || u.Host == "" {
		return "", false
	}
	return u.Host, true
}

func (c *ArtworkCache) Load(ctx context.Context, artworkURL string) ([]byte, string, error) {
	k, ok := ParseArtworkURL(artworkURL)
	if !ok {
		return nil, "", errors.New("invalid artwork URL")
	}
	c.mu.Lock()
	entry := c.entries[k]
	c.mu.Unlock()
	if entry == nil {
		return nil, "", errors.New("artwork descriptor not found")
	}
	if data, err := os.ReadFile(entry.Path); err == nil {
		if entry.MIME != "" {
			return data, entry.MIME, nil
		}
		return data, http.DetectContentType(data), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, entry.URL, nil)
	if err != nil {
		return nil, "", err
	}
	for name, value := range entry.Headers {
		req.Header.Set(name, value)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, "", errors.New("artwork upstream returned " + res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, "", err
	}
	mime := res.Header.Get("content-type")
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	_ = os.WriteFile(entry.Path, data, 0o600)
	c.mu.Lock()
	if current := c.entries[k]; current != nil {
		current.MIME = mime
	}
	c.mu.Unlock()
	return data, mime, nil
}
