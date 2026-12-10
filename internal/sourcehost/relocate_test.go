package sourcehost

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMoveDataRootCopiesVerifiesAndRemovesOldRoot(t *testing.T) {
	oldRoot := filepath.Join(t.TempDir(), "streaming-sources")
	h, err := New(Options{DataRoot: oldRoot})
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("plugin data")
	for rel, data := range map[string][]byte{"packages/pkg/index.js": payload, "source-storage/source.json": []byte(`{"x":1}`)} {
		path := filepath.Join(oldRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	newRoot := filepath.Join(t.TempDir(), "shared", "Sources")
	if err := h.MoveDataRoot(newRoot, false); err != nil {
		t.Fatal(err)
	}
	if h.DataRoot() != newRoot {
		t.Fatalf("data root %q", h.DataRoot())
	}
	if _, err := os.Stat(oldRoot); !os.IsNotExist(err) {
		t.Fatalf("old root still exists: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(newRoot, "packages", "pkg", "index.js"))
	if err != nil || string(got) != string(payload) {
		t.Fatalf("copied payload %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(newRoot, "state.json")); err != nil {
		t.Fatal(err)
	}
}

func TestMoveDataRootAdoptsExistingTargetAndLeavesLocalData(t *testing.T) {
	oldRoot := filepath.Join(t.TempDir(), "streaming-sources")
	h, err := New(Options{DataRoot: oldRoot})
	if err != nil {
		t.Fatal(err)
	}
	localSentinel := filepath.Join(oldRoot, "source-storage", "local.json")
	if err := os.WriteFile(localSentinel, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(t.TempDir(), "OpenKara", "Sources")
	if err := os.MkdirAll(filepath.Join(shared, "source-storage"), 0o755); err != nil {
		t.Fatal(err)
	}
	sharedSentinel := filepath.Join(shared, "source-storage", "shared.json")
	if err := os.WriteFile(sharedSentinel, []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.MoveDataRoot(shared, true); err != nil {
		t.Fatal(err)
	}
	if h.DataRoot() != shared {
		t.Fatalf("data root %q", h.DataRoot())
	}
	if got, _ := os.ReadFile(localSentinel); string(got) != "local" {
		t.Fatalf("local data changed: %q", got)
	}
	if got, _ := os.ReadFile(sharedSentinel); string(got) != "shared" {
		t.Fatalf("shared data changed: %q", got)
	}
}
