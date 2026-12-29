//go:build !js

package settings

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/accesstest"
	"github.com/thedavidweng/openkara/internal/apple"
	"github.com/thedavidweng/openkara/internal/credentials"
)

func testAppleProvider(t *testing.T) *apple.Provider {
	t.Helper()
	provider, err := apple.New(apple.Options{
		StateDir:    t.TempDir(),
		CacheDir:    t.TempDir(),
		Credentials: credentials.NewMemoryStore(),
	})
	if err != nil {
		t.Fatalf("apple.New: %v", err)
	}
	t.Cleanup(func() { _ = provider.Close() })
	return provider
}

func TestAppleAccountsAreAccessible(t *testing.T) {
	store := testStore(t)
	store.Services.Apple = testAppleProvider(t)
	tester := ui.NewTester(func() {
		appleAccounts(store, themeOf(store))
	}, 1100, 800)
	t.Cleanup(tester.Close)
	frame(t, tester)
	accesstest.Check(t, tester)
	if !tester.HasText("Apple Accounts") {
		t.Fatalf("apple accounts section did not render; texts: %v", tester.Texts())
	}
	if !tester.HasText("No Apple accounts yet.") {
		t.Error("the empty state is missing")
	}
}

func TestAppleLoginDialogIsAccessible(t *testing.T) {
	store := testStore(t)
	store.Services.Apple = testAppleProvider(t)
	tester := ui.NewTester(func() {
		appleAccounts(store, themeOf(store))
	}, 1100, 800)
	t.Cleanup(tester.Close)
	frame(t, tester)
	if err := tester.Click("Add Apple Account"); err != nil {
		t.Fatalf("open the login dialog: %v", err)
	}
	frame(t, tester)
	accesstest.Check(t, tester)
	if !tester.HasText("Sign in with Apple ID") {
		t.Fatalf("login dialog did not render; texts: %v", tester.Texts())
	}
}
