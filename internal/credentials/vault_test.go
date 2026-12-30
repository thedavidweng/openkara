package credentials

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type countingStore struct {
	inner *MemoryStore
	gets  int
	sets  int
}

func newCountingStore() *countingStore {
	return &countingStore{inner: NewMemoryStore()}
}

func (c *countingStore) Get(service, account string) (string, error) {
	c.gets++
	return c.inner.Get(service, account)
}

func (c *countingStore) Set(service, account, secret string) error {
	c.sets++
	return c.inner.Set(service, account, secret)
}

func (c *countingStore) Delete(service, account string) error {
	return c.inner.Delete(service, account)
}

func TestVaultStoreSingleMasterKeyAndReload(t *testing.T) {
	backing := newCountingStore()
	vaultPath := filepath.Join(t.TempDir(), "credentials.vault")

	v := NewVaultStore(vaultPath, backing)
	if err := v.Set("openkara-streaming", "netease", "secret-1"); err != nil {
		t.Fatal(err)
	}
	if err := v.Set("openkara-apple", "state-key", "secret-2"); err != nil {
		t.Fatal(err)
	}
	if err := v.Set("openkara-remote", "lib-1", "secret-3"); err != nil {
		t.Fatal(err)
	}

	// Only the single master key should have been written to the OS store.
	if backing.sets != 1 {
		t.Fatalf("backing sets = %d, want 1 (master key only)", backing.sets)
	}
	raw, err := os.ReadFile(vaultPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret-1") || strings.Contains(string(raw), "secret-2") {
		t.Fatal("vault file contains plaintext secret")
	}

	// Reopening in a fresh process must read the OS store exactly once (master key).
	backing.gets = 0
	reopened := NewVaultStore(vaultPath, backing)
	for _, tc := range []struct{ svc, acct, want string }{
		{"openkara-streaming", "netease", "secret-1"},
		{"openkara-apple", "state-key", "secret-2"},
		{"openkara-remote", "lib-1", "secret-3"},
	} {
		got, err := reopened.Get(tc.svc, tc.acct)
		if err != nil || got != tc.want {
			t.Fatalf("Get(%s,%s) = (%q, %v), want %q", tc.svc, tc.acct, got, err, tc.want)
		}
	}
	if backing.gets != 1 {
		t.Fatalf("reopened backing gets = %d, want 1 (master key only)", backing.gets)
	}
}

func TestVaultStoreMigratesLegacyEntriesOnce(t *testing.T) {
	backing := newCountingStore()
	_ = backing.inner.Set("openkara-streaming", "bilibili", "legacy-bili")
	vaultPath := filepath.Join(t.TempDir(), "credentials.vault")

	v := NewVaultStore(vaultPath, backing)
	got, err := v.Get("openkara-streaming", "bilibili")
	if err != nil || got != "legacy-bili" {
		t.Fatalf("migrated secret = (%q, %v)", got, err)
	}
	if _, err := v.Get("openkara-streaming", "absent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for absent key, got %v", err)
	}

	// Next launch must not re-query the legacy store for either migrated or checked-absent keys.
	backing.gets = 0
	reopened := NewVaultStore(vaultPath, backing)
	if got, err := reopened.Get("openkara-streaming", "bilibili"); err != nil || got != "legacy-bili" {
		t.Fatalf("reopened migrated secret = (%q, %v)", got, err)
	}
	if _, err := reopened.Get("openkara-streaming", "absent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected cached ErrNotFound, got %v", err)
	}
	if backing.gets != 1 {
		t.Fatalf("backing gets after migration = %d, want 1 (master key only)", backing.gets)
	}

	// Delete removes from both vault and legacy store.
	if err := reopened.Delete("openkara-streaming", "bilibili"); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Get("openkara-streaming", "bilibili"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
