package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
)

func TestWindowStateStoreDoesNotPersistFullscreen(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".window-state.json")
	store := fileWindowStateStore{path: path}
	if err := store.SaveWindowStates(map[string]mygo.WindowState{"main": {Width: 1200, Height: 800, FullScreen: true, Maximized: true}}); err != nil {
		t.Fatal(err)
	}
	states, err := store.LoadWindowStates()
	if err != nil {
		t.Fatal(err)
	}
	state := states["main"]
	if state.FullScreen {
		t.Fatal("fullscreen persisted across restart")
	}
	if !state.Maximized || state.Width != 1200 || state.Height != 800 {
		t.Fatalf("size/maximized state lost: %+v", state)
	}
	if data, err := os.ReadFile(path); err != nil || len(data) == 0 {
		t.Fatalf("state file missing: %v", err)
	}
}

func TestPendingLaunchURLsKeepNewestEight(t *testing.T) {
	var pending []string
	for i := 0; i < 11; i++ {
		pending = appendPendingLaunchURL(pending, string(rune('a'+i)))
	}
	if len(pending) != 8 || pending[0] != "d" || pending[7] != "k" {
		t.Fatalf("pending launch URLs = %#v", pending)
	}
}
