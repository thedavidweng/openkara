package separator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	mygoaudio "github.com/egoist/mygo/audio"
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
func (s *Service) bus() *events.Bus { return s.opts.Bus }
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
	p := model.StemPaths{}
	v := StemOutputPath(dir, "vocals", format)
	p.Vocals = &v
	if mode == model.StemModeTwo {
		a := StemOutputPath(dir, "accompaniment", format)
		p.Accomp = &a
	} else {
		d := StemOutputPath(dir, "drums", format)
		b := StemOutputPath(dir, "bass", format)
		o := StemOutputPath(dir, "other", format)
		p.Drums = &d
		p.Bass = &b
		p.Other = &o
	}
	return p
}
func existingStemPaths(dir string, mode model.StemMode, format StemFormat) (model.StemPaths, bool) {
	p := stemPathsFor(dir, mode, format)
	vals := []*string{p.Vocals, p.Accomp, p.Drums, p.Bass, p.Other}
	for _, x := range vals {
		if x != nil {
			if st, e := os.Stat(*x); e != nil || st.Size() == 0 {
				return model.StemPaths{}, false
			}
		}
	}
	return p, true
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
	state := model.SeparationIdle
	if hit {
		state = model.SeparationCompleted
	}
	v := string(s.opts.ModelVariant)
	return model.SeparationStatus{SongID: songID, State: state, CacheHit: hit, StemPaths: paths, ModelVariant: &v}, nil
}
func (s *Service) AllStatuses(ctx context.Context) (map[string]model.SeparationStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]model.SeparationStatus, len(s.statuses))
	for k, v := range s.statuses {
		out[k] = v
	}
	return out, nil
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
		v := string(s.opts.ModelVariant)
		st := model.SeparationStatus{SongID: songID, State: model.SeparationCompleted, Percent: 100, CacheHit: true, StemPaths: paths, ModelVariant: &v}
		s.setStatus(st)
		return st, nil
	}
	runCtx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancels[songID] = cancel
	s.mu.Unlock()
	v := string(s.opts.ModelVariant)
	st := model.SeparationStatus{SongID: songID, State: model.SeparationRunning, StemPaths: stemPathsFor(s.stemDir(ctx, songID), s.opts.StemMode, s.stemFormat()), ModelVariant: &v}
	s.setStatus(st)
	go s.runSeparation(runCtx, songID)
	return st, nil
}
func (s *Service) publish(st model.SeparationStatus) {
	if s.bus() == nil {
		return
	}
	switch st.State {
	case model.SeparationCompleted:
		events.Publish(s.bus(), events.SeparationComplete, st)
	case model.SeparationFailed:
		events.Publish(s.bus(), events.SeparationError, st)
	case model.SeparationIdle:
		events.Publish(s.bus(), events.SeparationCancelled, st)
	}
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
			finish(model.SeparationStatus{SongID: songID, State: model.SeparationFailed, Error: cmdErr(model.ErrRuntimePostDownloadTimeout, err)})
			return
		}
		if err := s.EnsureModel(ctx, s.opts.ModelVariant); err != nil {
			finish(model.SeparationStatus{SongID: songID, State: model.SeparationFailed, Error: cmdErr(model.ErrModelUnavailable, err)})
			return
		}
	}
	if s.opts.LoadPCM == nil {
		finish(model.SeparationStatus{SongID: songID, State: model.SeparationFailed, Error: cmdErr(model.ErrSeparationFailed, errors.New("no PCM loader configured"))})
		return
	}
	pcm, err := s.opts.LoadPCM(ctx, songID)
	if err != nil {
		finish(model.SeparationStatus{SongID: songID, State: model.SeparationFailed, Error: cmdErr(model.ErrSeparationFailed, err)})
		return
	}
	d, e := DescriptorFor(s.opts.ModelVariant)
	if e != nil {
		finish(model.SeparationStatus{SongID: songID, State: model.SeparationFailed, Error: cmdErr(model.ErrModelUnavailable, e)})
		return
	}
	modelPath := ManagedModelPathFor(s.opts.AppDataDir, d)
	backend, err := s.opts.BackendFactory(ctx, modelPath, s.opts.ExecutionProvider)
	if err != nil {
		finish(model.SeparationStatus{SongID: songID, State: model.SeparationFailed, Error: cmdErr(model.ErrExecutionProviderUnavailable, err)})
		return
	}
	defer backend.Close()
	prog := func(f float32) {
		pct := uint8(f * 100)
		s.mu.Lock()
		st := s.statuses[songID]
		st.Percent = pct
		s.statuses[songID] = st
		s.mu.Unlock()
		if s.bus() != nil {
			events.Publish(s.bus(), events.SeparationProgress, model.SeparationProgress{SongID: songID, Percent: pct})
		}
	}
	res, err := separatePCM(ctx, backend, pcm, s.opts.StemMode, s.stemDir(ctx, songID), s.stemFormat(), prog)
	paths := stemPathsFor(s.stemDir(ctx, songID), s.opts.StemMode, s.stemFormat())
	v := string(s.opts.ModelVariant)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			finish(model.SeparationStatus{SongID: songID, State: model.SeparationIdle, StemPaths: paths, ModelVariant: &v})
		} else {
			finish(model.SeparationStatus{SongID: songID, State: model.SeparationFailed, StemPaths: paths, ModelVariant: &v, Error: cmdErr(model.ErrSeparationFailed, err)})
		}
		return
	}
	_ = res
	st := model.SeparationStatus{SongID: songID, State: model.SeparationCompleted, Percent: 100, StemPaths: paths, ModelVariant: &v}
	if s.opts.StemStore != nil {
		if err := s.opts.StemStore.SaveStems(ctx, StemCacheRecord{SongID: songID, Mode: s.opts.StemMode, ModelVariant: s.opts.ModelVariant, Paths: paths}); err != nil {
			st.State = model.SeparationFailed
			st.Error = cmdErr(model.ErrSeparationFailed, err)
		}
	}
	finish(st)
}
func (s *Service) Cancel(ctx context.Context, songID string) error {
	s.mu.Lock()
	c, ok := s.cancels[songID]
	s.mu.Unlock()
	if !ok {
		return errors.New("separation is not running")
	}
	c()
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
func existingStemFile(dir, stem string, format StemFormat) (string, bool) {
	candidates := []StemFormat{format}
	if format != StemFormatWAV {
		candidates = append(candidates, StemFormatWAV)
	}
	if format != StemFormatOGG {
		candidates = append(candidates, StemFormatOGG)
	}
	for _, candidate := range candidates {
		path := StemOutputPath(dir, stem, candidate)
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
			return path, true
		}
	}
	return "", false
}

