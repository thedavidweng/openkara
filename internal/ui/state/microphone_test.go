package state

import (
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestPhoneMicrophoneSoundIsKept(t *testing.T) {
	manager, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	poster := &queuedPoster{}
	store := NewStore(&app.Services{Config: manager}, poster.post)
	store.AdoptPhoneMicrophone(model.MicrophoneState{Enabled: true, Gain: 2.5, Reverb: 0.6, PopFilter: true})
	if got := store.Microphone.Peek(); !got.Enabled || got.Gain != 2.5 {
		t.Fatalf("microphone = %+v", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		cfg := manager.Config()
		if cfg.EffectiveMicrophoneGain() == 2.5 && cfg.EffectiveMicrophoneReverb() == 0.6 {
			if cfg.MicrophoneEnabled != nil {
				t.Fatal("a phone's microphone was saved as on")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("gain saved as %v", cfg.EffectiveMicrophoneGain())
		}
		poster.drain()
		time.Sleep(10 * time.Millisecond)
	}
}
