//go:build js

package cache

import (
	"net/url"
	"strings"
)

// The js/wasm VFS has no file locking, so file databases open with nolock.
func SQLiteDSN(path string) string {
	if path == ":memory:" || strings.HasPrefix(path, "file:") {
		return path
	}
	return "file:" + (&url.URL{Path: path}).EscapedPath() + "?nolock=1"
}
