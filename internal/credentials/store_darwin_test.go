//go:build darwin

package credentials

import (
	"errors"
	"testing"
	"time"
)

func TestDarwinKeychainStoreRoundTrip(t *testing.T) {
	store := NewSystemStore()
	service := "openkara-test-" + time.Now().Format("20060102150405.000000000")
	account := "roundtrip"
	secret := `{"token":"test-secret"}`
	t.Cleanup(func() { _ = store.Delete(service, account) })
	if err := store.Delete(service, account); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(service, account); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing before set: %v", err)
	}
	if err := store.Set(service, account, secret); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(service, account)
	if err != nil || got != secret {
		t.Fatalf("get = %q, %v", got, err)
	}
	if err := store.Set(service, account, "updated"); err != nil {
		t.Fatal(err)
	}
	got, err = store.Get(service, account)
	if err != nil || got != "updated" {
		t.Fatalf("updated get = %q, %v", got, err)
	}
	if err := store.Delete(service, account); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(service, account); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing after delete: %v", err)
	}
}