func decodeDowngradeStem(path string) (PCM, error) {
	file, err := os.Open(path)
	if err != nil {
		return PCM{}, err
	}
	defer file.Close()
	decoder, _, err := mygoaudio.NewDecoder(file)
	if err != nil {
		return PCM{}, err
	}
	channels := decoder.Channels()
	if channels < 1 {
		return PCM{}, errors.New("stem decoder exposes no channels")
	}
	if channels > 2 {
		channels = 2
	}
	rate := decoder.SampleRate()
	if rate <= 0 {
		return PCM{}, errors.New("stem decoder exposes no positive sample rate")
	}
	buf := make([]float32, 8192/channels*channels)
	samples := make([]float32, 0)
	for {
		n, readErr := decoder.Read(buf)
		n -= n % decoder.Channels()
		for i := 0; i+channels <= n; i += decoder.Channels() {
			for ch := 0; ch < channels; ch++ {
				samples = append(samples, buf[i+ch])
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return PCM{}, readErr
		}
		if n == 0 {
			return PCM{}, io.ErrNoProgress
		}
	}
	pcm := PCM{SampleRateHz: rate, Channels: channels, Samples: samples}
	if pcm.Frames() == 0 {
		return PCM{}, fmt.Errorf("%s contains no audio", filepath.Base(path))
	}
	return pcm, nil
}

func mixDowngradedAccompaniment(drums, bass, other PCM) ([]float32, error) {
	if drums.SampleRateHz != bass.SampleRateHz || drums.SampleRateHz != other.SampleRateHz || drums.Channels != bass.Channels || drums.Channels != other.Channels {
		return nil, errors.New("stem timelines do not match")
	}
	length := max(len(drums.Samples), len(bass.Samples), len(other.Samples))
	mixed := make([]float32, length)
	var peak float32
	for i := range mixed {
		if i < len(drums.Samples) {
			mixed[i] += drums.Samples[i]
		}
		if i < len(bass.Samples) {
			mixed[i] += bass.Samples[i]
		}
		if i < len(other.Samples) {
			mixed[i] += other.Samples[i]
		}
		if v := float32(math.Abs(float64(mixed[i]))); v > peak {
			peak = v
		}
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
	dir := s.stemDir(ctx, songID)
	format := s.stemFormat()
	vocalsPath, ok := existingStemFile(dir, "vocals", format)
	if !ok {
		return model.SeparationStatus{}, errors.New("vocals stem is missing")
	}
	paths := map[string]string{"vocals": vocalsPath}
	for _, stem := range []string{"drums", "bass", "other"} {
		path, found := existingStemFile(dir, stem, format)
		if !found {
			return model.SeparationStatus{}, fmt.Errorf("%s stem is missing", stem)
		}
		paths[stem] = path
	}
	decoded := map[string]PCM{}
	for _, stem := range []string{"drums", "bass", "other"} {
		pcm, err := decodeDowngradeStem(paths[stem])
		if err != nil {
			return model.SeparationStatus{}, err
		}
		decoded[stem] = pcm
	}
	mixed, err := mixDowngradedAccompaniment(decoded["drums"], decoded["bass"], decoded["other"])
	if err != nil {
		return model.SeparationStatus{}, err
	}
	sink := newStemSink(dir, "accompaniment", format)
	if err := sink.Write(mixed); err != nil {
		sink.Discard()
		return model.SeparationStatus{}, err
	}
	if err := sink.Close(); err != nil {
		return model.SeparationStatus{}, err
	}
	accomp := StemOutputPath(dir, "accompaniment", format)
	two := model.StemPaths{Vocals: &vocalsPath, Accomp: &accomp}
	record := StemCacheRecord{SongID: songID, Mode: model.StemModeTwo, ModelVariant: s.opts.ModelVariant, Paths: two}
	if s.opts.StemStore != nil {
		if err := s.opts.StemStore.SaveStems(ctx, record); err != nil {
			return model.SeparationStatus{}, err
		}
	}
	for _, stem := range []string{"drums", "bass", "other"} {
		_ = os.Remove(paths[stem])
	}
	v := string(s.opts.ModelVariant)
	st := model.SeparationStatus{SongID: songID, State: model.SeparationCompleted, Percent: 100, StemPaths: two, ModelVariant: &v}
	s.setStatus(st)
	s.publish(st)
	return st, nil
}

func (s *Service) StartBatch(ctx context.Context, songIDs []string) error {
	s.mu.Lock()
	if s.batchRunning {
		s.mu.Unlock()
		return errors.New("batch separation already running")
	}
	if len(songIDs) == 0 {
		s.mu.Unlock()
		return errors.New("batch song list is empty")
	}
	runCtx, cancel := context.WithCancel(context.Background())
	s.batchCancel = cancel
	s.batchRunning = true
	s.batch = model.BatchSeparationStatus{Total: len(songIDs)}
	s.mu.Unlock()
	s.mu.Lock()
	initial := s.batch
	s.mu.Unlock()
	go s.runBatch(runCtx, songIDs)
	if s.bus() != nil {
		events.Publish(s.bus(), events.BatchSeparationProgress, initial)
	}
	return nil
}
func (s *Service) runBatch(ctx context.Context, ids []string) {
	cancelled := false
	for _, id := range ids {
		if ctx.Err() != nil {
			cancelled = true
			break
		}
		s.mu.Lock()
		s.batch.CurrentSongID = &id
		s.batch.CurrentPercent = 0
		s.mu.Unlock()
		s.publishBatchProgress()
		if paths, hit := existingStemPaths(s.stemDir(ctx, id), s.opts.StemMode, s.stemFormat()); hit {
			_ = paths
			s.mu.Lock()
			s.batch.Skipped++
			s.mu.Unlock()
			continue
		}
		if _, err := s.Separate(ctx, id); err != nil {
			s.mu.Lock()
			s.batch.Failed++
			s.mu.Unlock()
			continue
		}
		for {
			s.mu.Lock()
			st := s.statuses[id]
			s.mu.Unlock()
			if st.State != model.SeparationRunning {
				if st.State == model.SeparationCompleted {
					s.mu.Lock()
					s.batch.Completed++
					s.mu.Unlock()
				} else if st.State == model.SeparationFailed {
					s.mu.Lock()
					s.batch.Failed++
					s.mu.Unlock()
				}
				break
			}
			s.mu.Lock()
			s.batch.CurrentPercent = st.Percent
			s.mu.Unlock()
			s.publishBatchProgress()
			select {
			case <-ctx.Done():
				cancelled = true
				_ = s.Cancel(context.Background(), id)
			case <-time.After(2 * time.Millisecond):
			}
			if cancelled {
				break
			}
		}
		if cancelled {
			break
		}
	}
	s.mu.Lock()
	s.batch.CurrentSongID = nil
	s.batch.CurrentPercent = 0
	s.batchRunning = false
	s.batchCancel = nil
	final := s.batch
	s.mu.Unlock()
	if s.bus() != nil {
		if cancelled {
			events.Publish(s.bus(), events.BatchSeparationCancelled, final)
		} else {
			events.Publish(s.bus(), events.BatchSeparationComplete, final)
		}
	}
}
func (s *Service) publishBatchProgress() {
	if s.bus() != nil {
		s.mu.Lock()
		b := s.batch
		s.mu.Unlock()
		events.Publish(s.bus(), events.BatchSeparationProgress, b)
	}
}
func (s *Service) CancelBatch(ctx context.Context) error {
	s.mu.Lock()
	c := s.batchCancel
	s.mu.Unlock()
	if c == nil {
		return errors.New("batch separation is not running")
	}
	c()
	return nil
}
func (s *Service) BatchStatus(ctx context.Context) (model.BatchSeparationStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.batch, nil
}

func (s *Service) ModelStatus(ctx context.Context, variant *model.ModelVariant) (model.ModelStatus, error) {
	v := s.opts.ModelVariant
	if variant != nil {
		v = *variant
	}
	d, e := DescriptorFor(v)
	if e != nil {
		return model.ModelStatus{}, e
	}
	p := ManagedModelPathFor(s.opts.AppDataDir, d)
	size := ModelFileSize(s.opts.AppDataDir, v)
	ready, legacy, e := ResolveManagedModelInstallation(p, d.FileSHA256)
	if e != nil {
		return model.ModelStatus{}, e
	}
	var inst *string
	if id := ReadInstalledIdentity(p); id != nil {
		inst = &id.UpstreamVersion
	}
	return model.ModelStatus{Variant: string(v), Downloaded: ready, LegacyInstallPresent: legacy, FileSizeBytes: size, InstalledVersion: inst, PinnedVersion: d.ArtifactID}, nil
}
func (s *Service) EnsureModel(ctx context.Context, variant model.ModelVariant) error {
	d, e := DescriptorFor(variant)
	if e != nil {
		return e
	}
	p := ManagedModelPathFor(s.opts.AppDataDir, d)
	ready, _, e := ResolveManagedModelInstallation(p, d.FileSHA256)
	if e != nil {
		return e
	}
	if ready {
		return nil
	}
	status := model.ModelBootstrapStatus{State: model.ModelBootstrapDownloading, ModelPath: p, TotalBytes: &d.DownloadSize}
	if s.bus() != nil {
		events.Publish(s.bus(), events.ModelBootstrapProgress, status)
	}
	progress := func(done uint64, total *uint64) {
		status.DownloadedBytes = &done
		status.TotalBytes = total
		if s.bus() != nil {
			events.Publish(s.bus(), events.ModelBootstrapProgress, status)
		}
	}
	if err := DownloadAndInstallModel(ctx, s.opts.HTTPClient, p, d, progress); err != nil {
		status.State = model.ModelBootstrapFailed
		status.Error = cmdErr(model.ErrModelUnavailable, err)
		if s.bus() != nil {
			events.Publish(s.bus(), events.ModelBootstrapError, status)
		}
		return err
	}
	status.State = model.ModelBootstrapReady
	if s.bus() != nil {
		events.Publish(s.bus(), events.ModelBootstrapReady, status)
	}
	return nil
}
func (s *Service) RemoveModel(ctx context.Context, variant model.ModelVariant) error {
	return DeleteModelFile(s.opts.AppDataDir, variant)
}
func (s *Service) ModelUpdateReport(ctx context.Context) (model.ModelUpdateReport, error) {
	c, e := FetchStableCatalog(s.opts.HTTPClient)
	if e != nil {
		c, e = EmbeddedCatalog()
		if e != nil {
			return model.ModelUpdateReport{}, e
		}
	}
	out := model.ModelUpdateReport{Generation: c.Generation, ReleaseID: c.ReleaseID}
	for _, v := range []model.ModelVariant{model.ModelVariantHtdemucs, model.ModelVariantHtdemucsFT} {
		d, e := DescriptorFromCatalog(c, v)
		if e != nil {
			continue
		}
		p := ManagedModelPathFor(s.opts.AppDataDir, d)
		_, statErr := os.Stat(p)
		fileExists := statErr == nil
		id := ReadInstalledIdentity(p)
		state, _, e := CompareInstalledArtifact(id, d.ArtifactID, d.DownloadSHA256, c, fileExists)
		if e != nil {
			return out, e
		}
		var inst *string
		if id != nil {
			inst = &id.UpstreamVersion
		}
		out.Models = append(out.Models, model.ModelUpdateCheck{Variant: string(v), State: state, InstalledVersion: inst, AvailableVersion: d.UpstreamTag, AvailableBytes: d.DownloadSize})
	}
	return out, nil
}
func (s *Service) InstallModelUpdate(ctx context.Context, variant model.ModelVariant) error {
	_ = s.RemoveModel(ctx, variant)
	return s.EnsureModel(ctx, variant)
}

func (s *Service) RuntimeStatus(ctx context.Context) (model.RuntimeStatus, error) {
	inv := RuntimeInventoryFor(s.opts.AppDataDir)
	triple := CurrentTargetTriple()
	st := model.RuntimeStatus{State: model.RuntimeMissing, TargetTriple: triple}
	if inv.Active != nil {
		st.State = model.RuntimeReady
		st.RuntimePath = inv.Active.LibraryPath
		st.Version = inv.Active.Record.UpstreamVersion
		st.ActiveArtifactID = &inv.Active.Record.ArtifactID
	}
	if inv.Candidate != nil {
		st.State = model.RuntimeCandidateReadyRestartRequired
		st.RestartRequired = true
		v := inv.Candidate.Record.UpstreamVersion
		st.CandidateVersion = &v
	}
	if inv.Active == nil && inv.LegacyPath != "" {
		st.State = model.RuntimeReady
		st.RuntimePath = inv.LegacyPath
		st.Version = "legacy"
	}
	return st, nil
}
func (s *Service) PrepareRuntime(ctx context.Context) error {
	c, e := FetchStableCatalog(s.opts.HTTPClient)
	if e != nil {
		c, e = EmbeddedCatalog()
		if e != nil {
			return e
		}
	}
	rt, e := ResolveRuntime(&c.Manifest, CurrentTargetTriple(), s.opts.ExecutionProvider)
	if e != nil {
		return e
	}
	if existing := FindInstalledRuntime(s.opts.AppDataDir, rt.ArtifactID, rt.ArchiveDigest); existing != nil {
		if plugin := ResolveWebGPUPlugin(&c.Manifest, CurrentTargetTriple()); plugin != nil {
			_ = InstallWebGPUPlugin(ctx, s.opts.HTTPClient, existing.Dir, plugin, nil)
		}
		return nil
	}
	st := model.RuntimeStatus{State: model.RuntimeDownloading, TargetTriple: CurrentTargetTriple(), TotalBytes: &rt.ByteSize, Version: rt.Runtime.Version}
	if s.bus() != nil {
		events.Publish(s.bus(), events.RuntimeBootstrapProgress, st)
	}
	progress := func(done uint64, total *uint64) {
		st.DownloadedBytes = &done
		st.TotalBytes = total
		if s.bus() != nil {
			events.Publish(s.bus(), events.RuntimeBootstrapProgress, st)
		}
	}
	key, err := InstallRuntimeArtifact(ctx, s.opts.HTTPClient, s.opts.AppDataDir, rt, c, progress)
	if err != nil {
		st.State = model.RuntimeFailed
		st.Error = cmdErr(model.ErrRuntimePostDownloadTimeout, err)
		if s.bus() != nil {
			events.Publish(s.bus(), events.RuntimeBootstrapError, st)
		}
		return err
	}
	if plugin := ResolveWebGPUPlugin(&c.Manifest, CurrentTargetTriple()); plugin != nil {
		_ = InstallWebGPUPlugin(ctx, s.opts.HTTPClient, RuntimeArtifactDir(s.opts.AppDataDir, key), plugin, progress)
	}
	if err := ActivateFirstInstall(s.opts.AppDataDir, key); err != nil {
		return err
	}
	st.State = model.RuntimeReady
	if s.bus() != nil {
		events.Publish(s.bus(), events.RuntimeBootstrapReady, st)
	}
	return nil
}
func (s *Service) DeleteRuntime(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	ortProcessState.Lock()
	committed := ortProcessState.committedPath != ""
	ortProcessState.Unlock()
	if committed {
		return fmt.Errorf("ONNX Runtime is process-committed; restart required before deleting the runtime")
	}
	return DeleteRuntime(s.opts.AppDataDir)
}

func (s *Service) RuntimeUpdateReport(ctx context.Context) (model.RuntimeUpdateReport, error) {
	c, e := FetchStableCatalog(s.opts.HTTPClient)
	if e != nil {
		c, e = EmbeddedCatalog()
		if e != nil {
			return model.RuntimeUpdateReport{}, e
		}
	}
	rt, e := ResolveRuntime(&c.Manifest, CurrentTargetTriple(), s.opts.ExecutionProvider)
	if e != nil {
		return model.RuntimeUpdateReport{}, e
	}
	st, state, inst := model.RuntimeUpdateReport{Generation: c.Generation, ReleaseID: c.ReleaseID, TargetTriple: CurrentTargetTriple(), AvailableVersion: rt.Runtime.Version, AvailableBytes: rt.ByteSize}, model.ModelUpdateNotInstalled, (*string)(nil)
	inv := RuntimeInventoryFor(s.opts.AppDataDir)
	if inv.Active != nil {
		inst = &inv.Active.Record.UpstreamVersion
		state = model.ModelUpdateAvailable
		if inv.Active.Record.ArtifactID == rt.ArtifactID {
			state = model.ModelUpdateUpToDate
		}
	}
	st.State = state
	st.InstalledVersion = inst
	st.RestartRequired = inv.Candidate != nil
	return st, nil
}
func (s *Service) InstallRuntimeUpdate(ctx context.Context) error {
	c, e := FetchStableCatalog(s.opts.HTTPClient)
	if e != nil {
		c, e = EmbeddedCatalog()
		if e != nil {
			return e
		}
	}
	rt, e := ResolveRuntime(&c.Manifest, CurrentTargetTriple(), s.opts.ExecutionProvider)
	if e != nil {
		return e
	}
	key, e := InstallRuntimeArtifact(ctx, s.opts.HTTPClient, s.opts.AppDataDir, rt, c, nil)
	if e != nil {
		return e
	}
	return StageCandidate(s.opts.AppDataDir, key)
}

var _ = fmt.Sprintf
