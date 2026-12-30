//go:build darwin

package apple

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDarwinMusicKitDylibLoadsWhenBuilt(t *testing.T) {
	dylib := filepath.Join("..", "..", "build", "musickit", "libopenkara_musickit.dylib")
	if _, err := os.Stat(dylib); err != nil {
		t.Skip("libopenkara_musickit.dylib not built in this test run")
	}
	t.Setenv(musicKitDylibEnv, dylib)
	b := &darwinMusicKitBridge{}
	if !b.Available() {
		t.Fatal("darwinMusicKitBridge.Available() = false with compiled dylib")
	}
	st := b.Status()
	switch st {
	case MusicKitNotDetermined, MusicKitDenied, MusicKitRestricted, MusicKitAuthorized:
	default:
		t.Fatalf("unexpected status from dylib: %q", st)
	}
}
