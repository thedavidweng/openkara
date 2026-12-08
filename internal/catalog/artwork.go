package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const ArtworkScheme = "openkara-artwork"

type artworkEntry struct {
	SourceID string
	URL      string
	Headers  map[string]string
	Loaded   bool
	MIME     string
	Path     string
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
	return &ArtworkCache{dir: dir, capacity: capacity, client: client, entries: map[string]*artworkEntry{}}
}

func artworkKey(sourceID, rawurl string, headers map[string]string) string {
	if headers == nil {
		headers = map[string]string{}
	}
	var identity bytes.Buffer
	encoder := json.NewEncoder(&identity)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode([]any{sourceID, rawurl, headers})
	encoded := bytes.TrimSuffix(identity.Bytes(), []byte("\n"))
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func (c *ArtworkCache) touchLocked(k string) {
	for i, existing := range c.order {
		if existing == k {
			copy(c.order[i:], c.order[i+1:])
			c.order[len(c.order)-1] = k
			return
		}
	}
}

func (c *ArtworkCache) SetAllowLoopbackForTesting(allow bool) {
	c.mu.Lock()
	c.allowLoopback = allow
	c.mu.Unlock()
}

func (c *ArtworkCache) Register(sourceID, rawurl string, headers map[string]string) string {
	k := artworkKey(sourceID, rawurl, headers)
	copied := map[string]string{}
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

func ParseArtworkURL(rawurl string) (string, bool) {
	u, err := url.Parse(rawurl)
	if err != nil || u.Scheme != ArtworkScheme || u.Host == "" {
		return "", false
	}
	return u.Host, true
}

func (c *ArtworkCache) validateArtworkURL(u *url.URL) error {
	host := u.Hostname()
	if host == "" {
		return errors.New("artwork URL has no host")
	}
	c.mu.Lock()
	allowLoopback := c.allowLoopback
	c.mu.Unlock()
	blocked := func(ip net.IP) bool {
		private := ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
		return private && !(allowLoopback && ip.IsLoopback())
	}
	if ip := net.ParseIP(host); ip != nil {
		if blocked(ip) {
			return errors.New("private artwork addresses are not allowed")
		}
		return nil
	}
	addresses, err := net.LookupIP(host)
	if err != nil {
		return err
	}
	for _, ip := range addresses {
		if blocked(ip) {
			return errors.New("private artwork addresses are not allowed")
		}
	}
	return nil
}

func (c *ArtworkCache) Load(ctx context.Context, artworkURL string) ([]byte, string, error) {
	k, ok := ParseArtworkURL(artworkURL)
	if !ok {
		return nil, "", errors.New("invalid artwork URL")
	}
	c.mu.Lock()
	entry := c.entries[k]
	if entry != nil {
		c.touchLocked(k)
	}
	c.mu.Unlock()
	if entry == nil {
		return nil, "", errors.New("artwork descriptor not found")
	}
	if data, err := os.ReadFile(entry.Path); err == nil {
		mime := entry.MIME
		if mime == "" {
			mime = http.DetectContentType(data)
		}
		return data, mime, nil
	}
	u, err := url.Parse(entry.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, "", errors.New("invalid artwork resource URL")
	}

	if err := c.validateArtworkURL(u); err != nil {
		return nil, "", err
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
	client := *c.client
	previousRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many artwork redirects")
		}
		if err := c.validateArtworkURL(req.URL); err != nil {
			return err
		}
		if previousRedirect != nil {
			return previousRedirect(req, via)
		}
		return nil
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
	_ = os.WriteFile(entry.Path, data, 0o600)
	c.mu.Lock()
	if current := c.entries[k]; current != nil {
		current.Loaded = true
		current.MIME = mime
	}
	c.mu.Unlock()
	return data, mime, nil
}
