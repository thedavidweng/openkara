package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"
)

func TestArtworkIdentityAndPathMatchTauri(t *testing.T) {
	key := artworkKey("fixture", "https://example.com/art.jpg?a=1&b=2", nil)
	identity := []byte(`["fixture","https://example.com/art.jpg?a=1&b=2",{}]`)
	sum := sha256.Sum256(identity)
	if want := hex.EncodeToString(sum[:]); key != want {
		t.Fatalf("artwork key = %q, want %q", key, want)
	}
	cache := NewArtworkCache(t.TempDir(), 2, nil)
	registered := cache.Register("fixture", "https://example.com/art.jpg?a=1&b=2", nil)
	got, ok := ParseArtworkURL(registered)
	if !ok || got != key {
		t.Fatalf("registered artwork URL %q", registered)
	}
	cache.mu.Lock()
	entry := cache.entries[got]
	cache.mu.Unlock()
	if entry == nil || entry.Path != filepath.Join(cache.dir, got+".img") {
		t.Fatalf("artwork entry %#v", entry)
	}
}
