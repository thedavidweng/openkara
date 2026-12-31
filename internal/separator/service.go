package separator

import (
	"context"
	"fmt"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

type LoadPCMFunc func(ctx context.Context, songID string) (PCM, error)

type StemCacheRecord struct {
	SongID       string
	Mode         model.StemMode
	ModelVariant model.ModelVariant
	Paths        model.StemPaths
}

type StemStore interface {
	StemDirectory(ctx context.Context, songID string) (string, error)
	SaveStems(ctx context.Context, record StemCacheRecord) error
	DeleteStems(ctx context.Context, songID string) error
	LoadStems(ctx context.Context, songID string) (*StemCacheRecord, error)
	ListStems(ctx context.Context) ([]StemCacheRecord, error)
}

type ServiceOptions struct {
	AppDataDir        string
	LoadPCM           LoadPCMFunc
	BackendFactory    BackendFactory
	HTTPClient        HTTPClient
	StemMode          model.StemMode
	ModelVariant      model.ModelVariant
	ExecutionProvider model.ExecutionProvider
	StemStore         StemStore
	MaterializeStem   func(ctx context.Context, songID, path string) (string, error)
	QueueStemDelete   func(ctx context.Context, songID string, paths []string) error
	CommitRuntime     func(path string, provider model.ExecutionProvider, webgpuPath string) error
}

type Hooks struct {
	Progress           func(model.SeparationProgress)
	Status             func(model.SeparationStatus)
	Batch              func(model.BatchSeparationStatus)
	Model              func(model.ModelBootstrapStatus)
	Runtime            func(model.RuntimeStatus)
	CatalogUnsupported func(schema string)
}

type Service struct {
	hooks            Hooks
	opts             ServiceOptions
	mu               sync.Mutex
	statuses         map[string]model.SeparationStatus
	cancels          map[string]context.CancelFunc
	batch            model.BatchSeparationStatus
	batchRunning     bool
	batchCancel      context.CancelFunc
	modelBootstrap   model.ModelBootstrapStatus // last published, so queries see progress
	runtimeStatus    model.RuntimeStatus
	bootstrap        bool
	prefsMu          sync.Mutex
	modelInstallMu   sync.Mutex
	runtimeInstallMu sync.Mutex
	catalogMu        sync.Mutex
	catalog          *VerifiedCatalog
	gpuIdentity      func(modelPath string) (gpuIdentity, error)
}

func NewService(opts ServiceOptions) *Service {
	customBackend := opts.BackendFactory != nil
	if opts.StemMode == "" {
		opts.StemMode = model.StemModeTwo
	}
	if opts.ModelVariant == "" {
		opts.ModelVariant = model.ModelVariantHtdemucs
	}
	if opts.ExecutionProvider == "" {
		opts.ExecutionProvider = model.ExecutionProviderCPU
	}
	if opts.BackendFactory == nil {
		opts.BackendFactory = defaultBackendFactory(opts.AppDataDir)
	}
	if opts.CommitRuntime == nil {
		opts.CommitRuntime = func(path string, provider model.ExecutionProvider, webgpuPath string) error {
			_, err := commitORTRuntime(path, provider, webgpuPath)
			return err
		}
	}
	return &Service{opts: opts, statuses: map[string]model.SeparationStatus{}, cancels: map[string]context.CancelFunc{}, bootstrap: !customBackend, gpuIdentity: currentGPUIdentity}
}

func (s *Service) separationPrefs() (model.StemMode, model.ModelVariant, model.ExecutionProvider) {
	s.prefsMu.Lock()
	defer s.prefsMu.Unlock()
	return s.opts.StemMode, s.opts.ModelVariant, s.opts.ExecutionProvider
}
func (s *Service) stemMode() model.StemMode {
	mode, _, _ := s.separationPrefs()
	return mode
}
func (s *Service) modelVariant() model.ModelVariant {
	_, variant, _ := s.separationPrefs()
	return variant
}

func (s *Service) SetHooks(hooks Hooks) { s.hooks = hooks }

func (s *Service) publishModelBootstrap(status model.ModelBootstrapStatus) {
	s.mu.Lock()
	s.modelBootstrap = status
	s.mu.Unlock()
	publishStatus(s.hooks.Model, status)
}

func (s *Service) publishRuntimeStatus(status model.RuntimeStatus) {
	s.mu.Lock()
	s.runtimeStatus = status
	s.mu.Unlock()
	publishStatus(s.hooks.Runtime, status)
}

// updateRuntimeOptions changes a preference. Running jobs keep the values
// they started with, so changes never race a separation.
func (s *Service) updateRuntimeOptions(mutate func(*ServiceOptions)) error {
	s.prefsMu.Lock()
	defer s.prefsMu.Unlock()
	mutate(&s.opts)
	return nil
}

func (s *Service) SetStemMode(mode model.StemMode) error {
	if mode != model.StemModeTwo && mode != model.StemModeFour {
		return fmt.Errorf("invalid stem mode: %s", mode)
	}
	return s.updateRuntimeOptions(func(opts *ServiceOptions) { opts.StemMode = mode })
}

func (s *Service) SetModelVariant(variant model.ModelVariant) error {
	if variant != model.ModelVariantHtdemucs && variant != model.ModelVariantHtdemucsFT {
		return fmt.Errorf("invalid model variant: %s", variant)
	}
	if err := s.updateRuntimeOptions(func(opts *ServiceOptions) { opts.ModelVariant = variant }); err != nil {
		return err
	}
	s.mu.Lock()
	s.modelBootstrap = model.ModelBootstrapStatus{}
	s.mu.Unlock()
	return nil
}

func (s *Service) SetExecutionProvider(provider model.ExecutionProvider) error {
	switch provider {
	case model.ExecutionProviderCPU, model.ExecutionProviderXNNPACK, model.ExecutionProviderWebGPU:
	default:
		return fmt.Errorf("invalid execution provider: %s", provider)
	}
	return s.updateRuntimeOptions(func(opts *ServiceOptions) { opts.ExecutionProvider = provider })
}

func publishProgress(hook func(model.SeparationProgress), songID string, percent uint8) {
	if hook != nil {
		hook(model.SeparationProgress{SongID: songID, Percent: percent})
	}
}
func publishStatus[T any](hook func(T), event T) {
	if hook != nil {
		hook(event)
	}
}
func cmdErr(code model.ErrorCode, err error) *model.CommandError {
	if err == nil {
		return nil
	}
	return &model.CommandError{Code: code, Message: err.Error(), Retryable: true}
}
func ptr[T any](v T) *T { return &v }
