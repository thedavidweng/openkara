package audio

import "testing"

func TestFeedExternalPCMUsesNetworkLatencyAndOwnsBus(t *testing.T) {
	monitor := NewMicMonitor()
	defer monitor.Close()
	monitor.enabled = true
	monitor.bus.setEnabled(true)
	monitor.FeedExternalPCM(16000, constantSamples(0.25, 300))
	owner := monitor.bus.owner.Load()
	if owner == 0 {
		t.Fatal("external input did not attach")
	}
	latency := monitor.bus.latency()
	if latency != micLatencyNetwork {
		t.Fatalf("latency = %#v", latency)
	}
	mixer := newMicMixer(48000)
	output := make([]float32, 600)
	mixer.mixInto(monitor.bus, output, 1)
	if monitor.bus.ring.available() >= 300 {
		t.Fatalf("external samples were not consumed: %d", monitor.bus.ring.available())
	}
	monitor.FeedExternalPCM(24000, constantSamples(0.25, 100))
	if monitor.bus.owner.Load() == owner {
		t.Fatal("sample-rate change did not replace the external owner")
	}
}
