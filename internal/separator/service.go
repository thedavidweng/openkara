package separator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	audiodecode "github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/config"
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
	return &Service{opts: opts, statuses: map[string]model.SeparationStatus{}, cancels: map[string]context.CancelFunc{}, bootstrap: !customBackend}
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

func (s *Service) executionProvider() model.ExecutionProvider {
	_, _, provider := s.separationPrefs()
	return provider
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

func (s *Service) stemDir(ctx context.Context, songID string) string {
	if s.opts.StemStore != nil {
		if dir, err := s.opts.StemStore.StemDirectory(ctx, songID); err == nil && dir != "" {
			return dir
		}
	}
	return filepath.Join(s.opts.AppDataDir, "stems", songID)
}
func stemPathsFor(dir string, mode model.StemMode) model.StemPaths {
	p := model.StemPaths{Vocals: ptr(StemOutputPath(dir, "vocals"))}
	if mode == model.StemModeTwo {
		p.Accomp = ptr(StemOutputPath(dir, "accompaniment"))
	} else {
		p.Drums, p.Bass, p.Other = ptr(StemOutputPath(dir, "drums")), ptr(StemOutputPath(dir, "bass")), ptr(StemOutputPath(dir, "other"))
	}
	return p
}
func stemFilesExist(paths model.StemPaths) bool {
	for _, name := range []*string{paths.Vocals, paths.Accomp, paths.Drums, paths.Bass, paths.Other} {
		if name == nil {
			continue
		}
		if !filepath.IsAbs(*name) {
			// Cloud stem cache records can point at portable remote objects that are
			// intentionally absent locally. The stem store validated them when it
			// returned the record; treat them as available rather than separating
			// the song again.
			continue
		}
		st, err := os.Stat(*name)
		if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return false
		}
	}
	return true
}
func existingStemPaths(dir string, mode model.StemMode) (model.StemPaths, bool) {
	paths := stemPathsFor(dir, mode)
	return paths, stemFilesExist(paths)
}

func stemPathsComplete(paths model.StemPaths, mode model.StemMode) bool {
	if mode == model.StemModeFour {
		return paths.Vocals != nil && paths.Drums != nil && paths.Bass != nil && paths.Other != nil && stemFilesExist(paths)
	}
	return paths.Vocals != nil && paths.Accomp != nil && stemFilesExist(paths)
}
func recordMode(record *StemCacheRecord) model.StemMode {
	if record.Mode != "" {
		return record.Mode
	}
	if record.Paths.Drums != nil && record.Paths.Bass != nil && record.Paths.Other != nil {
		return model.StemModeFour
	}
	return model.StemModeTwo
}
func (s *Service) cachedStemPaths(ctx context.Context, songID string, mode model.StemMode) (model.StemPaths, string, bool, error) {
	if s.opts.StemStore != nil {
		record, err := s.opts.StemStore.LoadStems(ctx, songID)
		if err != nil {
			return model.StemPaths{}, "", false, err
		}
		if record != nil && recordMode(record) == mode && stemPathsComplete(record.Paths, mode) {
			variant := string(record.ModelVariant)
			if variant == "" {
				variant = string(s.modelVariant())
			}
			return record.Paths, variant, true, nil
		}
	}
	paths, hit := existingStemPaths(s.stemDir(ctx, songID), mode)
	if hit && !stemPathsComplete(paths, mode) {
		hit = false
	}
	return paths, string(s.modelVariant()), hit, nil
}
func completedCacheStatus(record StemCacheRecord) model.SeparationStatus {
	variant := string(record.ModelVariant)
	return model.SeparationStatus{SongID: record.SongID, State: model.SeparationCompleted, Percent: 100, CacheHit: true, StemPaths: record.Paths, ModelVariant: &variant}
}
func (s *Service) separationStatus(songID string, state model.SeparationState, paths model.StemPaths) model.SeparationStatus {
	return model.SeparationStatus{SongID: songID, State: state, StemPaths: paths, ModelVariant: ptr(string(s.modelVariant()))}
}
func (s *Service) setStatus(st model.SeparationStatus) {
	s.mu.Lock()
	s.statuses[st.SongID] = st
	s.mu.Unlock()
}
func (s *Service) AllStatuses(ctx context.Context) (map[string]model.SeparationStatus, error) {
	if s.opts.StemStore != nil {
		records, err := s.opts.StemStore.ListStems(ctx)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		for _, record := range records {
			if current, ok := s.statuses[record.SongID]; ok && current.State == model.SeparationRunning {
				continue
			}
			s.statuses[record.SongID] = completedCacheStatus(record)
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]model.SeparationStatus, len(s.statuses))
	for id, st := range s.statuses {
		out[id] = st
	}
	return out, nil
}
func (s *Service) Status(ctx context.Context, songID string) (model.SeparationStatus, error) {
	s.mu.Lock()
	st, ok := s.statuses[songID]
	s.mu.Unlock()
	if ok {
		return st, nil
	}
	if s.opts.StemStore != nil {
		record, err := s.opts.StemStore.LoadStems(ctx, songID)
		if err != nil {
			return model.SeparationStatus{}, err
		}
		if record != nil {
			st = completedCacheStatus(*record)
			s.setStatus(st)
			return st, nil
		}
	}
	return model.SeparationStatus{SongID: songID, State: model.SeparationIdle}, nil
}
func (s *Service) publish(st model.SeparationStatus) {
	switch st.State {
	case model.SeparationCompleted, model.SeparationFailed, model.SeparationIdle:
		publishStatus(s.hooks.Status, st)
	}
}

