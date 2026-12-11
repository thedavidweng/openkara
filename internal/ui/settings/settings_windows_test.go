//go:build windows

package settings

import (
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestPlaybackPageShowsSharedModeWhenExclusiveUnavailable(t *testing.T) {
	store := testStore(t)
	store.Microphone.Set(model.MicrophoneState{
		Supported: true, Permission: model.MicrophonePermissionGranted, Enabled: true, Running: true,
		Gain: 1, Reverb: 0.3, PopFilter: true, Exclusive: true, ExclusiveFallback: true,
	})
	tester := openSettings(t, store)
	if err := tester.Click("Playback"); err != nil {
		t.Fatalf("open playback: %v", err)
	}
	frame(t, tester)
	if !tester.HasText("Exclusive mode isn't available on this device; using shared mode.") {
		t.Fatalf("shared-mode explanation missing; texts: %v", tester.Texts())
	}
}
