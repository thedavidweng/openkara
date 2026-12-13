package main

import (
	"os"
	"path/filepath"
	"slices"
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

func TestResolveLaunchArgsUsesSenderWorkingDirectory(t *testing.T) {
	absolute, err := filepath.Abs("already")
	if err != nil {
		t.Fatal(err)
	}
	got := resolveLaunchArgs([]string{"music/song.mp3", absolute, "openkara://add-registry?x=1", "--flag"}, filepath.Join(string(filepath.Separator), "sender"))
	want := filepath.Join(string(filepath.Separator), "sender", "music", "song.mp3")
	if got[0] != want || got[1] != absolute || got[2] != "openkara://add-registry?x=1" || got[3] != "--flag" {
		t.Fatalf("resolved launch args = %#v", got)
	}
}

func TestLaunchArgsLeaveForwardedMediaToOpenFile(t *testing.T) {
	got := withoutForwardedFiles([]string{"music/song.MP3", "/music/album", "lyrics.lrc", "openkara://add-registry?x=1", "--flag", "pack.zip"})
	want := []string{"/music/album", "lyrics.lrc", "openkara://add-registry?x=1", "--flag"}
	if !slices.Equal(got, want) {
		t.Fatalf("launch args = %#v, want %#v", got, want)
	}
}