func (s *Service) Separate(ctx context.Context, songID string) (model.SeparationStatus, error) {
	return s.startSeparation(ctx, songID, s.stemMode(), false)
}
func (s *Service) ReSeparate(ctx context.Context, songID string, mode model.StemMode) (model.SeparationStatus, error) {
	if mode == "" {
		mode = s.stemMode()
	}
	if err := s.DeleteStems(ctx, songID); err != nil {
		return model.SeparationStatus{}, err
	}
	return s.startSeparation(ctx, songID, mode, true)
}
func (s *Service) startSeparation(_ context.Context, songID string, mode model.StemMode, force bool) (model.SeparationStatus, error) {
	if songID == "" {
		return model.SeparationStatus{}, errors.New("song id is empty")
	}
	ctx := context.Background()
	s.mu.Lock()
	if _, running := s.cancels[songID]; running {
		st := s.statuses[songID]
		s.mu.Unlock()
		return st, nil
	}
	s.mu.Unlock()
	if !force {
		paths, variant, hit, err := s.cachedStemPaths(ctx, songID, mode)
		if err != nil {
			return model.SeparationStatus{}, err
		}
		if hit {
			st := s.separationStatus(songID, model.SeparationCompleted, paths)
			st.Percent, st.CacheHit = 100, true
			st.ModelVariant = ptr(variant)
			s.setStatus(st)
			return st, nil
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancels[songID] = cancel
	s.mu.Unlock()
	st := s.separationStatus(songID, model.SeparationRunning, stemPathsFor(s.stemDir(ctx, songID), mode))
	s.setStatus(st)
	go s.runSeparation(runCtx, songID, mode)
	return st, nil
}

func (s *Service) separationFailed(songID string, code model.ErrorCode, err error) model.SeparationStatus {
	return model.SeparationStatus{SongID: songID, State: model.SeparationFailed, Error: cmdErr(code, err)}
}
func (s *Service) saveStemRecord(ctx context.Context, songID string, mode model.StemMode, paths model.StemPaths) error {
	if s.opts.StemStore == nil {
		return nil
	}
	return s.opts.StemStore.SaveStems(ctx, StemCacheRecord{SongID: songID, Mode: mode, ModelVariant: s.modelVariant(), Paths: paths})
}

func (s *Service) runSeparation(ctx context.Context, songID string, mode model.StemMode) {
	finish := func(st model.SeparationStatus) {
		s.mu.Lock()
		delete(s.cancels, songID)
		s.mu.Unlock()
		if st.Error != nil {
			log.Printf("openkara: separation failed: %s: %s", st.Error.Code, st.Error.Message)
		}
		s.setStatus(st)
		s.publish(st)
	}
	_, variant, provider := s.separationPrefs()
	if s.bootstrap {
		// Installed parts are used as they are: updates follow the update
		// policy, and separation has to work offline.
		if !s.engineInstalled() {
			if err := s.PrepareRuntime(ctx); err != nil {
				finish(s.separationFailed(songID, model.ErrRuntimePostDownloadTimeout, err))
				return
			}
		}
		if s.CurrentModelBootstrapStatus().State != model.ModelBootstrapReady {
			if err := s.EnsureModel(ctx, variant); err != nil {
				finish(s.separationFailed(songID, model.ErrModelUnavailable, err))
				return
			}
		}
	}
	if s.opts.LoadPCM == nil {
		finish(s.separationFailed(songID, model.ErrSeparationFailed, errors.New("no PCM loader configured")))
		return
	}
	pcm, err := s.opts.LoadPCM(ctx, songID)
	if err != nil {
		finish(s.separationFailed(songID, model.ErrSeparationFailed, err))
		return
	}
	stemDir := s.stemDir(ctx, songID)
	if err := os.RemoveAll(stemDir); err != nil {
		finish(s.separationFailed(songID, model.ErrSeparationFailed, err))
		return
	}
	backend, err := s.opts.BackendFactory(ctx, managedModelPath(s.opts.AppDataDir, variant), provider)
	if err != nil {
		finish(s.separationFailed(songID, model.ErrExecutionProviderUnavailable, err))
		return
	}
	defer backend.Close()
	progress := func(f float32) {
		pct := uint8(f * 100)
		s.mu.Lock()
		st := s.statuses[songID]
		st.Percent = pct
		s.statuses[songID] = st
		batch := s.batch
		batchProgress := s.batchRunning && s.batch.CurrentSongID != nil && *s.batch.CurrentSongID == songID
		if batchProgress {
			batch.CurrentPercent = pct
			s.batch.CurrentPercent = pct
		}
		s.mu.Unlock()
		publishProgress(s.hooks.Progress, songID, pct)
		if batchProgress {
			publishStatus(s.hooks.Batch, batch)
		}
	}
	err = separatePCM(ctx, backend, pcm, mode, stemDir, progress)
	paths, variantName := stemPathsFor(stemDir, mode), string(variant)
	if err != nil {
		st := model.SeparationStatus{SongID: songID, State: model.SeparationFailed, StemPaths: paths, ModelVariant: &variantName, Error: cmdErr(model.ErrSeparationFailed, err)}
		if errors.Is(err, context.Canceled) {
			st.State, st.Error = model.SeparationIdle, nil
		}
		finish(st)
		return
	}
	st := model.SeparationStatus{SongID: songID, State: model.SeparationCompleted, Percent: 100, StemPaths: paths, ModelVariant: &variantName}
	if err := s.saveStemRecord(ctx, songID, mode, paths); err != nil {
		st.State, st.Error = model.SeparationFailed, cmdErr(model.ErrSeparationFailed, err)
	}
	finish(st)
}
func (s *Service) Cancel(_ context.Context, songID string) error {
	s.mu.Lock()
	cancel, ok := s.cancels[songID]
	s.mu.Unlock()
	if !ok {
		return errors.New("separation is not running")
	}
	cancel()
	return nil
}
func (s *Service) CancelBatch(_ context.Context) error {
	s.mu.Lock()
	cancel := s.batchCancel
	running := s.batchRunning
	s.mu.Unlock()
	if !running || cancel == nil {
		return errors.New("batch separation is not running")
	}
	cancel()
	return nil
}

func (s *Service) DeleteStems(ctx context.Context, songID string) error {
	_ = s.Cancel(ctx, songID)
	err := os.RemoveAll(s.stemDir(ctx, songID))
	if s.opts.StemStore != nil {
		if storeErr := s.opts.StemStore.DeleteStems(ctx, songID); err == nil {
			err = storeErr
		}
	}
	s.mu.Lock()
	delete(s.statuses, songID)
	s.mu.Unlock()
	return err
}
func (s *Service) UpgradeStems(_ context.Context, songID string, _ bool) (model.SeparationStatus, error) {
	return s.startSeparation(context.Background(), songID, model.StemModeFour, false)
}

func decodeStem(path string) (PCM, error) {
	decoded, err := audiodecode.DecodeFile(path)
	if err != nil {
		return PCM{}, err
	}
	return PCM{SampleRateHz: decoded.SampleRate, Channels: decoded.Channels, Samples: decoded.Samples}, nil
}
func mixAccompaniment(drums, bass, other PCM) ([]float32, error) {
	if drums.SampleRateHz != bass.SampleRateHz || drums.SampleRateHz != other.SampleRateHz || drums.Channels != bass.Channels || drums.Channels != other.Channels {
		return nil, errors.New("stem timelines do not match")
	}
	length := max(len(drums.Samples), len(bass.Samples), len(other.Samples))
	mixed := make([]float32, length)
	var peak float32
	for i := range mixed {
		for _, pcm := range []PCM{drums, bass, other} {
			if i < len(pcm.Samples) {
				mixed[i] += pcm.Samples[i]
			}
		}
		peak = max(peak, float32(math.Abs(float64(mixed[i]))))
	}
	if peak > 1 {
		for i := range mixed {
			mixed[i] /= peak
		}
	}
	return mixed, nil
}

func (s *Service) localStemPath(ctx context.Context, songID, path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	if s.opts.MaterializeStem == nil {
		return "", fmt.Errorf("stem %s is remote-only and no remote cache is configured", path)
	}
	return s.opts.MaterializeStem(ctx, songID, path)
}

func (s *Service) DowngradeStems(ctx context.Context, songID string) (model.SeparationStatus, error) {
	if songID == "" {
		return model.SeparationStatus{}, errors.New("song id is empty")
	}
	s.mu.Lock()
	_, running := s.cancels[songID]
	s.mu.Unlock()
	if running {
		return model.SeparationStatus{}, errors.New("separation is running")
	}
	paths, variant, hit, err := s.cachedStemPaths(ctx, songID, model.StemModeFour)
	if err != nil {
		return model.SeparationStatus{}, err
	}
	if !hit {
		return model.SeparationStatus{}, errors.New("four-stem cache is missing or incomplete")
	}
	localVocals, err := s.localStemPath(ctx, songID, *paths.Vocals)
	if err != nil {
		return model.SeparationStatus{}, fmt.Errorf("vocals stem is unavailable: %w", err)
	}
	decoded := map[string]PCM{}
	localOptional := map[string]string{}
	for stem, path := range map[string]*string{"drums": paths.Drums, "bass": paths.Bass, "other": paths.Other} {
		localPath, err := s.localStemPath(ctx, songID, *path)
		if err != nil {
			return model.SeparationStatus{}, fmt.Errorf("%s stem is unavailable: %w", stem, err)
		}
		localOptional[stem] = localPath
		pcm, err := decodeStem(localPath)
		if err != nil {
			return model.SeparationStatus{}, fmt.Errorf("%s stem is missing or invalid: %w", stem, err)
		}
		decoded[stem] = pcm
	}
	mixed, err := mixAccompaniment(decoded["drums"], decoded["bass"], decoded["other"])
	if err != nil {
		return model.SeparationStatus{}, err
	}
	dir := s.stemDir(ctx, songID)
	sink := newStemSink(dir, "accompaniment")
	if err = sink.Write(mixed); err == nil {
		err = sink.Close()
	}
	if err != nil {
		sink.Discard()
		return model.SeparationStatus{}, err
	}
	accomp := StemOutputPath(dir, "accompaniment")
	vocals := localVocals
	twoStemPaths := model.StemPaths{Vocals: &vocals, Accomp: &accomp}
	remoteOptional := []string{}
	for _, path := range []*string{paths.Drums, paths.Bass, paths.Other} {
		if path != nil && !filepath.IsAbs(*path) {
			remoteOptional = append(remoteOptional, *path)
		}
	}
	if len(remoteOptional) != 0 && s.opts.QueueStemDelete != nil {
		if err := s.opts.QueueStemDelete(ctx, songID, remoteOptional); err != nil {
			return model.SeparationStatus{}, err
		}
	}
	if err := s.saveStemRecord(ctx, songID, model.StemModeTwo, twoStemPaths); err != nil {
		return model.SeparationStatus{}, err
	}
	for _, path := range localOptional {
		_ = os.Remove(path)
	}
	st := model.SeparationStatus{SongID: songID, State: model.SeparationCompleted, Percent: 100, StemPaths: twoStemPaths, ModelVariant: ptr(variant)}
	s.setStatus(st)
	s.publish(st)
	return st, nil
}

func (s *Service) StartBatch(ctx context.Context, songIDs []string) error {
	if len(songIDs) == 0 {
		return errors.New("batch song list is empty")
	}
	// Main counts songs that already have stems as skipped up front, so the
	// progress total covers only the songs that will actually run.
	mode := s.stemMode()
	toSeparate := make([]string, 0, len(songIDs))
	skipped := 0
	for _, id := range songIDs {
		if _, _, hit, _ := s.cachedStemPaths(ctx, id, mode); hit {
			skipped++
		} else {
			toSeparate = append(toSeparate, id)
		}
	}
	s.mu.Lock()
	if s.batchRunning {
		s.mu.Unlock()
		return errors.New("batch separation already running")
	}
	runCtx, cancel := context.WithCancel(context.Background())
	s.batchRunning, s.batchCancel = true, cancel
	s.batch = model.BatchSeparationStatus{Total: len(toSeparate), Skipped: skipped}
	initial := s.batch
	s.mu.Unlock()
	go s.runBatch(runCtx, toSeparate, mode)
	publishStatus(s.hooks.Batch, initial)
	return nil
}
func (s *Service) batchAdd(fn func(*model.BatchSeparationStatus)) model.BatchSeparationStatus {
	s.mu.Lock()
	fn(&s.batch)
	out := s.batch
	s.mu.Unlock()
	return out
}
func (s *Service) publishBatch() {
	publishStatus(s.hooks.Batch, s.batchAdd(func(*model.BatchSeparationStatus) {}))
}
func (s *Service) runBatch(ctx context.Context, ids []string, mode model.StemMode) {
batch:
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		s.batchAdd(func(b *model.BatchSeparationStatus) { b.CurrentSongID, b.CurrentPercent = &id, 0 })
		s.publishBatch()
		_, _, hit, err := s.cachedStemPaths(ctx, id, mode)
		if hit {
			s.batchAdd(func(b *model.BatchSeparationStatus) { b.Skipped++ })
			continue
		}
		if err != nil {
			s.batchAdd(func(b *model.BatchSeparationStatus) { b.Failed++ })
			continue
		}
		s.setStatus(s.separationStatus(id, model.SeparationRunning, stemPathsFor(s.stemDir(ctx, id), mode)))
		songCtx, cancelSong := context.WithCancel(ctx)
		s.mu.Lock()
		s.cancels[id] = cancelSong
		s.mu.Unlock()
		s.runSeparation(songCtx, id, mode)
		s.mu.Lock()
		st := s.statuses[id]
		s.mu.Unlock()
		if ctx.Err() != nil {
			break
		}
		switch st.State {
		case model.SeparationCompleted:
			s.batchAdd(func(b *model.BatchSeparationStatus) { b.Completed++ })
		case model.SeparationFailed:
			s.batchAdd(func(b *model.BatchSeparationStatus) { b.Failed++ })
			if st.Error != nil && (st.Error.Code == model.ErrRuntimePostDownloadTimeout || st.Error.Code == model.ErrModelUnavailable) {
				// Without an engine or model every other song fails the same
				// way, after downloading it again.
				s.batchAdd(func(b *model.BatchSeparationStatus) { b.Failed = b.Total - b.Completed })
				break batch
			}
		}
		s.batchAdd(func(b *model.BatchSeparationStatus) { b.CurrentPercent = st.Percent })
		s.publishBatch()
	}
	final := s.batchAdd(func(b *model.BatchSeparationStatus) {
		if ctx.Err() != nil {
			b.Skipped += b.Total - b.Completed - b.Skipped - b.Failed
		}
		b.CurrentSongID, b.CurrentPercent = nil, 0
	})
	s.mu.Lock()
	s.batchRunning = false
	s.batchCancel = nil
	s.mu.Unlock()
	publishStatus(s.hooks.Batch, final)
}

func (s *Service) stemsRoot(ctx context.Context) string {
	return filepath.Dir(s.stemDir(ctx, "maintenance"))
}
func pathSize(path string) uint64 {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return 0
	}
	return uint64(st.Size())
}
func directorySize(root string) (uint64, error) {
	var total uint64
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			if st, err := entry.Info(); err == nil {
				total += uint64(st.Size())
			}
		}
		return nil
	})
	if os.IsNotExist(err) {
		return 0, nil
	}
	return total, err
}
func (s *Service) EstimateStemsSize(ctx context.Context) (uint64, error) {
	return directorySize(s.stemsRoot(ctx))
}
func downgradeSavings(record StemCacheRecord) uint64 {
	var sum uint64
	for _, path := range []*string{record.Paths.Drums, record.Paths.Bass, record.Paths.Other} {
		if path != nil {
			sum += pathSize(*path)
		}
	}
	vocals := uint64(0)
	if record.Paths.Vocals != nil {
		vocals = pathSize(*record.Paths.Vocals)
	}
	if vocals >= sum {
		return 0
	}
	return sum - vocals
}
func (s *Service) stemRecords(ctx context.Context) ([]StemCacheRecord, error) {
	if s.opts.StemStore == nil {
		return nil, nil
	}
	return s.opts.StemStore.ListStems(ctx)
}
func (s *Service) EstimateDowngradeSavings(ctx context.Context) (uint64, error) {
	records, err := s.stemRecords(ctx)
	if err != nil {
		return 0, err
	}
	var total uint64
	for _, record := range records {
		if recordMode(&record) == model.StemModeFour {
			total += downgradeSavings(record)
		}
	}
	return total, nil
}
func (s *Service) DowngradeAllToTwoStem(ctx context.Context) (model.DowngradeStemsResult, error) {
	records, err := s.stemRecords(ctx)
	if err != nil {
		return model.DowngradeStemsResult{}, err
	}
	result := model.DowngradeStemsResult{}
	for _, record := range records {
		if recordMode(&record) != model.StemModeFour {
			continue
		}
		savings := downgradeSavings(record)
		if _, err := s.DowngradeStems(ctx, record.SongID); err != nil {
			return result, err
		}
		result.DowngradedCount++
		result.FreedBytes += savings
	}
	return result, nil
}
func (s *Service) DeleteAllStems(ctx context.Context) (model.DeleteStemsResult, error) {
	records, err := s.stemRecords(ctx)
	if err != nil {
		return model.DeleteStemsResult{}, err
	}
	root := s.stemsRoot(ctx)
	before, err := directorySize(root)
	if err != nil {
		return model.DeleteStemsResult{}, err
	}
	for _, record := range records {
		if err := s.opts.StemStore.DeleteStems(ctx, record.SongID); err != nil {
			return model.DeleteStemsResult{}, err
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return model.DeleteStemsResult{}, err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
			return model.DeleteStemsResult{}, err
		}
	}
	after, err := directorySize(root)
	if err != nil {
		return model.DeleteStemsResult{}, err
	}
	s.mu.Lock()
	s.statuses = map[string]model.SeparationStatus{}
	s.mu.Unlock()
	freed := uint64(0)
	if before > after {
		freed = before - after
	}
	return model.DeleteStemsResult{DeletedCount: len(records), FreedBytes: freed}, nil
}

