package credentials

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

func TestMemoryStoreRoundTrip(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.Get("svc", "acct"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if err := store.Set("svc", "acct", `{"token":"secret"}`); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get("svc", "acct")
	if err != nil || got != `{"token":"secret"}` {
		t.Fatalf("get: %q %v", got, err)
	}
	if err := store.Set("svc", "acct", "updated"); err != nil {
		t.Fatal(err)
	}
	got, _ = store.Get("svc", "acct")
	if got != "updated" {
		t.Fatalf("overwrite: %q", got)
	}
	if err := store.Delete("svc", "acct"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("svc", "acct"); !errors.Is(err, ErrNotFound) {
		t.Fatal("delete did not remove")
	}
	if err := store.Delete("svc", "acct"); err != nil {
		t.Fatal("delete should be idempotent")
	}
}

func TestMemoryStoreNamespacesAndConcurrency(t *testing.T) {
	store := NewMemoryStore()
	var wg sync.WaitGroup
	for worker := 0; worker < 12; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			service := fmt.Sprintf("svc-%d", worker%3)
			account := fmt.Sprintf("acct-%d", worker)
			for i := 0; i < 100; i++ {
				if err := store.Set(service, account, fmt.Sprint(i)); err != nil {
					t.Error(err)
					return
				}
				if _, err := store.Get(service, account); err != nil {
					t.Error(err)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	if err := store.Set("svc", "same", "one"); err != nil {
		t.Fatal(err)
	}
	if err := store.Set("other", "same", "two"); err != nil {
		t.Fatal(err)
	}
	a, _ := store.Get("svc", "same")
	b, _ := store.Get("other", "same")
	if a == b {
		t.Fatal("service namespace collision")
	}
}
