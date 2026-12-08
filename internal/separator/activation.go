package separator

import (
	"context"
	"fmt"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

// ONNX Runtime initialization is process-final in the same way as the Rust
// implementation: after one library has been committed, loading a different
// path in-process is rejected. Activation of a replacement therefore happens
// across process restart, which is what slots.json models.
var ortProcessState struct {
	sync.Mutex
	committedPath  string
	runtime        *ortRuntime
	provider       model.ExecutionProvider
	backendFactory BackendFactory
}

type BackendFactory func(ctx context.Context, modelPath string, provider model.ExecutionProvider) (InferenceBackend, error)

func commitORTRuntime(path string, provider model.ExecutionProvider) (*ortRuntime, error) {
	ortProcessState.Lock()
	defer ortProcessState.Unlock()
	if ortProcessState.runtime != nil {
		if ortProcessState.committedPath != path {
			return nil, fmt.Errorf("ONNX Runtime is process-committed to %s; restart required for %s", ortProcessState.committedPath, path)
		}
		return ortProcessState.runtime, nil
	}
	rt, err := loadORTRuntime(path)
	if err != nil {
		return nil, err
	}
	ortProcessState.committedPath = path
	ortProcessState.runtime = rt
	ortProcessState.provider = provider
	return rt, nil
}
func defaultBackendFactory(appDataDir string) BackendFactory {
	return func(ctx context.Context, modelPath string, provider model.ExecutionProvider) (InferenceBackend, error) {
		plan, err := BeginStartup(appDataDir)
		if err != nil {
			return nil, err
		}
		if plan == nil {
			return nil, ErrNoRuntime
		}
		rt, err := commitORTRuntime(plan.LibraryPath, EffectiveProvider(provider))
		if err != nil {
			return nil, err
		}
		b, err := newORTBackend(rt, modelPath, EffectiveProvider(provider))
		if err != nil {
			return nil, err
		}
		if plan.ProvingCandidate {
			_ = FinishActivationSuccess(appDataDir)
		}
		return b, nil
	}
}