// fetchCatalog returns the published catalog. Update checks use it directly,
// so being offline is reported instead of passing for "up to date".
func (s *Service) fetchCatalog() (*VerifiedCatalog, error) {
	catalog, err := FetchStableCatalog(s.opts.HTTPClient)
	if err != nil {
		var unsupported *UnsupportedCatalogFormatError
		if errors.As(err, &unsupported) && s.hooks.CatalogUnsupported != nil {
			s.hooks.CatalogUnsupported(unsupported.Schema)
		}
		return nil, err
	}
	s.catalogMu.Lock()
	s.catalog = catalog
	s.catalogMu.Unlock()
	return catalog, nil
}

// stableCatalog falls back to the newest catalog known offline, so installs
// keep working when only the catalog is unreachable.
func (s *Service) stableCatalog() (*VerifiedCatalog, error) {
	if catalog, err := s.fetchCatalog(); err == nil {
		return catalog, nil
	}
	embedded, embeddedErr := EmbeddedCatalog()
	if embeddedErr != nil {
		return nil, embeddedErr
	}
	s.catalogMu.Lock()
	cached := s.catalog
	if cached == nil || cached.Generation < embedded.Generation {
		s.catalog = embedded
		cached = embedded
	}
	s.catalogMu.Unlock()
	return cached, nil
}

