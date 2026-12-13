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

func TestSecondInstanceLaunchFilesAreRememberedAndQueuedBeforeStartup(t *testing.T) {
	dir := t.TempDir()
	song := filepath.Join(dir, "song.mp3")
	cdg := filepath.Join(dir, "song.cdg")
	if err := os.WriteFile(song, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cdg, []byte("lyrics"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{song, cdg}
	dedupe := newLaunchFileDedupe()
	var queued, handled [][]string
	queueArgs := func(batch []string) { queued = append(queued, append([]string(nil), batch...)) }
	handleArgs := func(batch []string) { handled = append(handled, append([]string(nil), batch...)) }

	handleSecondInstanceArgs(args, dir, false, dedupe, queueArgs, handleArgs)
	if len(handled) != 0 {
		t.Fatal("second-instance args were handled before the app existed")
	}
	if len(queued) != 1 || !slices.Equal(queued[0], args) {
		t.Fatalf("queued second-instance batches = %#v, want %#v", queued, args)
	}
	if !dedupe.consume(song) {
		t.Fatal("open-file callback was not suppressed before startup")
	}

	handleSecondInstanceArgs(args, dir, true, dedupe, queueArgs, handleArgs)
	if len(handled) != 1 || !slices.Equal(handled[0], args) {
		t.Fatalf("handled second-instance batches = %#v, want one batch %#v", handled, args)
	}
	if !dedupe.consume(song) {
		t.Fatal("handled second-instance file was not deduplicated")
	}
}

func TestLaunchFileDedupeConsumesForwardedFilesOnce(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "music"), 0o755); err != nil {
		t.Fatal(err)
	}
	song := filepath.Join(dir, "music", "song.mp3")
	if err := os.WriteFile(song, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	dedupe := newLaunchFileDedupe()
	dedupe.remember([]string{filepath.Join("music", "song.mp3"), filepath.Join("music", "missing.mp3"), filepath.Join("music", "song.cdg")}, dir)
	if !dedupe.consume(song) {
		t.Fatal("forwarded song was not deduplicated")
	}
	if dedupe.consume(song) {
		t.Fatal("forwarded song was deduplicated twice")
	}
	if dedupe.consume(filepath.Join(dir, "music", "missing.mp3")) || dedupe.consume(filepath.Join(dir, "music", "song.cdg")) {
		t.Fatal("unforwarded files were deduplicated")
	}
}
