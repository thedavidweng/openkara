package separator

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/thedavidweng/openkara/internal/contracts"
	"github.com/thedavidweng/openkara/internal/events"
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
}

type ServiceOptions struct {
	AppDataDir        string
	Bus               *events.Bus
	LoadPCM           LoadPCMFunc
	BackendFactory    BackendFactory
	HTTPClient        HTTPClient
	StemMode          model.StemMode
	ModelVariant      model.ModelVariant
	ExecutionProvider model.ExecutionProvider
	StemFormat        StemFormat
	StemStore         StemStore
}

type Service struct {
	opts         ServiceOptions
	mu           sync.Mutex
	statuses     map[string]model.SeparationStatus
	cancels      map[string]context.CancelFunc
	batch        model.BatchSeparationStatus
	batchRunning bool
	batchCancel  context.CancelFunc
	bootstrap    bool
}

var _ contracts.SeparatorService = (*Service)(nil)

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
	return &Service{opts: opts, statuses: map[string]model.SeparationStatus{}, cancels: map[string]context.CancelFunc{}, bootstrap: !customBackend}
}
func publishEvent[T any](bus *events.Bus, topic events.Topic[T], event T) {
	if bus != nil {
		events.Publish(bus, topic, event)
	}
}
func cmdErr(code model.ErrorCode, err error) *model.CommandError {
	if err == nil {
		return nil
	}
	return &model.CommandError{Code: code, Message: err.Error(), Retryable: true}
}
func ptr[T any](v T) *T { return &v }

func (s *Service) stemFormat() StemFormat { return resolveStemFormat(s.opts.StemFormat) }
func (s *Service) stemDir(ctx context.Context, songID string) string {
	if s.opts.StemStore != nil {
		if dir, err := s.opts.StemStore.StemDirectory(ctx, songID); err == nil && dir != "" {
			return dir
		}
	}
	return filepath.Join(s.opts.AppDataDir, "stems", songID)
}
func stemPathsFor(dir string, mode model.StemMode, format StemFormat) model.StemPaths {
	p := model.StemPaths{Vocals: ptr(StemOutputPath(dir, "vocals", format))}
	if mode == model.StemModeTwo {
		p.Accomp = ptr(StemOutputPath(dir, "accompaniment", format))
	} else {
		p.Drums, p.Bass, p.Other = ptr(StemOutputPath(dir, "drums", format)), ptr(StemOutputPath(dir, "bass", format)), ptr(StemOutputPath(dir, "other", format))
	}
	return p
}
func stemFilesExist(paths model.StemPaths) bool {
	for _, name := range []*string{paths.Vocals, paths.Accomp, paths.Drums, paths.Bass, paths.Other} {
		if name != nil {
			st, err := os.Stat(*name)
			if err != nil || st.Size() == 0 {
				return false
			}
		}
	}
	return true
}
func existingStemPaths(dir string, mode model.StemMode, format StemFormat) (model.StemPaths, bool) {
	paths := stemPathsFor(dir, mode, format)
	return paths, stemFilesExist(paths)
}
func (s *Service) separationStatus(songID string, state model.SeparationState, paths model.StemPaths) model.SeparationStatus {
	return model.SeparationStatus{SongID: songID, State: state, StemPaths: paths, ModelVariant: ptr(string(s.opts.ModelVariant))}
}
func (s *Service) setStatus(st model.SeparationStatus) {
	s.mu.Lock()
	s.statuses[st.SongID] = st
	s.mu.Unlock()
}
func (s *Service) Status(ctx context.Context, songID string) (model.SeparationStatus, error) {
	s.mu.Lock()
	st, ok := s.statuses[songID]
	s.mu.Unlock()
	if ok {
		return st, nil
	}
	paths, hit := existingStemPaths(s.stemDir(ctx, songID), s.opts.StemMode, s.stemFormat())
	st = s.separationStatus(songID, model.SeparationIdle, paths)
	if hit {
		st.State, st.Percent, st.CacheHit = model.SeparationCompleted, 100, true
	}
	return st, nil
}
func (s *Service) AllStatuses(context.Context) (map[string]model.SeparationStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]model.SeparationStatus, len(s.statuses))
	for id, st := range s.statuses {
		out[id] = st
	}
	return out, nil
}
func (s *Service) publish(st model.SeparationStatus) {
	switch st.State {
	case model.SeparationCompleted:
		publishEvent(s.opts.Bus, events.SeparationComplete, st)
	case model.SeparationFailed:
		publishEvent(s.opts.Bus, events.SeparationError, st)
	case model.SeparationIdle:
		publishEvent(s.opts.Bus, events.SeparationCancelled, st)
	}
}

