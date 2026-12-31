package separator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/thedavidweng/openkara/internal/model"
)

// maxGPUError is the largest difference from the CPU in one output value. Good
// GPUs stay below 0.0008 and the broken driver of ADR 0046 reached 1.5.
const maxGPUError = 1e-3

const audibleSample = 1e-5

var providerFallbackReason atomic.Pointer[string]

// ProviderFallbackReason is why the last separation left the configured
// execution provider for a fallback, or "" when it did not.
func ProviderFallbackReason() string {
	if reason := providerFallbackReason.Load(); reason != nil {
		return *reason
	}
	return ""
}

// providerReporter is a backend that knows which execution provider it runs on
// and why that is not the requested one.
type providerReporter interface {
	Provider() (active model.ExecutionProvider, fallback string)
}

// gpuIdentity is everything that can change what a GPU computes.
type gpuIdentity struct {
	Adapter string `json:"adapter"`
	Runtime string `json:"runtime_sha256"`
	Plugin  string `json:"plugin_sha256"`
	Model   string `json:"model_sha256"`
}

type gpuVerdict struct {
	Identity gpuIdentity `json:"identity"`
	Passed   bool        `json:"passed"`
	MaxError float32     `json:"max_abs_error"`
	Reason   string      `json:"reason,omitempty"`
}

func currentGPUIdentity(modelPath string) (gpuIdentity, error) {
	adapter, err := gpuAdapter()
	if err != nil {
		return gpuIdentity{}, fmt.Errorf("identify GPU: %w", err)
	}
	id := gpuIdentity{Adapter: adapter}
	runtimePath, pluginPath := loadedGPUFiles()
	for _, file := range []struct {
		path   string
		digest *string
	}{{runtimePath, &id.Runtime}, {pluginPath, &id.Plugin}, {modelPath, &id.Model}} {
		if *file.digest, err = fileDigest(file.path); err != nil {
			return gpuIdentity{}, err
		}
	}
	return id, nil
}

var errModelReplaced = errors.New("the model was replaced while it was opened")

// fileRevision changes when an update replaces the file.
func fileRevision(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprint(info.Size(), info.ModTime().UnixNano())
}

func gpuVerdictPath(modelPath string, id gpuIdentity) string {
	key, _ := json.Marshal(id)
	return filepath.Join(filepath.Dir(modelPath), ".webgpu-validation", sha256HexBytes(key)+".json")
}

func readGPUVerdict(modelPath string, id gpuIdentity) *gpuVerdict {
	b, err := os.ReadFile(gpuVerdictPath(modelPath, id))
	if err != nil {
		return nil
	}
	var v gpuVerdict
	if json.Unmarshal(b, &v) != nil || v.Identity != id {
		return nil
	}
	return &v
}

// openSeparationBackend opens the model on the configured provider. A GPU can
// return wrong numbers without an error, so it has to match the CPU on one
// window of the song before it may separate anything (ADR 0046).
func (s *Service) openSeparationBackend(ctx context.Context, modelPath string, provider model.ExecutionProvider, input PCM) (InferenceBackend, error) {
	revision := fileRevision(modelPath)
	backend, err := s.opts.BackendFactory(ctx, modelPath, provider)
	if err != nil {
		return nil, err
	}
	active, reason := model.ExecutionProvider(""), ""
	if reporter, ok := backend.(providerReporter); ok {
		active, reason = reporter.Provider()
	}
	if active != model.ExecutionProviderWebGPU {
		providerFallbackReason.Store(&reason)
		return backend, nil
	}

	// The saved result has to describe the model that both sessions opened.
	id, idErr := s.gpuIdentity(modelPath)
	if idErr == nil && fileRevision(modelPath) != revision {
		idErr = errModelReplaced
	}
	var known *gpuVerdict
	if idErr == nil {
		known = readGPUVerdict(modelPath, id)
	}
	if known != nil && known.Passed {
		providerFallbackReason.Store(&reason)
		return backend, nil
	}
	cpu, err := s.opts.BackendFactory(ctx, modelPath, model.ExecutionProviderCPU)
	if err != nil {
		_ = backend.Close()
		return nil, err
	}
	if idErr == nil && fileRevision(modelPath) != revision {
		idErr = errModelReplaced
	}
	verdict := known
	if verdict == nil {
		verdict, err = checkGPU(ctx, cpu, backend, input)
		if err != nil {
			_ = backend.Close()
			_ = cpu.Close()
			return nil, err
		}
		if verdict != nil {
			log.Printf("openkara: WebGPU validation passed=%t max_abs_error=%g adapter=%q reason=%q", verdict.Passed, verdict.MaxError, id.Adapter, verdict.Reason)
			// Without an identity the result holds for this song only.
			if idErr != nil {
				log.Printf("openkara: WebGPU validation is not saved: %v", idErr)
			} else {
				verdict.Identity = id
				if err := writeJSONAtomic(gpuVerdictPath(modelPath, id), verdict); err != nil {
					log.Printf("openkara: WebGPU validation is not saved: %v", err)
				}
			}
		}
	}
	if verdict != nil && verdict.Passed {
		_ = cpu.Close()
		providerFallbackReason.Store(&reason)
		return backend, nil
	}
	_ = backend.Close()
	reason = "WebGPU validation needs audible audio"
	if verdict != nil {
		reason = verdict.Reason
	}
	providerFallbackReason.Store(&reason)
	return cpu, nil
}

