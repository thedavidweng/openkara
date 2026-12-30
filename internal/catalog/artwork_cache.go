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
	SourceID string
	URL      string
	Headers  map[string]string
	MIME     string
	Path     string
}

type BuiltinArtworkProvider interface {
	LoadBuiltinArtwork(ctx context.Context, sourceID, rawURL string) ([]byte, string, bool, error)
}

type ArtworkCache struct {
	mu                sync.Mutex
	dir               string
	capacity          int
	client            *http.Client
	resourceClient    ResourceClientProvider
	resourceValidator ResourceRequestValidator
	builtinArtwork    BuiltinArtworkProvider
	entries           map[string]*artworkEntry
	order             []string
	allowLoopback     bool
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
		c.entries[k] = &artworkEntry{SourceID: sourceID, URL: rawurl, Headers: copied, Path: filepath.Join(c.dir, k+".img")}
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

// descriptor returns the image a cover URL of this cache stands for.
func (c *ArtworkCache) descriptor(artworkURL string) *resourceDescriptor {
	k, _ := ParseArtworkURL(artworkURL)
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[k]
	if entry == nil {
		return nil
	}
	return &resourceDescriptor{URL: entry.URL, Headers: entry.Headers}
}

func ParseArtworkURL(rawurl string) (string, bool) {
	u, err := url.Parse(rawurl)
	if err != nil || u.Scheme != ArtworkScheme || u.Host == "" {
		return "", false
	}
	return u.Host, true
}

func (c *ArtworkCache) cached(artworkURL string) []byte {
	k, ok := ParseArtworkURL(artworkURL)
	if !ok {
		return nil
	}
	data, _ := os.ReadFile(filepath.Join(c.dir, k+".img"))
	return data
}

func (c *ArtworkCache) Load(ctx context.Context, artworkURL string) ([]byte, string, error) {
	k, ok := ParseArtworkURL(artworkURL)
	if !ok {
		return nil, "", errors.New("invalid artwork URL")
	}
	c.mu.Lock()
	entry := c.entries[k]
	var entrySourceID, entryPath, entryURL, entryMIME string
	var entryHeaders map[string]string
	resourceClient := c.resourceClient
	resourceValidator := c.resourceValidator
	builtinArtwork := c.builtinArtwork
	if entry != nil {
		entrySourceID = entry.SourceID
		entryPath = entry.Path
		entryURL = entry.URL
		entryMIME = entry.MIME
		if len(entry.Headers) > 0 {
			entryHeaders = make(map[string]string, len(entry.Headers))
			for name, value := range entry.Headers {
				entryHeaders[name] = value
			}
		}
	}
	c.mu.Unlock()
	if entry == nil {
		return nil, "", errors.New("artwork descriptor not found")
	}
	if data, err := os.ReadFile(entryPath); err == nil {
		if entryMIME != "" {
			return data, entryMIME, nil
		}
		return data, http.DetectContentType(data), nil
	}
	if builtinArtwork != nil && len(entryHeaders) == 0 && entryURL != "" {
		if data, mime, handled, err := builtinArtwork.LoadBuiltinArtwork(ctx, entrySourceID, entryURL); handled {
			if err != nil {
				return nil, "", err
			}
			if len(data) == 0 {
				return nil, "", errors.New("builtin artwork returned empty image")
			}
			if mime == "" {
				mime = http.DetectContentType(data)
			}
			c.writeCacheFile(entryPath, k, data, mime)
			return data, mime, nil
		}
	}
	client := c.client
	if resourceClient != nil {
		if resourceValidator != nil {
			if err := resourceValidator.ValidateResourceRequest(entrySourceID, entryURL, entryHeaders); err != nil {
				return nil, "", err
			}
		}
		resolvedClient, err := resourceClient.ResourceClient(entrySourceID)
		if err != nil {
			return nil, "", err
		}
		client = resolvedClient
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, entryURL, nil)
	if err != nil {
		return nil, "", err
	}
	for name, value := range entryHeaders {
		req.Header.Set(name, value)
	}
	res, err := client.Do(req)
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
	c.writeCacheFile(entryPath, k, data, mime)
	return data, mime, nil
}

func (c *ArtworkCache) writeCacheFile(entryPath, key string, data []byte, mime string) {
	if tmp, tmpErr := os.CreateTemp(filepath.Dir(entryPath), ".artwork-*"); tmpErr == nil {
		tmpPath := tmp.Name()
		_, writeErr := tmp.Write(data)
		closeErr := tmp.Close()
		if writeErr == nil && closeErr == nil {
			if err := os.Rename(tmpPath, entryPath); err != nil {
				_ = os.Remove(tmpPath)
			}
		} else {
			_ = os.Remove(tmpPath)
		}
	}
	c.mu.Lock()
	if current := c.entries[key]; current != nil {
		current.MIME = mime
	}
	c.mu.Unlock()
}