func (s *Service) Separate(ctx context.Context, songID string) (model.SeparationStatus, error) {
	if songID == "" {
		return model.SeparationStatus{}, errors.New("song id is empty")
	}
	s.mu.Lock()
	if _, running := s.cancels[songID]; running {
		st := s.statuses[songID]
		s.mu.Unlock()
		return st, nil
	}
	s.mu.Unlock()
	if paths, hit := existingStemPaths(s.stemDir(ctx, songID), s.opts.StemMode, s.stemFormat()); hit {
		st := s.separationStatus(songID, model.SeparationCompleted, paths)
		st.Percent, st.CacheHit = 100, true
		s.setStatus(st)
		return st, nil
	}
	runCtx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancels[songID] = cancel
	s.mu.Unlock()
	st := s.separationStatus(songID, model.SeparationRunning, stemPathsFor(s.stemDir(ctx, songID), s.opts.StemMode, s.stemFormat()))
	s.setStatus(st)
	go s.runSeparation(runCtx, songID)
	return st, nil
}
func (s *Service) separationFailed(songID string, code model.ErrorCode, err error) model.SeparationStatus {
	return model.SeparationStatus{SongID: songID, State: model.SeparationFailed, Error: cmdErr(code, err)}
}
func (s *Service) runSeparation(ctx context.Context, songID string) {
	finish := func(st model.SeparationStatus) {
		s.mu.Lock()
		delete(s.cancels, songID)
		s.mu.Unlock()
		s.setStatus(st)
		s.publish(st)
	}
	if s.bootstrap {
		if err := s.PrepareRuntime(ctx); err != nil {
			finish(s.separationFailed(songID, model.ErrRuntimePostDownloadTimeout, err))
			return
		}
		if err := s.EnsureModel(ctx, s.opts.ModelVariant); err != nil {
			finish(s.separationFailed(songID, model.ErrModelUnavailable, err))
			return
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
	backend, err := s.opts.BackendFactory(ctx, managedModelPath(s.opts.AppDataDir, s.opts.ModelVariant), s.opts.ExecutionProvider)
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
		publishEvent(s.opts.Bus, events.SeparationProgress, model.SeparationProgress{SongID: songID, Percent: pct})
		if batchProgress {
			publishEvent(s.opts.Bus, events.BatchSeparationProgress, batch)
		}
	}
	err = separatePCM(ctx, backend, pcm, s.opts.StemMode, s.stemDir(ctx, songID), s.stemFormat(), progress)
	paths, variant := stemPathsFor(s.stemDir(ctx, songID), s.opts.StemMode, s.stemFormat()), string(s.opts.ModelVariant)
	if err != nil {
		st := model.SeparationStatus{SongID: songID, State: model.SeparationFailed, StemPaths: paths, ModelVariant: &variant, Error: cmdErr(model.ErrSeparationFailed, err)}
		if errors.Is(err, context.Canceled) {
			st.State, st.Error = model.SeparationIdle, nil
		}
		finish(st)
		return
	}
	st := model.SeparationStatus{SongID: songID, State: model.SeparationCompleted, Percent: 100, StemPaths: paths, ModelVariant: &variant}
	if s.opts.StemStore != nil {
		if err := s.opts.StemStore.SaveStems(ctx, StemCacheRecord{SongID: songID, Mode: s.opts.StemMode, ModelVariant: s.opts.ModelVariant, Paths: paths}); err != nil {
			st.State, st.Error = model.SeparationFailed, cmdErr(model.ErrSeparationFailed, err)
		}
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
func (s *Service) UpgradeStems(ctx context.Context, songID string, vocals bool) (model.SeparationStatus, error) {
	if !vocals {
		_ = os.Remove(StemOutputPath(s.stemDir(ctx, songID), "accompaniment", s.stemFormat()))
	}
	return s.Separate(ctx, songID)
}

func decodeStem(path string) (PCM, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return PCM{}, err
	}
	if len(b) < 44 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" || binary.LittleEndian.Uint16(b[20:22]) != 1 || binary.LittleEndian.Uint16(b[34:36]) != 16 {
		return PCM{}, fmt.Errorf("%s is not canonical PCM16 WAV", filepath.Base(path))
	}
	channels, rate := int(binary.LittleEndian.Uint16(b[22:24])), int(binary.LittleEndian.Uint32(b[24:28]))
	dataBytes := int(binary.LittleEndian.Uint32(b[40:44]))
	if channels < 1 || rate <= 0 || dataBytes < 0 || 44+dataBytes > len(b) || dataBytes%2 != 0 {
		return PCM{}, fmt.Errorf("%s has invalid WAV shape", filepath.Base(path))
	}
	samples := make([]float32, dataBytes/2)
	for i := range samples {
		samples[i] = float32(int16(binary.LittleEndian.Uint16(b[44+i*2:]))) / 32767
	}
	return PCM{SampleRateHz: rate, Channels: channels, Samples: samples}, nil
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
	dir, format := s.stemDir(ctx, songID), s.stemFormat()
	vocalsPath := StemOutputPath(dir, "vocals", format)
	if st, err := os.Stat(vocalsPath); err != nil || st.Size() == 0 {
		return model.SeparationStatus{}, errors.New("vocals stem is missing")
	}
	decoded := map[string]PCM{}
	for _, stem := range []string{"drums", "bass", "other"} {
		name := StemOutputPath(dir, stem, format)
		pcm, err := decodeStem(name)
		if err != nil {
			return model.SeparationStatus{}, fmt.Errorf("%s stem is missing or invalid: %w", stem, err)
		}
		decoded[stem] = pcm
	}
	mixed, err := mixAccompaniment(decoded["drums"], decoded["bass"], decoded["other"])
	if err != nil {
		return model.SeparationStatus{}, err
	}
	sink := newStemSink(dir, "accompaniment", format)
	if err = sink.Write(mixed); err == nil {
		err = sink.Close()
	}
	if err != nil {
		sink.Discard()
		return model.SeparationStatus{}, err
	}
	accomp := StemOutputPath(dir, "accompaniment", format)
	paths := model.StemPaths{Vocals: &vocalsPath, Accomp: &accomp}
	if s.opts.StemStore != nil {
		if err := s.opts.StemStore.SaveStems(ctx, StemCacheRecord{SongID: songID, Mode: model.StemModeTwo, ModelVariant: s.opts.ModelVariant, Paths: paths}); err != nil {
			return model.SeparationStatus{}, err
		}
	}
	for stem := range decoded {
		_ = os.Remove(StemOutputPath(dir, stem, format))
	}
	st := model.SeparationStatus{SongID: songID, State: model.SeparationCompleted, Percent: 100, StemPaths: paths, ModelVariant: ptr(string(s.opts.ModelVariant))}
	s.setStatus(st)
	s.publish(st)
	return st, nil
}

func (s *Service) StartBatch(_ context.Context, songIDs []string) error {
	s.mu.Lock()
	if s.batchRunning {
		s.mu.Unlock()
		return errors.New("batch separation already running")
	}
	if len(songIDs) == 0 {
		s.mu.Unlock()
		return errors.New("batch song list is empty")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.batchCancel, s.batchRunning, s.batch = cancel, true, model.BatchSeparationStatus{Total: len(songIDs)}
	initial := s.batch
	s.mu.Unlock()
	go s.runBatch(ctx, songIDs)
	publishEvent(s.opts.Bus, events.BatchSeparationProgress, initial)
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
	publishEvent(s.opts.Bus, events.BatchSeparationProgress, s.batchAdd(func(*model.BatchSeparationStatus) {}))
}
func (s *Service) runBatch(ctx context.Context, ids []string) {
	cancelled := false
	for _, id := range ids {
		if ctx.Err() != nil {
			cancelled = true
			break
		}
		s.batchAdd(func(b *model.BatchSeparationStatus) { b.CurrentSongID, b.CurrentPercent = &id, 0 })
		s.publishBatch()
		if _, hit := existingStemPaths(s.stemDir(ctx, id), s.opts.StemMode, s.stemFormat()); hit {
			s.batchAdd(func(b *model.BatchSeparationStatus) { b.Skipped++ })
			continue
		}
		s.setStatus(s.separationStatus(id, model.SeparationRunning, stemPathsFor(s.stemDir(ctx, id), s.opts.StemMode, s.stemFormat())))
		s.runSeparation(ctx, id)
		s.mu.Lock()
		st := s.statuses[id]
		s.mu.Unlock()
		if ctx.Err() != nil {
			cancelled = true
			break
		}
		switch st.State {
		case model.SeparationCompleted:
			s.batchAdd(func(b *model.BatchSeparationStatus) { b.Completed++ })
		case model.SeparationFailed:
			s.batchAdd(func(b *model.BatchSeparationStatus) { b.Failed++ })
		}
		s.batchAdd(func(b *model.BatchSeparationStatus) { b.CurrentPercent = st.Percent })
		s.publishBatch()
	}
	final := s.batchAdd(func(b *model.BatchSeparationStatus) { b.CurrentSongID, b.CurrentPercent = nil, 0 })
	s.mu.Lock()
	s.batchRunning, s.batchCancel = false, nil
	s.mu.Unlock()
	if cancelled {
		publishEvent(s.opts.Bus, events.BatchSeparationCancelled, final)
	} else {
		publishEvent(s.opts.Bus, events.BatchSeparationComplete, final)
	}
}
func (s *Service) CancelBatch(context.Context) error {
	s.mu.Lock()
	cancel := s.batchCancel
	s.mu.Unlock()
	if cancel == nil {
		return errors.New("batch separation is not running")
	}
	cancel()
	return nil
}
func (s *Service) BatchStatus(context.Context) (model.BatchSeparationStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.batch, nil
}

func (s *Service) stableCatalog() (*VerifiedCatalog, error) {
	if catalog, err := FetchStableCatalog(s.opts.HTTPClient); err == nil {
		return catalog, nil
	}
	return EmbeddedCatalog()
}
func (s *Service) ModelStatus(_ context.Context, variant *model.ModelVariant) (model.ModelStatus, error) {
	v := s.opts.ModelVariant
	if variant != nil {
		v = *variant
	}
	d, err := embeddedModelDownload(v)
	if err != nil {
		return model.ModelStatus{}, err
	}
	name := managedModelPath(s.opts.AppDataDir, v)
	meta := readModelMeta(name)
	downloaded := meta != nil && meta.ArtifactID == d.ArtifactID && strings.EqualFold(meta.SHA256, d.SHA256) && modelFileValid(name, meta)
	_, statErr := os.Stat(name)
	status := model.ModelStatus{Variant: string(v), Downloaded: downloaded, LegacyInstallPresent: statErr == nil && !downloaded, PinnedVersion: d.ArtifactID}
	if meta != nil {
		status.InstalledVersion = &meta.Version
	}
	if st, err := os.Stat(name); err == nil {
		size := uint64(st.Size())
		status.FileSizeBytes = &size
	}
	return status, nil
}
func (s *Service) EnsureModel(ctx context.Context, variant model.ModelVariant) error {
	catalog, err := s.stableCatalog()
	if err != nil {
		return err
	}
	d, err := modelDownloadFromCatalog(catalog, variant)
	if err != nil {
		return err
	}
	name := managedModelPath(s.opts.AppDataDir, variant)
	if meta := readModelMeta(name); meta != nil && meta.ArtifactID == d.ArtifactID && strings.EqualFold(meta.SHA256, d.SHA256) && modelFileValid(name, meta) {
		return nil
	}
	st := model.ModelBootstrapStatus{State: model.ModelBootstrapDownloading, ModelPath: name, TotalBytes: &d.Size}
	publishEvent(s.opts.Bus, events.ModelBootstrapProgress, st)
	progress := func(done uint64, total *uint64) {
		st.DownloadedBytes, st.TotalBytes = &done, total
		publishEvent(s.opts.Bus, events.ModelBootstrapProgress, st)
	}
	if err := installModel(ctx, s.opts.HTTPClient, s.opts.AppDataDir, d, catalog.Generation, progress); err != nil {
		st.State, st.Error = model.ModelBootstrapFailed, cmdErr(model.ErrModelUnavailable, err)
		publishEvent(s.opts.Bus, events.ModelBootstrapError, st)
		return err
	}
	st.State = model.ModelBootstrapReady
	publishEvent(s.opts.Bus, events.ModelBootstrapReady, st)
	return nil
}
func (s *Service) RemoveModel(_ context.Context, variant model.ModelVariant) error {
	return removeModelFiles(s.opts.AppDataDir, variant)
}
func (s *Service) ModelUpdateReport(context.Context) (model.ModelUpdateReport, error) {
	catalog, err := s.stableCatalog()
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
	_ = s.RemoveModel(ctx, variant)
	return s.EnsureModel(ctx, variant)
}

func (s *Service) RuntimeStatus(context.Context) (model.RuntimeStatus, error) {
	status := model.RuntimeStatus{State: model.RuntimeMissing, TargetTriple: CurrentTargetTriple()}
	if active := readActiveRuntime(s.opts.AppDataDir); active != nil {
		status.State, status.RuntimePath, status.Version = model.RuntimeReady, active.libraryPath(s.opts.AppDataDir), active.Version
		status.ActiveArtifactID = &active.ArtifactID
		committed := committedRuntimePath()
		status.RestartRequired = committed != "" && committed != status.RuntimePath
	}
	return status, nil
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

func (s *Service) PrepareRuntime(ctx context.Context) error {
	_, rt, plugin, err := s.runtimeArtifact()
	if err != nil {
		return err
	}
	if active := readActiveRuntime(s.opts.AppDataDir); active != nil && active.ArtifactID == rt.ArtifactID && strings.EqualFold(active.ArchiveSHA256, rt.ArchiveDigest) {
		return nil
	}
	st := model.RuntimeStatus{State: model.RuntimeDownloading, TargetTriple: CurrentTargetTriple(), TotalBytes: &rt.ByteSize, Version: rt.Runtime.Version}
	publishEvent(s.opts.Bus, events.RuntimeBootstrapProgress, st)
	progress := func(done uint64, total *uint64) {
		st.DownloadedBytes, st.TotalBytes = &done, total
		publishEvent(s.opts.Bus, events.RuntimeBootstrapProgress, st)
	}
	if _, err := installRuntime(ctx, s.opts.HTTPClient, s.opts.AppDataDir, rt, plugin, progress); err != nil {
		st.State, st.Error = model.RuntimeFailed, cmdErr(model.ErrRuntimePostDownloadTimeout, err)
		publishEvent(s.opts.Bus, events.RuntimeBootstrapError, st)
		return err
	}
	st.State = model.RuntimeReady
	publishEvent(s.opts.Bus, events.RuntimeBootstrapReady, st)
	return nil
}
func (s *Service) DeleteRuntime(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	committed := committedRuntimePath() != ""
	if committed {
		return fmt.Errorf("ONNX Runtime is process-committed; restart required before deleting the runtime")
	}
	return deleteRuntimeFiles(s.opts.AppDataDir)
}
func (s *Service) RuntimeUpdateReport(context.Context) (model.RuntimeUpdateReport, error) {
	catalog, rt, _, err := s.runtimeArtifact()
	if err != nil {
		return model.RuntimeUpdateReport{}, err
	}
	report := model.RuntimeUpdateReport{Generation: catalog.Generation, ReleaseID: catalog.ReleaseID, TargetTriple: CurrentTargetTriple(), State: model.ModelUpdateNotInstalled, AvailableVersion: rt.Runtime.Version, AvailableBytes: rt.ByteSize}
	if active := readActiveRuntime(s.opts.AppDataDir); active != nil {
		report.State, report.InstalledVersion = model.ModelUpdateAvailable, &active.Version
		if active.ArtifactID == rt.ArtifactID && strings.EqualFold(active.ArchiveSHA256, rt.ArchiveDigest) {
			report.State = model.ModelUpdateUpToDate
		}
		committed := committedRuntimePath()
		report.RestartRequired = committed != "" && committed != active.libraryPath(s.opts.AppDataDir)
	}
	return report, nil
}
func (s *Service) InstallRuntimeUpdate(ctx context.Context) error {
	_, rt, plugin, err := s.runtimeArtifact()
	if err != nil {
		return err
	}
	_, err = installRuntime(ctx, s.opts.HTTPClient, s.opts.AppDataDir, rt, plugin, nil)
	return err
}
