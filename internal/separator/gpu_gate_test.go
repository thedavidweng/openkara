package separator

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

type gateBackend struct {
	*fakeBackend
	provider model.ExecutionProvider
	fallback string
	offset   float32
	err      error
	closed   bool
}

func (b *gateBackend) Provider() (model.ExecutionProvider, string) { return b.provider, b.fallback }
func (b *gateBackend) Close() error                                { b.closed = true; return nil }
func (b *gateBackend) Run(ctx context.Context, in, out map[string][]float32) error {
	if err := b.fakeBackend.Run(ctx, in, out); err != nil {
		return err
	}
	out["time_out"][3] += b.offset
	return b.err
}

// gate opens the separation backend on a GPU whose output is off by offset.
type gate struct {
	svc      *Service
	gpu, cpu *gateBackend
	path     string
	id       gpuIdentity
	idErr    error
}

func newGate(t *testing.T) *gate {
	const segment = 8192
	g := &gate{path: filepath.Join(t.TempDir(), "models", "m.onnx"), id: gpuIdentity{Adapter: "GPU 1.0", Runtime: "r", Plugin: "p", Model: "m"}}
	g.svc = NewService(ServiceOptions{BackendFactory: func(_ context.Context, _ string, provider model.ExecutionProvider) (InferenceBackend, error) {
		if provider == model.ExecutionProviderWebGPU {
			g.gpu.fakeBackend, g.gpu.provider, g.gpu.closed = newFakeBackend(segment), provider, false
			return g.gpu, nil
		}
		g.cpu = &gateBackend{fakeBackend: newFakeBackend(segment), provider: provider}
		return g.cpu, nil
	}})
	g.svc.gpuIdentity = func(string) (gpuIdentity, error) { return g.id, g.idErr }
	return g
}

func (g *gate) open(t *testing.T, offset float32, pcm PCM) (*gateBackend, error) {
	t.Helper()
	g.cpu, g.gpu = nil, &gateBackend{offset: offset, err: nil}
	backend, err := g.svc.openSeparationBackend(context.Background(), g.path, model.ExecutionProviderWebGPU, pcm)
	if err != nil {
		return nil, err
	}
	return backend.(*gateBackend), nil
}

func TestGPUGateUsesAMatchingGPUAndRemembersIt(t *testing.T) {
	g := newGate(t)
	for _, first := range []bool{true, false} {
		b, err := g.open(t, 0.0005, testPCM(20000))
		if err != nil || b != g.gpu || ProviderFallbackReason() != "" {
			t.Fatalf("matching GPU was not used: %v, %q", err, ProviderFallbackReason())
		}
		if compared := g.cpu != nil; compared != first {
			t.Fatalf("compared = %t, want %t", compared, first)
		}
	}
	g.id.Adapter = "GPU 1.1"
	if _, err := g.open(t, 0, testPCM(20000)); err != nil || g.cpu == nil {
		t.Fatalf("a new driver was not validated: %v", err)
	}
}

func TestGPUGateRejectsWrongOutput(t *testing.T) {
	for name, offset := range map[string]float32{"difference": 0.01, "NaN": float32(math.NaN()), "infinity": float32(math.Inf(1))} {
		t.Run(name, func(t *testing.T) {
			g := newGate(t)
			for _, bad := range []float32{offset, 0} {
				b, err := g.open(t, bad, testPCM(20000))
				if err != nil || b != g.cpu || !g.gpu.closed || g.cpu.closed {
					t.Fatalf("wrong GPU output was accepted, or its result was forgotten: %v", err)
				}
				if !strings.Contains(ProviderFallbackReason(), "WebGPU validation failed: ") {
					t.Fatalf("fallback reason = %q", ProviderFallbackReason())
				}
			}
		})
	}
}

func TestGPUGateValidatesEverySongWithoutAnIdentity(t *testing.T) {
	g := newGate(t)
	g.idErr = errors.New("no adapter")
	for range 2 {
		if b, err := g.open(t, 0, testPCM(20000)); err != nil || b != g.gpu || g.cpu == nil {
			t.Fatalf("GPU was not compared again: %v", err)
		}
	}
	if saved, _ := filepath.Glob(filepath.Join(filepath.Dir(g.path), ".webgpu-validation", "*")); len(saved) != 0 {
		t.Fatalf("a result was saved without an identity: %v", saved)
	}
}

func TestGPUGateSavesNothingWhenAnUpdateReplacesTheModel(t *testing.T) {
	for _, during := range []model.ExecutionProvider{model.ExecutionProviderWebGPU, model.ExecutionProviderCPU} {
		g := newGate(t)
		if err := os.MkdirAll(filepath.Dir(g.path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(g.path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		open := g.svc.opts.BackendFactory
		g.svc.opts.BackendFactory = func(ctx context.Context, path string, provider model.ExecutionProvider) (InferenceBackend, error) {
			if provider == during {
				if err := os.WriteFile(path, []byte("updated"), 0o600); err != nil {
					return nil, err
				}
			}
			return open(ctx, path, provider)
		}
		if _, err := g.open(t, 0.01, testPCM(20000)); err != nil {
			t.Fatal(err)
		}
		if readGPUVerdict(g.path, g.id) != nil {
			t.Errorf("a result was saved although the model changed while %s opened", during)
		}
	}
}

func TestGPUGateDecidesNothingFromSilence(t *testing.T) {
	g := newGate(t)
	silence := PCM{SampleRateHz: SampleRate, Channels: Channels, Samples: make([]float32, 40000)}
	if b, err := g.open(t, 0, silence); err != nil || b != g.cpu {
		t.Fatalf("silence validated the GPU: %v", err)
	}
	if readGPUVerdict(g.path, g.id) != nil {
		t.Fatal("silence left a saved result")
	}
}

func TestGPUGateKeepsNoResultWhenCancelled(t *testing.T) {
	g := newGate(t)
	g.gpu = &gateBackend{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := g.svc.openSeparationBackend(ctx, g.path, model.ExecutionProviderWebGPU, testPCM(20000))
	if !errors.Is(err, context.Canceled) || readGPUVerdict(g.path, g.id) != nil || !g.gpu.closed || !g.cpu.closed {
		t.Fatalf("cancelled validation: %v", err)
	}
}

func TestLoudestWindow(t *testing.T) {
	samples := make([]float32, 50*Channels)
	samples[45*Channels] = 0.5
	samples[3] = 0.1
	if start, audible := loudestWindow(PCM{Channels: Channels, Samples: samples}, 20); start != 40 || !audible {
		t.Fatalf("loudest window = %d, %t", start, audible)
	}
}