// CatalogIdentity reports the newest verified catalog known to this process.
func (s *Service) CatalogIdentity() (generation uint64, releaseID string) {
	s.catalogMu.Lock()
	catalog := s.catalog
	s.catalogMu.Unlock()
	if catalog == nil {
		catalog, _ = EmbeddedCatalog()
	}
	if catalog == nil {
		return 0, ""
	}
	return catalog.Generation, catalog.ReleaseID
}
func (s *Service) ModelBootstrapStatus(ctx context.Context) (model.ModelBootstrapStatus, error) {
	s.mu.Lock()
	if s.modelBootstrap.State != "" {
		status := s.modelBootstrap
		s.mu.Unlock()
		return status, nil
	}
	s.mu.Unlock()
	status, err := s.ModelStatus(ctx, nil)
	if err != nil {
		return model.ModelBootstrapStatus{}, err
	}
	path := managedModelPath(s.opts.AppDataDir, s.modelVariant())
	state := model.ModelBootstrapPending
	if status.Downloaded {
		state = model.ModelBootstrapReady
	} else if status.LegacyInstallPresent {
		state = model.ModelBootstrapOutdated
	}
	return model.ModelBootstrapStatus{State: state, ModelPath: path}, nil
}

func (s *Service) ModelStatus(_ context.Context, variant *model.ModelVariant) (model.ModelStatus, error) {
	v := s.modelVariant()
	if variant != nil {
		v = *variant
	}
	d, err := embeddedModelDownload(v)
	if err != nil {
		return model.ModelStatus{}, err
	}
	name := managedModelPath(s.opts.AppDataDir, v)
	meta := readModelMeta(name)
	downloaded := meta != nil && modelFileValid(name, meta)
	_, statErr := os.Stat(name)
	status := model.ModelStatus{Variant: string(v), Downloaded: downloaded, LegacyInstallPresent: statErr == nil && !downloaded, PinnedVersion: d.Tag}
	if meta != nil {
		status.InstalledVersion = &meta.Version
	}
	if st, err := os.Stat(name); err == nil {
		size := uint64(st.Size())
		status.FileSizeBytes = &size
	}
	return status, nil
}

