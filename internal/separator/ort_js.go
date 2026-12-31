//go:build js

package separator

import (
	"context"
	"errors"

	"github.com/thedavidweng/openkara/internal/model"
)

// The browser preview never runs stem separation, and ONNX Runtime is a native
// library, so the js build reports it as unavailable.

var ErrORTUnavailable = errors.New("ONNX Runtime shared library is unavailable")

var ErrNoRuntime = errors.New("ONNX Runtime is not installed")

type TensorSpec struct {
	Name string
	Dims []int64
}

type InferenceBackend interface {
	TensorSpecs() (inputs, outputs []TensorSpec)
	Run(ctx context.Context, inputs, outputs map[string][]float32) error
	Close() error
}

type BackendFactory func(ctx context.Context, modelPath string, provider model.ExecutionProvider) (InferenceBackend, error)

type ortRuntime struct{}

func committedRuntimePath() string { return "" }

func commitORTRuntime(string, model.ExecutionProvider, string) (*ortRuntime, error) {
	return nil, ErrORTUnavailable
}

func EffectiveProvider(model.ExecutionProvider) model.ExecutionProvider {
	return model.ExecutionProviderCPU
}

func loadedGPUFiles() (runtimePath, pluginPath string) { return "", "" }

func defaultBackendFactory(string) BackendFactory {
	return func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return nil, ErrNoRuntime
	}
}