// checkGPU compares both raw model outputs for the loudest window. It returns
// no verdict for silence, and an error when the CPU fails or ctx ends, which
// says nothing about the GPU.
func checkGPU(ctx context.Context, cpu, gpu InferenceBackend, input PCM) (*gpuVerdict, error) {
	pcm, err := NormalizePCM(input)
	if err != nil {
		return nil, err
	}
	inSpecs, outSpecs := cpu.TensorSpecs()
	segment, _, err := VerifySpectralInterface(inSpecs, outSpecs)
	if err != nil {
		return nil, err
	}
	start, audible := loudestWindow(pcm, segment)
	if !audible {
		return nil, nil
	}
	mix := make([]float32, Channels*segment)
	planarWindow(mix, pcm.Samples, segment, start, min(segment, pcm.Frames()-start))
	spectral, err := NewSpectralPlans().SpecInto(nil, mix, Channels, segment)
	if err != nil {
		return nil, err
	}
	inputs := map[string][]float32{"spectral": spectral, "mix": mix}
	want, got := map[string][]float32{}, map[string][]float32{}
	if err := cpu.Run(ctx, inputs, want); err != nil {
		return nil, err
	}
	err = gpu.Run(ctx, inputs, got)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	verdict := &gpuVerdict{}
	if err == nil {
		for _, spec := range outSpecs {
			var worst float32
			if worst, err = maxAbsError(want[spec.Name], got[spec.Name]); err != nil {
				err = fmt.Errorf("%s: %w", spec.Name, err)
				break
			}
			verdict.MaxError = max(verdict.MaxError, worst)
		}
	}
	if err == nil && verdict.MaxError > maxGPUError {
		err = fmt.Errorf("output differs from the CPU by %.6f, more than %g", verdict.MaxError, maxGPUError)
	}
	if err != nil {
		verdict.Reason = "WebGPU validation failed: " + err.Error()
		return verdict, nil
	}
	verdict.Passed = true
	return verdict, nil
}

func loudestWindow(pcm PCM, segment int) (start int, audible bool) {
	loudest := -1.0
	for from := 0; from < pcm.Frames(); from += segment {
		energy := 0.0
		for _, v := range pcm.Samples[from*Channels : min(from+segment, pcm.Frames())*Channels] {
			energy += float64(v) * float64(v)
			audible = audible || v > audibleSample || v < -audibleSample
		}
		if energy > loudest {
			start, loudest = from, energy
		}
	}
	return start, audible
}

func maxAbsError(want, got []float32) (float32, error) {
	if len(want) == 0 || len(want) != len(got) {
		return 0, fmt.Errorf("output has %d values and the CPU has %d", len(got), len(want))
	}
	var worst float64
	for i := range want {
		diff := math.Abs(float64(want[i]) - float64(got[i]))
		if math.IsNaN(diff) || math.IsInf(diff, 0) {
			return 0, errors.New("output has non-finite values")
		}
		worst = max(worst, diff)
	}
	return float32(worst), nil
}