// CurrentModelBootstrapStatus derives the startup model state from the
// verified installation identity on disk. A valid artifact from a newer
// catalog generation is ready; an unidentified file is legacy/outdated.
func (s *Service) CurrentModelBootstrapStatus() model.ModelBootstrapStatus {
	path := managedModelPath(s.opts.AppDataDir, s.modelVariant())
	if meta := readModelMeta(path); meta != nil && modelFileValid(path, meta) {
		return model.ModelBootstrapStatus{State: model.ModelBootstrapReady, ModelPath: path}
	}
	if _, err := os.Stat(path); err == nil {
		return model.ModelBootstrapStatus{State: model.ModelBootstrapOutdated, ModelPath: path}
	}
	return model.ModelBootstrapStatus{State: model.ModelBootstrapPending, ModelPath: path}
}

// BootstrapStartup publishes the on-disk bootstrap states and downloads the
// active model in the background when first-run setup has not completed.
func (s *Service) BootstrapStartup(ctx context.Context) error {
	s.startInstalledRuntime()
	status := s.CurrentModelBootstrapStatus()
	s.publishModelBootstrap(status)
	if status.State != model.ModelBootstrapPending {
		return nil
	}
	return s.EnsureModel(ctx, s.modelVariant())
}

// startInstalledRuntime loads the engine found on disk. It holds the install
// lock so an install started meanwhile cannot activate the same candidate.
func (s *Service) startInstalledRuntime() {
	s.runtimeInstallMu.Lock()
	defer s.runtimeInstallMu.Unlock()
	if s.bootstrap {
		removeInstallLeftovers(s.opts.AppDataDir)
	}
	s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	if s.bootstrap {
		_ = s.activatePendingCandidate()
		_ = s.probeActiveRuntime()
	}
}

