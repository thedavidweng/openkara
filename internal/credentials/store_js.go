//go:build js

package credentials

// The browser preview has no system keychain; keep credentials in memory.
func NewSystemStore() Store { return NewMemoryStore() }
