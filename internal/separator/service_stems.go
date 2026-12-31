package separator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"

	audiodecode "github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/model"
)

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
	backend, err := s.openSeparationBackend(ctx, managedModelPath(s.opts.AppDataDir, variant), provider, pcm)
	if errors.Is(err, context.Canceled) {
		finish(model.SeparationStatus{SongID: songID, State: model.SeparationIdle})
		return
	}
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