func (s *Service) DeleteModel(ctx context.Context, variant model.ModelVariant) error {
	if variant != model.ModelVariantHtdemucs && variant != model.ModelVariantHtdemucsFT {
		return fmt.Errorf("invalid model variant: %s", variant)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	s.modelInstallMu.Lock()
	defer s.modelInstallMu.Unlock()
	path := managedModelPath(s.opts.AppDataDir, variant)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(modelMetaPath(path)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(path + ".verified.json"); err != nil && !os.IsNotExist(err) {
		return err
	}
	if variant == s.modelVariant() {
		s.publishModelBootstrap(s.CurrentModelBootstrapStatus())
	}
	return nil
}

// EnsureModel installs the model, and the separation engine when there is none.
// An engine failure is published as the runtime status; the model stays usable.
func (s *Service) EnsureModel(ctx context.Context, variant model.ModelVariant) error {
	s.modelInstallMu.Lock()
	defer s.modelInstallMu.Unlock()
	st := model.ModelBootstrapStatus{ModelPath: managedModelPath(s.opts.AppDataDir, variant)}
	fail := func(err error) error {
		st.State, st.Error = model.ModelBootstrapFailed, cmdErr(model.ErrModelUnavailable, err)
		s.publishModelBootstrap(st)
		return err
	}
	catalog, err := s.stableCatalog()
	if err != nil {
		return fail(err)
	}
	d, err := modelDownloadFromCatalog(catalog, variant)
	if err != nil {
		return fail(err)
	}
	st.State, st.TotalBytes = model.ModelBootstrapDownloading, &d.Size
	s.publishModelBootstrap(st)
	progress := func(done uint64, total *uint64) {
		st.DownloadedBytes, st.TotalBytes = &done, total
		s.publishModelBootstrap(st)
	}
	if err := installModel(ctx, s.opts.HTTPClient, s.opts.AppDataDir, d, catalog.Generation, progress); err != nil {
		return fail(err)
	}
	st.State = model.ModelBootstrapReady
	s.publishModelBootstrap(st)
	if s.bootstrap && !s.engineInstalled() {
		_ = s.PrepareRuntime(ctx)
	}
	return nil
}

func (s *Service) ModelUpdateReport(context.Context) (model.ModelUpdateReport, error) {
	catalog, err := s.fetchCatalog()
	if err != nil {
		return model.ModelUpdateReport{}, err
	}
	report := model.ModelUpdateReport{Generation: catalog.Generation, ReleaseID: catalog.ReleaseID}
	for _, variant := range []model.ModelVariant{model.ModelVariantHtdemucs, model.ModelVariantHtdemucsFT} {
		d, err := modelDownloadFromCatalog(catalog, variant)
		if err != nil {
			continue
		}
		name := managedModelPath(s.opts.AppDataDir, variant)
		meta := readModelMeta(name)
		_, statErr := os.Stat(name)
		check := model.ModelUpdateCheck{Variant: string(variant), State: model.ModelUpdateNotInstalled, AvailableVersion: d.Tag, AvailableBytes: d.Size}
		if meta != nil && modelFileValid(name, meta) {
			check.State, check.InstalledVersion = model.ModelUpdateAvailable, &meta.Version
			if meta.ArtifactID == d.ArtifactID && strings.EqualFold(meta.SHA256, d.SHA256) {
				check.State = model.ModelUpdateUpToDate
			}
		} else if statErr == nil {
			check.State = model.ModelUpdateInstalledWithoutIdentity
		}
		report.Models = append(report.Models, check)
	}
	return report, nil
}
func (s *Service) InstallModelUpdate(ctx context.Context, variant model.ModelVariant) error {
	return s.EnsureModel(ctx, variant)
}

func (s *Service) runtimeArtifact() (*VerifiedCatalog, *CatalogRuntime, *CatalogPlugin, error) {
	catalog, err := s.stableCatalog()
	if err != nil {
		return nil, nil, nil, err
	}
	rt, err := ResolveRuntime(&catalog.Manifest, CurrentTargetTriple())
	if err != nil {
		return nil, nil, nil, err
	}
	return catalog, rt, ResolveWebGPUPlugin(&catalog.Manifest, CurrentTargetTriple()), nil
}

// CurrentRuntimeStatus derives the runtime state from the active installation
// record and the process-committed library. A newer active installation cannot
// be used by this process once another runtime was committed, so it is a
// restart-required candidate.
func (s *Service) CurrentRuntimeStatus() model.RuntimeStatus {
	active := readActiveRuntime(s.opts.AppDataDir)
	if active == nil {
		// Another version was installed after the loaded one was deleted.
		if candidate := readCandidateRuntime(s.opts.AppDataDir); candidate != nil && committedRuntimePath() != "" {
			return model.RuntimeStatus{State: model.RuntimeCandidateReadyRestartRequired, CandidateVersion: &candidate.Version, RestartRequired: true, TargetTriple: CurrentTargetTriple()}
		}
		state := model.RuntimeMissing
		if _, err := os.Stat(activeRuntimePath(s.opts.AppDataDir)); err == nil {
			state = model.RuntimeCorrupt
		}
		return model.RuntimeStatus{State: state, TargetTriple: CurrentTargetTriple()}
	}
	status := model.RuntimeStatus{
		State:            model.RuntimeReady,
		RuntimePath:      active.libraryPath(s.opts.AppDataDir),
		Version:          active.Version,
		ActiveArtifactID: &active.ArtifactID,
		TargetTriple:     CurrentTargetTriple(),
	}
	committed := committedRuntimePath()
	if candidate := readCandidateRuntime(s.opts.AppDataDir); candidate != nil && committed != "" && candidate.libraryPath(s.opts.AppDataDir) != committed {
		status.State = model.RuntimeCandidateReadyRestartRequired
		status.CandidateVersion = &candidate.Version
		status.RestartRequired = true
	} else if committed != "" && committed != active.libraryPath(s.opts.AppDataDir) {
		status.State = model.RuntimeCandidateReadyRestartRequired
		status.CandidateVersion = &active.Version
		status.RestartRequired = true
	}
	return status
}

func (s *Service) probeActiveRuntime() error {
	active := readActiveRuntime(s.opts.AppDataDir)
	if active == nil || committedRuntimePath() != "" {
		return nil
	}
	status := s.CurrentRuntimeStatus()
	status.State = model.RuntimeProbing
	status.DownloadedBytes, status.TotalBytes, status.Error, status.FailurePhase = nil, nil, nil, ""
	s.publishRuntimeStatus(status)
	_, _, provider := s.separationPrefs()
	if err := s.opts.CommitRuntime(active.libraryPath(s.opts.AppDataDir), EffectiveProvider(provider), active.webgpuPath(s.opts.AppDataDir)); err != nil {
		status = s.CurrentRuntimeStatus()
		status.State = model.RuntimeFailed
		status.Error = cmdErr(model.ErrExecutionProviderUnavailable, err)
		status.FailurePhase = model.RuntimeFailureProbe
		s.publishRuntimeStatus(status)
		return err
	}
	s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	return nil
}

// activatePendingCandidate probes a staged replacement in a fresh process,
// then activates it. If probing fails, the previous active runtime is still
// intact because staging never replaced it.
func (s *Service) activatePendingCandidate() error {
	candidate := readCandidateRuntime(s.opts.AppDataDir)
	if candidate == nil {
		return nil
	}
	if committed := committedRuntimePath(); committed != "" && committed != candidate.libraryPath(s.opts.AppDataDir) {
		return nil
	}
	previous := readActiveRuntime(s.opts.AppDataDir)
	base := s.CurrentRuntimeStatus()
	base.RuntimePath = candidate.libraryPath(s.opts.AppDataDir)
	base.Version = candidate.Version
	base.ActiveArtifactID = &candidate.ArtifactID
	base.TargetTriple = CurrentTargetTriple()
	base.DownloadedBytes, base.TotalBytes, base.Error, base.FailurePhase = nil, nil, nil, ""
	base.State = model.RuntimeProbing
	s.publishRuntimeStatus(base)
	fail := func(err error, phase model.RuntimeBootstrapFailurePhase) error {
		_ = os.Remove(candidateRuntimePath(s.opts.AppDataDir))
		if previous == nil || previous.ArtifactID != candidate.ArtifactID {
			_ = os.RemoveAll(runtimeDir(s.opts.AppDataDir, candidate.ArtifactID))
		}
		status := base
		status.State = model.RuntimeFailed
		if previous != nil {
			status.State = model.RuntimeActivationFailedPreviousRestored
		}
		status.Error = cmdErr(model.ErrExecutionProviderUnavailable, err)
		status.FailurePhase = phase
		s.publishRuntimeStatus(status)
		return err
	}
	_, _, provider := s.separationPrefs()
	if err := s.opts.CommitRuntime(candidate.libraryPath(s.opts.AppDataDir), EffectiveProvider(provider), candidate.webgpuPath(s.opts.AppDataDir)); err != nil {
		return fail(err, model.RuntimeFailureProbe)
	}
	base.State = model.RuntimeActivating
	s.publishRuntimeStatus(base)
	if _, err := activateCandidateRuntime(s.opts.AppDataDir); err != nil {
		return fail(err, model.RuntimeFailureActivate)
	}
	s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	return nil
}

func (s *Service) installRuntimeWithStatus(ctx context.Context, rt *CatalogRuntime, plugin *CatalogPlugin) error {
	s.runtimeInstallMu.Lock()
	defer s.runtimeInstallMu.Unlock()
	if s.engineBroken() {
		if err := deleteRuntimeFiles(s.opts.AppDataDir); err != nil {
			return err
		}
	}
	active := readActiveRuntime(s.opts.AppDataDir)
	alreadyInstalled := active.matches(rt)
	state := model.RuntimeDownloading
	if active != nil {
		state = model.RuntimeDownloadingCandidate
	}
	st := model.RuntimeStatus{State: state, TargetTriple: CurrentTargetTriple(), TotalBytes: &rt.ByteSize, Version: rt.Runtime.Version}
	if !alreadyInstalled {
		s.publishRuntimeStatus(st)
	}
	failurePhase := model.RuntimeFailureDownload
	installingPublished := false
	progress := func(done uint64, total *uint64) {
		st.DownloadedBytes, st.TotalBytes = &done, total
		if total != nil && *total != 0 && done >= *total {
			failurePhase = model.RuntimeFailureInstall
			if !installingPublished && !alreadyInstalled {
				installingPublished = true
				st.State = model.RuntimeInstalling
				st.DownloadedBytes, st.TotalBytes = nil, nil
			}
		}
		s.publishRuntimeStatus(st)
	}
	if _, err := installRuntime(ctx, s.opts.HTTPClient, s.opts.AppDataDir, rt, plugin, progress); err != nil {
		st.State, st.Error = model.RuntimeFailed, cmdErr(model.ErrRuntimePostDownloadTimeout, err)
		st.FailurePhase = failurePhase
		s.publishRuntimeStatus(st)
		return err
	}
	hadCandidate := readCandidateRuntime(s.opts.AppDataDir) != nil
	if err := s.activatePendingCandidate(); err != nil {
		return err
	}
	if !hadCandidate && readCandidateRuntime(s.opts.AppDataDir) == nil {
		if err := s.probeActiveRuntime(); err != nil {
			return err
		}
	}
	s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	return nil
}

// engineBroken reports that the installed engine failed to load, so installing
// has to download it again.
func (s *Service) engineBroken() bool {
	s.mu.Lock()
	status := s.runtimeStatus
	s.mu.Unlock()
	return committedRuntimePath() == "" && status.State == model.RuntimeFailed && status.FailurePhase == model.RuntimeFailureProbe
}

// engineInstalled reports a usable engine, loaded or waiting for a restart.
func (s *Service) engineInstalled() bool {
	return !s.engineBroken() && (readActiveRuntime(s.opts.AppDataDir) != nil || readCandidateRuntime(s.opts.AppDataDir) != nil)
}

// PrepareRuntime installs the current separation engine, or updates the
// installed one. Every failure is also published as the runtime status.
func (s *Service) PrepareRuntime(ctx context.Context) error {
	_, rt, plugin, err := s.runtimeArtifact()
	if err != nil {
		status := s.CurrentRuntimeStatus()
		status.State, status.FailurePhase = model.RuntimeFailed, model.RuntimeFailureDownload
		status.Error = cmdErr(model.ErrRuntimePostDownloadTimeout, err)
		s.publishRuntimeStatus(status)
		return err
	}
	return s.installRuntimeWithStatus(ctx, rt, plugin)
}

func (s *Service) RuntimeBootstrapStatus(_ context.Context) (model.RuntimeStatus, error) {
	s.mu.Lock()
	if s.runtimeStatus.State != "" {
		status := s.runtimeStatus
		s.mu.Unlock()
		return status, nil
	}
	s.mu.Unlock()
	active := readActiveRuntime(s.opts.AppDataDir)
	if active == nil {
		return model.RuntimeStatus{State: model.RuntimeMissing, TargetTriple: CurrentTargetTriple()}, nil
	}
	path := active.libraryPath(s.opts.AppDataDir)
	state := model.RuntimeReady
	if committed := committedRuntimePath(); committed != "" && committed != path {
		state = model.RuntimeCandidateReadyRestartRequired
	}
	return model.RuntimeStatus{State: state, RuntimePath: path, Version: active.Version, ActiveArtifactID: &active.ArtifactID, TargetTriple: CurrentTargetTriple(), RestartRequired: state == model.RuntimeCandidateReadyRestartRequired}, nil
}

func (s *Service) DeleteRuntime(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	s.runtimeInstallMu.Lock()
	defer s.runtimeInstallMu.Unlock()
	err := deleteRuntimeFiles(s.opts.AppDataDir)
	if err == nil {
		s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	}
	return err
}
func (s *Service) RuntimeUpdateReport(context.Context) (model.RuntimeUpdateReport, error) {
	catalog, err := s.fetchCatalog()
	if err != nil {
		return model.RuntimeUpdateReport{}, err
	}
	return s.runtimeUpdateReport(catalog)
}
func (s *Service) runtimeUpdateReport(catalog *VerifiedCatalog) (model.RuntimeUpdateReport, error) {
	rt, err := ResolveRuntime(&catalog.Manifest, CurrentTargetTriple())
	if err != nil {
		return model.RuntimeUpdateReport{}, err
	}
	report := model.RuntimeUpdateReport{Generation: catalog.Generation, ReleaseID: catalog.ReleaseID, TargetTriple: CurrentTargetTriple(), State: model.ModelUpdateNotInstalled, AvailableVersion: rt.Runtime.Version, AvailableBytes: rt.ByteSize}
	if active := readActiveRuntime(s.opts.AppDataDir); active != nil {
		report.State, report.InstalledVersion = model.ModelUpdateAvailable, &active.Version
		report.RestartRequired = true
		if active.upToDate(rt, ResolveWebGPUPlugin(&catalog.Manifest, CurrentTargetTriple())) {
			report.State = model.ModelUpdateUpToDate
		}
	}
	if report.State == model.ModelUpdateAvailable || report.State == model.ModelUpdateInstalledWithoutIdentity {
		if status, err := s.RuntimeBootstrapStatus(context.Background()); err == nil && (status.State == model.RuntimeReady || status.State == model.RuntimeActivationFailedPreviousRestored) {
			status.State = model.RuntimeUpdateAvailable
			status.CandidateVersion = &rt.Runtime.Version
			s.publishRuntimeStatus(status)
		}
	}
	return report, nil
}

// applyRuntimeUpdatePolicy performs the one-shot update check main runs
// shortly after startup. Initial runtime installation belongs to bootstrap;
// this worker only handles replacing an existing runtime.
func (s *Service) applyRuntimeUpdatePolicy(ctx context.Context, policy config.UpdatePolicy, catalog *VerifiedCatalog) error {
	if policy == config.UpdateManual {
		return nil
	}
	rt, err := ResolveRuntime(&catalog.Manifest, CurrentTargetTriple())
	if err != nil {
		return err
	}
	plugin := ResolveWebGPUPlugin(&catalog.Manifest, CurrentTargetTriple())
	active := readActiveRuntime(s.opts.AppDataDir)
	if active == nil || active.upToDate(rt, plugin) {
		return nil
	}
	if policy == config.UpdateAutoDownload {
		return s.installRuntimeWithStatus(ctx, rt, plugin)
	}
	status := s.CurrentRuntimeStatus()
	if status.State == model.RuntimeReady {
		status.State = model.RuntimeUpdateAvailable
		status.CandidateVersion = &rt.Runtime.Version
		s.publishRuntimeStatus(status)
	}
	return nil
}

// CheckRuntimeUpdatePolicy fetches the current catalog and applies the
// configured runtime update policy once.
func (s *Service) CheckRuntimeUpdatePolicy(ctx context.Context, policy config.UpdatePolicy) error {
	if policy == config.UpdateManual {
		return nil
	}
	catalog, err := s.stableCatalog()
	if err != nil {
		return err
	}
	return s.applyRuntimeUpdatePolicy(ctx, policy, catalog)
}
