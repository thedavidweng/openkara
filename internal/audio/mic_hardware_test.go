package audio

import (
	"math"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func requireMicHardwareTest(t *testing.T, env string) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Skip("microphone hardware tests are manual-only and skipped in CI")
	}
	if os.Getenv(env) != "1" {
		t.Skipf("set %s=1 to run this manual microphone hardware test", env)
	}
}

func TestMicHardwareCapture(t *testing.T) {
	requireMicHardwareTest(t, "OPENKARA_MIC_HARDWARE_TEST")
	if !micCaptureSupported() {
		t.Skip("microphone capture is unsupported on this platform")
	}
	var samples atomic.Int64
	var peakBits atomic.Uint32
	deviceID := os.Getenv("OPENKARA_MIC_DEVICE")
	for _, device := range listMicInputDevices() {
		t.Logf("input device %q id %q default %v", device.Name, device.ID, device.Default)
	}
	handle, rate, name, err := openMicInput(deviceID, false, func(pcm []float32) {
		samples.Add(int64(len(pcm)))
		for _, sample := range pcm {
			bits := math.Float32bits(abs32(sample))
			for {
				old := peakBits.Load()
				if bits <= old || peakBits.CompareAndSwap(old, bits) {
					break
				}
			}
		}
	})
	if err != nil {
		t.Fatalf("open microphone: %v", err)
	}
	defer handle.Close()
	deadline := time.Now().Add(2 * time.Second)
	for samples.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if samples.Load() == 0 {
		t.Fatalf("no microphone samples arrived from %s", name)
	}
	t.Logf("captured %d samples at %d Hz from %s, peak %.4f", samples.Load(), rate, name, math.Float32frombits(peakBits.Load()))
}
