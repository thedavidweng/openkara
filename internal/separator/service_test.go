package separator

import (
	"context"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

type fakeBackend struct {
	segment         int
	inputs, outputs []TensorSpec
	runs            atomic.Int64
}

func newFakeBackend(segment int) *fakeBackend {
	t := ForwardFrames(segment)
	return &fakeBackend{segment: segment,
		inputs:  []TensorSpec{{Name: "spectral", Dims: []int64{1, 2, 2, ContractFreqs, int64(t)}}, {Name: "mix", Dims: []int64{1, 2, int64(segment)}}},
		outputs: []TensorSpec{{Name: "spectral_out", Dims: []int64{1, 4, 2, 2, ContractFreqs, int64(t)}}, {Name: "time_out", Dims: []int64{1, 4, 2, int64(segment)}}},
	}
}
func (f *fakeBackend) TensorSpecs() (inputs, outputs []TensorSpec) {
	return cloneSpecs(f.inputs), cloneSpecs(f.outputs)
}
func (f *fakeBackend) Run(ctx context.Context, in, out map[string][]float32) error {
	f.runs.Add(1)
	mix := in["mix"]
	t := ForwardFrames(f.segment)
	sout := out["spectral_out"]
	if cap(sout) < 4*2*2*ContractFreqs*t {
		sout = make([]float32, 4*2*2*ContractFreqs*t)
	} else {
		sout = sout[:4*2*2*ContractFreqs*t]
		clear(sout)
	}
	tout := out["time_out"]
	if cap(tout) < 4*2*f.segment {
		tout = make([]float32, 4*2*f.segment)
	} else {
		tout = tout[:4*2*f.segment]
	}
	for s := 0; s < 4; s++ {
		copy(tout[s*2*f.segment:(s+1)*2*f.segment], mix)
	}
	out["spectral_out"] = sout
	out["time_out"] = tout
	return ctx.Err()
}
func (f *fakeBackend) Close() error { return nil }

func testPCM(frames int) PCM {
	pcm := PCM{SampleRateHz: SampleRate, Channels: 2, Samples: make([]float32, frames*2)}
	for i := 0; i < frames; i++ {
		pcm.Samples[i*2] = float32(i%127)/127 - .5
		pcm.Samples[i*2+1] = float32(i%61)/61 - .5
	}
	return pcm
}
func waitFor(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out")
}

func statusOf(svc *Service, id string) model.SeparationStatus {
	statuses, _ := svc.AllStatuses(context.Background())
	return statuses[id]
}

func TestEndToEndFakeBackendWritesTwoAndFourStemFiles(t *testing.T) {
	for _, mode := range []model.StemMode{model.StemModeTwo, model.StemModeFour} {
		dir := t.TempDir()
		backend := newFakeBackend(4096)
		svc := NewService(ServiceOptions{AppDataDir: dir, StemMode: mode, LoadPCM: func(context.Context, string) (PCM, error) { return testPCM(1200), nil }, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }})
		_, err := svc.Separate(context.Background(), "song")
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			st := statusOf(svc, "song")
			return st.State == model.SeparationCompleted || st.State == model.SeparationFailed
		})
		st := statusOf(svc, "song")
		if st.State != model.SeparationCompleted {
			t.Fatalf("state %s err %#v", st.State, st.Error)
		}
		names := []string{"vocals", "accompaniment"}
		if mode == model.StemModeFour {
			names = []string{"vocals", "drums", "bass", "other"}
		}
		for _, n := range names {
			matches, _ := filepath.Glob(filepath.Join(dir, "stems", "song", n+".*"))
			if len(matches) != 1 {
				t.Fatalf("stem %s matches %v", n, matches)
			}
			p := matches[0]
			b, e := os.ReadFile(p)
			if e != nil {
				t.Fatal(e)
			}
			if len(b) <= 44 || (string(b[:4]) != "RIFF" && string(b[:4]) != "OggS") {
				t.Fatalf("%s is not a playable stem container", p)
			}
		}
		if backend.runs.Load() != 1 {
			t.Fatalf("runs=%d", backend.runs.Load())
		}
	}
}

func TestCacheHitDoesNotRunBackend(t *testing.T) {
	dir := t.TempDir()
	backend := newFakeBackend(4096)
	factory := func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }
	load := func(context.Context, string) (PCM, error) { return testPCM(100), nil }
	svc := NewService(ServiceOptions{AppDataDir: dir, LoadPCM: load, BackendFactory: factory})
	_, e := svc.Separate(context.Background(), "song")
	if e != nil {
		t.Fatal(e)
	}
	waitFor(t, func() bool {
		st := statusOf(svc, "song")
		return st.State == model.SeparationCompleted
	})
	st, e := svc.Separate(context.Background(), "song")
	if e != nil {
		t.Fatal(e)
	}
	if !st.CacheHit || backend.runs.Load() != 1 {
		t.Fatalf("cache hit %v runs %d", st.CacheHit, backend.runs.Load())
	}
}

func TestSingleAndBatchCancellation(t *testing.T) {
	dir := t.TempDir()
	block := make(chan struct{})
	backend := newFakeBackend(4096)
	factory := func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }
	load := func(ctx context.Context, id string) (PCM, error) { <-block; return testPCM(100), nil }
	svc := NewService(ServiceOptions{AppDataDir: dir, LoadPCM: load, BackendFactory: factory})
	if _, e := svc.Separate(context.Background(), "a"); e != nil {
		t.Fatal(e)
	}
	waitFor(t, func() bool {
		st := statusOf(svc, "a")
		return st.State == model.SeparationRunning
	})
	if e := svc.Cancel(context.Background(), "a"); e != nil {
		t.Fatal(e)
	}
	close(block)
	waitFor(t, func() bool {
		st := statusOf(svc, "a")
		return st.State != model.SeparationRunning
	})
}

func TestBatchCancellationStopsRemainingSongs(t *testing.T) {
	dir := t.TempDir()
	block := make(chan struct{})
	backend := newFakeBackend(4096)
	factory := func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }
	load := func(ctx context.Context, id string) (PCM, error) {
		if id == "a" {
			select {
			case <-block:
			case <-ctx.Done():
				return PCM{}, ctx.Err()
			}
		}
		return testPCM(100), nil
	}
	svc := NewService(ServiceOptions{AppDataDir: dir, LoadPCM: load, BackendFactory: factory})
	if err := svc.StartBatch(context.Background(), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return statusOf(svc, "a").State == model.SeparationRunning })
	if err := svc.CancelBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	close(block)
	waitFor(t, func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return !svc.batchRunning
	})
	if statusOf(svc, "b").State == model.SeparationCompleted {
		t.Fatalf("cancellation still separated remaining song: %#v", statusOf(svc, "b"))
	}
	svc.mu.Lock()
	batch := svc.batch
	svc.mu.Unlock()
	if batch.Completed+batch.Skipped+batch.Failed != batch.Total {
		t.Fatalf("cancelled batch remains active forever: %#v", batch)
	}
}

func TestStemModeCanChangeWithoutRestart(t *testing.T) {
	dir := t.TempDir()
	backend := newFakeBackend(4096)
	factory := func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }
	load := func(context.Context, string) (PCM, error) { return testPCM(1200), nil }
	svc := NewService(ServiceOptions{AppDataDir: dir, StemMode: model.StemModeTwo, LoadPCM: load, BackendFactory: factory})
	svc.SetStemMode(model.StemModeFour)
	if _, err := svc.Separate(context.Background(), "song"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return statusOf(svc, "song").State == model.SeparationCompleted })
	if _, err := os.Stat(StemOutputPath(filepath.Join(dir, "stems", "song"), "drums")); err != nil {
		t.Fatalf("updated stem mode was not used: %v", err)
	}
}

func TestReSeparateForcesRequestedStemMode(t *testing.T) {
	dir := t.TempDir()
	backend := newFakeBackend(4096)
	factory := func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }
	load := func(context.Context, string) (PCM, error) { return testPCM(1200), nil }
	svc := NewService(ServiceOptions{AppDataDir: dir, StemMode: model.StemModeTwo, LoadPCM: load, BackendFactory: factory})
	if _, err := svc.Separate(context.Background(), "song"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return statusOf(svc, "song").State == model.SeparationCompleted })
	runs := backend.runs.Load()
	if _, err := svc.ReSeparate(context.Background(), "song", model.StemModeFour); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		st := statusOf(svc, "song")
		return st.State == model.SeparationCompleted && st.StemPaths.Drums != nil
	})
	if backend.runs.Load() != runs+1 {
		t.Fatalf("re-separation used the cache: runs %d -> %d", runs, backend.runs.Load())
	}
	if _, err := os.Stat(StemOutputPath(filepath.Join(dir, "stems", "song"), "drums")); err != nil {
		t.Fatalf("four-stem output missing: %v", err)
	}
	if _, err := os.Stat(StemOutputPath(filepath.Join(dir, "stems", "song"), "accompaniment")); !os.IsNotExist(err) {
		t.Fatalf("old two-stem accompaniment survived re-separation: %v", err)
	}
}

func TestBatchSeparationCompletes(t *testing.T) {
	dir := t.TempDir()
	backend := newFakeBackend(4096)
	factory := func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }
	load := func(context.Context, string) (PCM, error) { return testPCM(100), nil }
	svc := NewService(ServiceOptions{AppDataDir: dir, LoadPCM: load, BackendFactory: factory})
	if err := svc.StartBatch(context.Background(), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return statusOf(svc, "a").State == model.SeparationCompleted && statusOf(svc, "b").State == model.SeparationCompleted
	})
	if err := svc.StartBatch(context.Background(), nil); err == nil {
		t.Fatal("expected empty batch error")
	}
}

func TestBatchSeparationPreSkipsCachedStemsLikeMain(t *testing.T) {
	dir := t.TempDir()
	backend := newFakeBackend(4096)
	factory := func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }
	load := func(context.Context, string) (PCM, error) { return testPCM(100), nil }
	svc := NewService(ServiceOptions{AppDataDir: dir, LoadPCM: load, BackendFactory: factory})
	batches := make(chan model.BatchSeparationStatus, 32)
	svc.SetHooks(Hooks{Batch: func(status model.BatchSeparationStatus) { batches <- status }})
	if err := svc.StartBatch(context.Background(), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return statusOf(svc, "a").State == model.SeparationCompleted && statusOf(svc, "b").State == model.SeparationCompleted
	})
	runs := backend.runs.Load()
	for len(batches) > 0 {
		<-batches
	}
	if err := svc.StartBatch(context.Background(), []string{"a", "b", "c"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return statusOf(svc, "c").State == model.SeparationCompleted })
	if backend.runs.Load() != runs+1 {
		t.Fatalf("cached songs were separated again: runs %d -> %d", runs, backend.runs.Load())
	}
	deadline := time.Now().Add(5 * time.Second)
	var final model.BatchSeparationStatus
	for time.Now().Before(deadline) {
		select {
		case final = <-batches:
			if final.Total == 1 && final.Completed == 1 && final.Skipped == 2 && final.CurrentSongID == nil {
				return
			}
		default:
			time.Sleep(time.Millisecond)
		}
	}
	t.Fatalf("final batch status mismatch: %#v", final)
}

func TestStemSinkAtomicPromotionAndDiscard(t *testing.T) {
	dir := t.TempDir()
	sink := newStemSink(dir, "vocals")
	if err := sink.Write([]float32{0.1, -0.1, 0.2, -0.2}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(StemOutputPath(dir, "vocals")); !os.IsNotExist(err) {
		t.Fatal("final stem appeared before close")
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(StemOutputPath(dir, "vocals")); err != nil {
		t.Fatal("final stem missing after close", err)
	}
	if _, err := os.Stat(StemOutputPath(dir, "vocals") + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("temporary stem remained after close")
	}

	discarded := newStemSink(dir, "drums")
	if err := discarded.Write([]float32{0.1, -0.1}); err != nil {
		t.Fatal(err)
	}
	discarded.Discard()
	if _, err := os.Stat(StemOutputPath(dir, "drums")); !os.IsNotExist(err) {
		t.Fatal("discarded stem promoted")
	}
	if _, err := os.Stat(StemOutputPath(dir, "drums") + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("discarded temporary stem remained")
	}
}

func TestDowngradeStemsMixesPadsNormalizesAndCleansFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stems", "song")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(stem string, samples []float32) {
		t.Helper()
		if err := writeTestWAV(StemOutputPath(dir, stem), samples); err != nil {
			t.Fatal(err)
		}
	}
	write("vocals", []float32{0.1, 0.1, 0.1, 0.1})
	write("drums", []float32{0.2, 0.2, 0.2, 0.2})
	write("bass", []float32{0.3, 0.3, 0.3, 0.3})
	write("other", []float32{0.6, 0.6, 0.6, 0.6, 0.2, 0.2})
	svc := NewService(ServiceOptions{AppDataDir: filepath.Dir(filepath.Dir(dir)), BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	st, err := svc.DowngradeStems(context.Background(), "song")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != model.SeparationCompleted || st.StemPaths.Accomp == nil {
		t.Fatalf("status %#v", st)
	}
	for _, stem := range []string{"drums", "bass", "other"} {
		if _, err := os.Stat(StemOutputPath(dir, stem)); !os.IsNotExist(err) {
			t.Fatalf("%s was not removed", stem)
		}
	}
	accompPCM, err := decodeStem(*st.StemPaths.Accomp)
	if err != nil {
		t.Fatal(err)
	}
	accomp := accompPCM.Samples
	if len(accomp) != 6 {
		t.Fatalf("mixed samples len %d", len(accomp))
	}
	// Vorbis is lossy, especially around a tiny signal's edges. The downgrade
	// contract checked here is that normalization keeps the peak near full
	// scale and the zero-padded tail proportionally low.
	if accomp[0] < 0.8 || accomp[4] > 0.5 || accomp[4] >= accomp[0] {
		t.Fatalf("unexpected mix samples %v", accomp)
	}
}

type storedStemStore struct {
	recordingStemStore
	mu            sync.Mutex
	recordsBySong map[string]StemCacheRecord
}

func (s *storedStemStore) LoadStems(_ context.Context, id string) (*StemCacheRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record, ok := s.recordsBySong[id]; ok {
		copy := record
		return &copy, nil
	}
	return nil, nil
}
func (s *storedStemStore) ListStems(context.Context) ([]StemCacheRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]StemCacheRecord, 0, len(s.recordsBySong))
	for _, record := range s.recordsBySong {
		out = append(out, record)
	}
	return out, nil
}
func (s *storedStemStore) SaveStems(_ context.Context, r StemCacheRecord) error {
	s.mu.Lock()
	s.recordsBySong[r.SongID] = r
	s.mu.Unlock()
	return s.recordingStemStore.SaveStems(context.Background(), r)
}

func stemFile(t *testing.T, path string, samples []float32) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeTestWAV(path, samples); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTauriEraStemRowsHydrateAndCacheHit(t *testing.T) {
	dir := t.TempDir()
	stemDir := filepath.Join(dir, "library-stems", "song")
	vocals := stemFile(t, filepath.Join(stemDir, "vocals.ogg"), []float32{0.1, 0.1})
	accomp := stemFile(t, filepath.Join(stemDir, "accompaniment.ogg"), []float32{0.1, 0.1})
	store := &storedStemStore{recordsBySong: map[string]StemCacheRecord{}, recordingStemStore: recordingStemStore{dir: stemDir}}
	store.recordsBySong["song"] = StemCacheRecord{SongID: "song", Mode: model.StemModeTwo, ModelVariant: model.ModelVariantHtdemucsFT, Paths: model.StemPaths{Vocals: &vocals, Accomp: &accomp}}
	backend := newFakeBackend(4096)
	svc := NewService(ServiceOptions{AppDataDir: dir, StemMode: model.StemModeTwo, StemStore: store, LoadPCM: func(context.Context, string) (PCM, error) { return testPCM(100), nil }, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }})
	statuses, err := svc.AllStatuses(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	hydrated := statuses["song"]
	if hydrated.State != model.SeparationCompleted || !hydrated.CacheHit || hydrated.ModelVariant == nil || *hydrated.ModelVariant != string(model.ModelVariantHtdemucsFT) {
		t.Fatalf("hydrated status %#v", hydrated)
	}
	st, err := svc.Separate(context.Background(), "song")
	if err != nil {
		t.Fatal(err)
	}
	if !st.CacheHit || backend.runs.Load() != 0 {
		t.Fatalf("cache hit %v runs %d", st.CacheHit, backend.runs.Load())
	}
}

func TestUpgradeAndReSeparateBypassExistingTwoStemCache(t *testing.T) {
	dir := t.TempDir()
	stemDir := filepath.Join(dir, "stems", "song")
	vocals := stemFile(t, filepath.Join(stemDir, "vocals.wav"), []float32{0.1, 0.1})
	accomp := stemFile(t, filepath.Join(stemDir, "accompaniment.wav"), []float32{0.1, 0.1})
	store := &storedStemStore{recordsBySong: map[string]StemCacheRecord{}, recordingStemStore: recordingStemStore{dir: stemDir}}
	store.recordsBySong["song"] = StemCacheRecord{SongID: "song", Mode: model.StemModeTwo, ModelVariant: model.ModelVariantHtdemucs, Paths: model.StemPaths{Vocals: &vocals, Accomp: &accomp}}
	backend := newFakeBackend(4096)
	svc := NewService(ServiceOptions{AppDataDir: dir, StemMode: model.StemModeTwo, StemStore: store, LoadPCM: func(context.Context, string) (PCM, error) { return testPCM(100), nil }, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }})
	if _, err := svc.UpgradeStems(context.Background(), "song", false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return statusOf(svc, "song").State == model.SeparationCompleted })
	if backend.runs.Load() != 1 {
		t.Fatalf("upgrade did not run backend: %d", backend.runs.Load())
	}
	store.mu.Lock()
	upgraded := store.recordsBySong["song"]
	store.mu.Unlock()
	if upgraded.Mode != model.StemModeFour {
		t.Fatalf("upgrade record %#v", upgraded)
	}
	if _, err := svc.ReSeparate(context.Background(), "song", model.StemModeTwo); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return backend.runs.Load() == 2 && statusOf(svc, "song").State == model.SeparationCompleted
	})
	store.recordingStemStore.mu.Lock()
	deleted := len(store.deleted)
	store.recordingStemStore.mu.Unlock()
	if deleted == 0 {
		t.Fatal("re-separation did not clear the stem cache")
	}
}

func TestCancelBatchStopsRemainingSongs(t *testing.T) {
	dir := t.TempDir()
	block := make(chan struct{})
	backend := newFakeBackend(4096)
	svc := NewService(ServiceOptions{AppDataDir: dir, LoadPCM: func(ctx context.Context, id string) (PCM, error) {
		if id == "a" {
			<-block
		}
		return testPCM(100), nil
	}, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }})
	if err := svc.StartBatch(context.Background(), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return statusOf(svc, "a").State == model.SeparationRunning })
	if err := svc.CancelBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	close(block)
	waitFor(t, func() bool { return statusOf(svc, "a").State != model.SeparationRunning })
	if statusOf(svc, "b").State == model.SeparationCompleted {
		t.Fatal("cancellation still processed the remaining song")
	}
}

func TestDowngradeUsesCachedPortableStemPaths(t *testing.T) {
	dir := t.TempDir()
	stemDir := filepath.Join(dir, "library-stems", "song")
	vocals := stemFile(t, filepath.Join(stemDir, "vocals.ogg"), []float32{0.1, 0.1})
	drums := stemFile(t, filepath.Join(stemDir, "drums.ogg"), []float32{0.2, 0.2})
	bass := stemFile(t, filepath.Join(stemDir, "bass.ogg"), []float32{0.3, 0.3})
	other := stemFile(t, filepath.Join(stemDir, "other.ogg"), []float32{0.4, 0.4})
	store := &storedStemStore{recordsBySong: map[string]StemCacheRecord{}, recordingStemStore: recordingStemStore{dir: stemDir}}
	store.recordsBySong["song"] = StemCacheRecord{SongID: "song", Mode: model.StemModeFour, ModelVariant: model.ModelVariantHtdemucs, Paths: model.StemPaths{Vocals: &vocals, Drums: &drums, Bass: &bass, Other: &other}}
	svc := NewService(ServiceOptions{AppDataDir: dir, StemStore: store})
	st, err := svc.DowngradeStems(context.Background(), "song")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != model.SeparationCompleted || st.StemPaths.Accomp == nil {
		t.Fatalf("status %#v", st)
	}
	for _, path := range []string{drums, bass, other} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s was not removed", path)
		}
	}
	if got := store.recordsBySong["song"]; got.Mode != model.StemModeTwo || got.Paths.Accomp == nil {
		t.Fatalf("downgraded record %#v", got)
	}
}

func TestStemMaintenanceEstimatesAndBulkResults(t *testing.T) {
	dir := t.TempDir()
	stemDir := filepath.Join(dir, "library-stems", "song")
	vocals := stemFile(t, filepath.Join(stemDir, "vocals.ogg"), []float32{0.1, 0.1})
	drums := stemFile(t, filepath.Join(stemDir, "drums.ogg"), []float32{0.2, 0.2})
	bass := stemFile(t, filepath.Join(stemDir, "bass.ogg"), []float32{0.3, 0.3})
	other := stemFile(t, filepath.Join(stemDir, "other.ogg"), []float32{0.4, 0.4})
	store := &storedStemStore{recordsBySong: map[string]StemCacheRecord{}, recordingStemStore: recordingStemStore{dir: stemDir}}
	store.recordsBySong["song"] = StemCacheRecord{SongID: "song", Mode: model.StemModeFour, ModelVariant: model.ModelVariantHtdemucs, Paths: model.StemPaths{Vocals: &vocals, Drums: &drums, Bass: &bass, Other: &other}}
	svc := NewService(ServiceOptions{AppDataDir: dir, StemStore: store})
	size, err := svc.EstimateStemsSize(context.Background())
	if err != nil || size == 0 {
		t.Fatalf("stem size %d %v", size, err)
	}
	savings, err := svc.EstimateDowngradeSavings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	result, err := svc.DowngradeAllToTwoStem(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.DowngradedCount != 1 || result.FreedBytes != savings {
		t.Fatalf("downgrade result %#v savings %d", result, savings)
	}
	deleted, err := svc.DeleteAllStems(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if deleted.DeletedCount != 1 || deleted.FreedBytes == 0 {
		t.Fatalf("delete result %#v", deleted)
	}
}

func writeTestWAV(path string, samples []float32) error {
	sink := newWAVSink(path, SampleRate, Channels)
	if err := sink.Write(samples); err != nil {
		sink.Discard()
		return err
	}
	return sink.Close()
}

type recordingStemStore struct {
	mu      sync.Mutex
	dir     string
	records []StemCacheRecord
	deleted []string
}

func (s *recordingStemStore) StemDirectory(context.Context, string) (string, error) {
	return s.dir, nil
}
func (s *recordingStemStore) SaveStems(_ context.Context, r StemCacheRecord) error {
	s.mu.Lock()
	s.records = append(s.records, r)
	s.mu.Unlock()
	return nil
}
func (s *recordingStemStore) DeleteStems(_ context.Context, id string) error {
	s.mu.Lock()
	s.deleted = append(s.deleted, id)
	s.mu.Unlock()
	return nil
}
func (s *recordingStemStore) LoadStems(context.Context, string) (*StemCacheRecord, error) {
	return nil, nil
}
func (s *recordingStemStore) ListStems(context.Context) ([]StemCacheRecord, error) {
	return nil, nil
}

func TestSeparationPersistsStemsThroughStore(t *testing.T) {
	dir := t.TempDir()
	store := &recordingStemStore{dir: filepath.Join(dir, "library-stems")}
	backend := newFakeBackend(4096)
	svc := NewService(ServiceOptions{AppDataDir: dir, StemMode: model.StemModeTwo, StemStore: store, LoadPCM: func(context.Context, string) (PCM, error) { return testPCM(100), nil }, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }})
	if _, err := svc.Separate(context.Background(), "song"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		st := statusOf(svc, "song")
		return st.State == model.SeparationCompleted || st.State == model.SeparationFailed
	})
	st := statusOf(svc, "song")
	if st.State != model.SeparationCompleted {
		t.Fatalf("state %#v", st)
	}
	if len(store.records) != 1 || store.records[0].SongID != "song" || store.records[0].Paths.Accomp == nil {
		t.Fatalf("records %#v", store.records)
	}
	if _, err := os.Stat(filepath.Join(store.dir, "vocals.ogg")); err != nil {
		t.Fatal("stem not written through store directory")
	}
}

func TestDeleteRuntimeRefusesProcessCommit(t *testing.T) {
	app := t.TempDir()
	svc := NewService(ServiceOptions{AppDataDir: app, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	ortProcessState.Lock()
	oldPath, oldRuntime := ortProcessState.committedPath, ortProcessState.runtime
	ortProcessState.committedPath, ortProcessState.runtime = "/tmp/committed", &ortRuntime{}
	ortProcessState.Unlock()
	defer func() {
		ortProcessState.Lock()
		ortProcessState.committedPath, ortProcessState.runtime = oldPath, oldRuntime
		ortProcessState.Unlock()
	}()
	if err := svc.DeleteRuntime(context.Background()); err == nil {
		t.Fatal("process-committed runtime deletion was accepted")
	}
}

func TestBackendFactoryPrefersProcessCommittedRuntime(t *testing.T) {
	ortProcessState.Lock()
	oldPath, oldRuntime := ortProcessState.committedPath, ortProcessState.runtime
	ortProcessState.committedPath, ortProcessState.runtime = filepath.Join(t.TempDir(), "missing-ort-library"), nil
	ortProcessState.Unlock()
	defer func() {
		ortProcessState.Lock()
		ortProcessState.committedPath, ortProcessState.runtime = oldPath, oldRuntime
		ortProcessState.Unlock()
	}()
	_, err := defaultBackendFactory(t.TempDir())(context.Background(), "model.onnx", model.ExecutionProviderCPU)
	if err == nil || errors.Is(err, ErrNoRuntime) {
		t.Fatalf("committed runtime was ignored: %v", err)
	}
}

func TestModelStatusTrustsVerifiedNewerIdentityAndRejectsCorruption(t *testing.T) {
	app := t.TempDir()
	svc := NewService(ServiceOptions{AppDataDir: app, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	path := managedModelPath(app, model.ModelVariantHtdemucs)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	contents := []byte("newer catalog model")
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	sha := digestBytes(contents)
	if err := writeJSONAtomic(modelMetaPath(path), &modelMeta{ArtifactID: "newer-artifact", SHA256: sha, Size: uint64(len(contents)), Generation: 99, Version: "v99"}); err != nil {
		t.Fatal(err)
	}
	status, err := svc.ModelStatus(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Downloaded || status.LegacyInstallPresent {
		t.Fatalf("verified newer identity was not accepted: %#v", status)
	}

	corrupt := []byte("newer catalog model")
	corrupt[0] ^= 0xff
	if err := os.WriteFile(path, corrupt, 0o644); err != nil {
		t.Fatal(err)
	}
	status, err = svc.ModelStatus(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if status.Downloaded || !status.LegacyInstallPresent {
		t.Fatalf("corrupt installed model was accepted: %#v", status)
	}
}

func TestCurrentModelBootstrapStatusMatchesDisk(t *testing.T) {
	app := t.TempDir()
	svc := NewService(ServiceOptions{AppDataDir: app, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	if got := svc.CurrentModelBootstrapStatus().State; got != model.ModelBootstrapPending {
		t.Fatalf("empty model state = %q, want pending", got)
	}
	path := managedModelPath(app, model.ModelVariantHtdemucs)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := svc.CurrentModelBootstrapStatus().State; got != model.ModelBootstrapOutdated {
		t.Fatalf("unidentified model state = %q, want outdated", got)
	}
	contents := []byte("verified model")
	if err := os.WriteFile(path, contents, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONAtomic(modelMetaPath(path), &modelMeta{ArtifactID: "artifact", SHA256: digestBytes(contents), Size: uint64(len(contents)), Version: "v1"}); err != nil {
		t.Fatal(err)
	}
	status := svc.CurrentModelBootstrapStatus()
	if status.State != model.ModelBootstrapReady || status.ModelPath != path {
		t.Fatalf("verified model status = %#v", status)
	}
}

func TestCurrentRuntimeStatusReadsActiveInstallation(t *testing.T) {
	app := t.TempDir()
	artifact := "runtime-test"
	library := filepath.Join(runtimeDir(app, artifact), "lib", ORTRuntimeFilename())
	if err := os.MkdirAll(filepath.Dir(library), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(library, []byte("ort"), 0o644); err != nil {
		t.Fatal(err)
	}
	active := &activeRuntime{ArtifactID: artifact, Version: "1.32.0", Library: filepath.ToSlash(filepath.Join("lib", ORTRuntimeFilename())), ArchiveSHA256: digestBytes([]byte("archive"))}
	if err := writeJSONAtomic(activeRuntimePath(app), active); err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{AppDataDir: app, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	status := svc.CurrentRuntimeStatus()
	if status.State != model.RuntimeReady || status.Version != "1.32.0" || status.RuntimePath != library {
		t.Fatalf("runtime status = %#v", status)
	}
}

func TestRuntimeInstallPublishesProgressAndFinalState(t *testing.T) {
	libraryName := ORTRuntimeFilename()
	if libraryName == "libonnxruntime.dylib" {
		libraryName = "libonnxruntime.1.32.0.dylib"
	} else if libraryName == "libonnxruntime.so" {
		libraryName = "libonnxruntime.so.1.32.0"
	}
	libraryPath := "root/lib/" + libraryName
	archive := tgzArchive(t, map[string][]byte{libraryPath: []byte("fake ort")})
	server, archiveSHA := serveBytes(t, archive)
	rt := &CatalogRuntime{ArtifactID: "runtime-test", Filename: "runtime.tar.gz", ByteSize: uint64(len(archive)), ArchiveDigest: archiveSHA, DownloadURL: server.URL, ExtractedFileDigests: map[string]struct{}{libraryPath: {}}}
	rt.Runtime.Version = "test"
	probes := 0
	svc := NewService(ServiceOptions{AppDataDir: t.TempDir(), HTTPClient: server.Client(), BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}, CommitRuntime: func(string, model.ExecutionProvider, string) error {
		probes++
		return nil
	}})
	var states []model.RuntimeBootstrapState
	svc.SetHooks(Hooks{Runtime: func(status model.RuntimeStatus) { states = append(states, status.State) }})
	if err := svc.installRuntimeWithStatus(context.Background(), rt, nil); err != nil {
		t.Fatal(err)
	}
	want := []model.RuntimeBootstrapState{model.RuntimeDownloading, model.RuntimeInstalling, model.RuntimeProbing, model.RuntimeActivating, model.RuntimeReady}
	at := 0
	for _, state := range states {
		if at < len(want) && state == want[at] {
			at++
		}
	}
	if at != len(want) {
		t.Fatalf("runtime states %v do not contain ordered phases %v", states, want)
	}
	if probes != 1 {
		t.Fatalf("runtime compatibility probes = %d, want 1", probes)
	}
}

func TestRuntimeInstallProbeFailureReportsProbePhase(t *testing.T) {
	libraryPath := "root/lib/" + ORTRuntimeFilename()
	archive := tgzArchive(t, map[string][]byte{libraryPath: []byte("fake ort")})
	server, archiveSHA := serveBytes(t, archive)
	rt := &CatalogRuntime{ArtifactID: "runtime-test", Filename: "runtime.tar.gz", ByteSize: uint64(len(archive)), ArchiveDigest: archiveSHA, DownloadURL: server.URL, ExtractedFileDigests: map[string]struct{}{libraryPath: {}}}
	rt.Runtime.Version = "test"
	app := t.TempDir()
	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: server.Client(), BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}, CommitRuntime: func(string, model.ExecutionProvider, string) error {
		return errors.New("incompatible runtime")
	}})
	var statuses []model.RuntimeStatus
	svc.SetHooks(Hooks{Runtime: func(status model.RuntimeStatus) { statuses = append(statuses, status) }})
	if err := svc.installRuntimeWithStatus(context.Background(), rt, nil); err == nil {
		t.Fatal("incompatible runtime installed")
	}
	if len(statuses) == 0 {
		t.Fatal("no runtime statuses published")
	}
	last := statuses[len(statuses)-1]
	if last.State != model.RuntimeFailed || last.FailurePhase != model.RuntimeFailureProbe {
		t.Fatalf("final runtime status = %#v", last)
	}
	if readActiveRuntime(app) != nil || readCandidateRuntime(app) != nil {
		t.Fatal("failed probe left a runtime active or staged")
	}
	if _, err := os.Stat(runtimeDir(app, rt.ArtifactID)); !os.IsNotExist(err) {
		t.Fatalf("failed probe left the engine files on disk: %v", err)
	}
}

func TestApplyRuntimeUpdatePolicyPublishesAvailableUpdate(t *testing.T) {
	app := t.TempDir()
	oldArtifact := "runtime-old"
	library := filepath.Join(runtimeDir(app, oldArtifact), "lib", ORTRuntimeFilename())
	if err := os.MkdirAll(filepath.Dir(library), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(library, []byte("old runtime"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONAtomic(activeRuntimePath(app), &activeRuntime{ArtifactID: oldArtifact, Version: "1.0", Library: filepath.ToSlash(filepath.Join("lib", ORTRuntimeFilename())), ArchiveSHA256: digestBytes([]byte("old archive"))}); err != nil {
		t.Fatal(err)
	}

	newLibrary := "root/lib/" + ORTRuntimeFilename()
	archive := tgzArchive(t, map[string][]byte{newLibrary: []byte("new runtime")})
	server, archiveSHA := serveBytes(t, archive)
	rt := CatalogRuntime{TargetTriple: CurrentTargetTriple()}
	rt.ArtifactID, rt.Filename, rt.ByteSize, rt.ArchiveDigest, rt.DownloadURL = "runtime-new", "runtime.tar.gz", uint64(len(archive)), archiveSHA, server.URL
	rt.ExtractedFileDigests = map[string]struct{}{newLibrary: {}}
	rt.Runtime.Version = "2.0"
	catalog := &VerifiedCatalog{Generation: 2, ReleaseID: "r2"}
	catalog.Manifest.Artifacts.Runtimes = []CatalogRuntime{rt}

	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: server.Client(), BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	states := make(chan model.RuntimeBootstrapState, 4)
	svc.SetHooks(Hooks{Runtime: func(status model.RuntimeStatus) { states <- status.State }})
	if err := svc.applyRuntimeUpdatePolicy(context.Background(), config.UpdateNotify, catalog); err != nil {
		t.Fatal(err)
	}
	select {
	case state := <-states:
		if state != model.RuntimeUpdateAvailable {
			t.Fatalf("state = %q, want update_available", state)
		}
	case <-time.After(time.Second):
		t.Fatal("no runtime update state published")
	}
}

func TestSeparationPreferenceSettersApplyImmediately(t *testing.T) {
	dir := t.TempDir()
	backend := newFakeBackend(4096)
	var gotPath string
	var gotProvider model.ExecutionProvider
	svc := NewService(ServiceOptions{AppDataDir: dir, LoadPCM: func(context.Context, string) (PCM, error) { return testPCM(1200), nil }, BackendFactory: func(_ context.Context, path string, provider model.ExecutionProvider) (InferenceBackend, error) {
		gotPath, gotProvider = path, provider
		return backend, nil
	}})
	svc.SetStemMode(model.StemModeFour)
	svc.SetModelVariant(model.ModelVariantHtdemucsFT)
	svc.SetExecutionProvider(model.ExecutionProviderWebGPU)
	if _, err := svc.Separate(context.Background(), "song"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return statusOf(svc, "song").State == model.SeparationCompleted })
	if gotPath != managedModelPath(dir, model.ModelVariantHtdemucsFT) || gotProvider != model.ExecutionProviderWebGPU {
		t.Fatalf("backend got path %q provider %q", gotPath, gotProvider)
	}
	if statusOf(svc, "song").StemPaths.Drums == nil {
		t.Fatal("four-stem preference did not apply")
	}
}

func TestDeleteModelRemovesManagedModelAndIdentity(t *testing.T) {
	app := t.TempDir()
	svc := NewService(ServiceOptions{AppDataDir: app, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	path := managedModelPath(app, model.ModelVariantHtdemucs)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("model"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelMetaPath(path), []byte(`{"artifact_id":"a","sha256":"`+digestBytes([]byte("model"))+`","size":5}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteModel(context.Background(), model.ModelVariantHtdemucs); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, modelMetaPath(path)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s remains: %v", p, err)
		}
	}
}

func TestCurrentRuntimeStatusUsesStagedCandidateForRestartState(t *testing.T) {
	app := t.TempDir()
	writeRuntime := func(artifact, version, metadataPath string) string {
		library := filepath.Join(runtimeDir(app, artifact), "lib", ORTRuntimeFilename())
		if err := os.MkdirAll(filepath.Dir(library), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(library, []byte(artifact), 0o644); err != nil {
			t.Fatal(err)
		}
		record := &activeRuntime{ArtifactID: artifact, Version: version, Library: filepath.ToSlash(filepath.Join("lib", ORTRuntimeFilename())), ArchiveSHA256: digestBytes([]byte(artifact))}
		if err := writeJSONAtomic(metadataPath, record); err != nil {
			t.Fatal(err)
		}
		return library
	}
	oldLibrary := writeRuntime("runtime-old", "1.0", activeRuntimePath(app))
	writeRuntime("runtime-new", "2.0", candidateRuntimePath(app))
	ortProcessState.Lock()
	ortProcessState.committedPath = oldLibrary
	ortProcessState.Unlock()
	t.Cleanup(func() {
		ortProcessState.Lock()
		ortProcessState.committedPath = ""
		ortProcessState.Unlock()
	})
	svc := NewService(ServiceOptions{AppDataDir: app, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	status := svc.CurrentRuntimeStatus()
	if status.State != model.RuntimeCandidateReadyRestartRequired || status.CandidateVersion == nil || *status.CandidateVersion != "2.0" || !status.RestartRequired {
		t.Fatalf("runtime status %#v", status)
	}
}

func TestFailedCandidateActivationRestoresPreviousStatus(t *testing.T) {
	app := t.TempDir()
	writeRuntime := func(artifact, version, metadataPath string) {
		library := filepath.Join(runtimeDir(app, artifact), "lib", ORTRuntimeFilename())
		if err := os.MkdirAll(filepath.Dir(library), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(library, []byte("not a dynamic library"), 0o644); err != nil {
			t.Fatal(err)
		}
		record := &activeRuntime{ArtifactID: artifact, Version: version, Library: filepath.ToSlash(filepath.Join("lib", ORTRuntimeFilename())), ArchiveSHA256: digestBytes([]byte(artifact))}
		if err := writeJSONAtomic(metadataPath, record); err != nil {
			t.Fatal(err)
		}
	}
	writeRuntime("runtime-old", "1.0", activeRuntimePath(app))
	writeRuntime("runtime-new", "2.0", candidateRuntimePath(app))
	svc := NewService(ServiceOptions{AppDataDir: app, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	var got []model.RuntimeStatus
	svc.SetHooks(Hooks{Runtime: func(status model.RuntimeStatus) { got = append(got, status) }})
	if err := svc.activatePendingCandidate(); err == nil {
		t.Fatal("invalid candidate activated")
	}
	if active := readActiveRuntime(app); active == nil || active.ArtifactID != "runtime-old" {
		t.Fatalf("active runtime %#v", active)
	}
	if len(got) == 0 || got[len(got)-1].State != model.RuntimeActivationFailedPreviousRestored {
		t.Fatalf("runtime statuses %#v", got)
	}
}

func TestBootstrapStartupPublishesActiveRuntimeLoadFailure(t *testing.T) {
	app := t.TempDir()
	library := filepath.Join(runtimeDir(app, "runtime-old"), "lib", ORTRuntimeFilename())
	if err := os.MkdirAll(filepath.Dir(library), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(library, []byte("not a dynamic library"), 0o644); err != nil {
		t.Fatal(err)
	}
	record := &activeRuntime{ArtifactID: "runtime-old", Version: "1.0", Library: filepath.ToSlash(filepath.Join("lib", ORTRuntimeFilename())), ArchiveSHA256: digestBytes([]byte("old"))}
	if err := writeJSONAtomic(activeRuntimePath(app), record); err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{AppDataDir: app, HTTPClient: errorHTTPClient{}})
	var statuses []model.RuntimeStatus
	svc.SetHooks(Hooks{Runtime: func(status model.RuntimeStatus) { statuses = append(statuses, status) }})
	_ = svc.BootstrapStartup(context.Background())
	if len(statuses) == 0 || statuses[len(statuses)-1].State != model.RuntimeFailed {
		t.Fatalf("runtime statuses %#v", statuses)
	}
}

type errorHTTPClient struct{}

func (errorHTTPClient) Do(*http.Request) (*http.Response, error) {
	return nil, errors.New("network disabled")
}
func TestStemSinkWritesDecodableOggVorbis(t *testing.T) {
	dir := t.TempDir()
	sink := newStemSink(dir, "vocals")
	frames := 2048
	samples := make([]float32, frames*2)
	for i := 0; i < frames; i++ {
		v := float32(math.Sin(float64(i)*0.03) * 0.2)
		samples[i*2], samples[i*2+1] = v, v
	}
	if err := sink.Write(samples); err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	path := StemOutputPath(dir, "vocals")
	if filepath.Ext(path) != ".ogg" {
		t.Fatalf("stem output path = %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 4 || string(data[:4]) != "OggS" {
		t.Fatalf("stem is not an Ogg stream: %q", data[:min(4, len(data))])
	}
	decoded, err := decodeStem(path)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.SampleRateHz != SampleRate || decoded.Channels != 2 || len(decoded.Samples) != len(samples) {
		t.Fatalf("decoded stem format/length = %dHz %dch %d samples", decoded.SampleRateHz, decoded.Channels, len(decoded.Samples))
	}
	if wavBytes := 44 + len(samples)*2; len(data) >= wavBytes/2 {
		t.Fatalf("ogg stem is not meaningfully compressed: %d bytes vs wav %d", len(data), wavBytes)
	}
}

func TestDeleteModelRemovesManagedArtifactAndMetadata(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(ServiceOptions{AppDataDir: dir, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	path := managedModelPath(dir, model.ModelVariantHtdemucs)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("model"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelMetaPath(path), []byte(`{"artifact_id":"a","sha256":"`+strings.Repeat("0", 64)+`","size":5,"version":"v"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteModel(context.Background(), model.ModelVariantHtdemucs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("model remained")
	}
	if _, err := os.Stat(modelMetaPath(path)); !os.IsNotExist(err) {
		t.Fatal("model metadata remained")
	}
	if err := svc.DeleteModel(context.Background(), model.ModelVariant("bogus")); err == nil {
		t.Fatal("invalid variant accepted")
	}
}

func TestBootstrapStatusesReflectManagedArtifacts(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(ServiceOptions{AppDataDir: dir, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	modelStatus, err := svc.ModelBootstrapStatus(context.Background())
	if err != nil || modelStatus.State != model.ModelBootstrapPending {
		t.Fatalf("initial model status %#v %v", modelStatus, err)
	}
	runtimeStatus, err := svc.RuntimeBootstrapStatus(context.Background())
	if err != nil || runtimeStatus.State != model.RuntimeMissing {
		t.Fatalf("initial runtime status %#v %v", runtimeStatus, err)
	}

	d, err := embeddedModelDownload(model.ModelVariantHtdemucs)
	if err != nil {
		t.Fatal(err)
	}
	modelPath := managedModelPath(dir, model.ModelVariantHtdemucs)
	if err := os.MkdirAll(filepath.Dir(modelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	contents := []byte("verified model")
	if err := os.WriteFile(modelPath, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONAtomic(modelMetaPath(modelPath), modelMeta{ArtifactID: d.ArtifactID, SHA256: digestBytes(contents), Size: uint64(len(contents)), Version: d.Tag}); err != nil {
		t.Fatal(err)
	}
	modelStatus, err = svc.ModelBootstrapStatus(context.Background())
	if err != nil || modelStatus.State != model.ModelBootstrapReady || modelStatus.ModelPath != modelPath {
		t.Fatalf("ready model status %#v %v", modelStatus, err)
	}

	catalog, err := EmbeddedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	rt, err := ResolveRuntime(&catalog.Manifest, CurrentTargetTriple())
	if err != nil {
		t.Fatal(err)
	}
	library := runtimeLibraryPath(rt.ExtractedFileDigests)
	active := &activeRuntime{ArtifactID: rt.ArtifactID, Version: rt.Runtime.Version, Library: library, ArchiveSHA256: rt.ArchiveDigest}
	libraryPath := active.libraryPath(dir)
	if err := os.MkdirAll(filepath.Dir(libraryPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(libraryPath, []byte("ort"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONAtomic(activeRuntimePath(dir), active); err != nil {
		t.Fatal(err)
	}
	runtimeStatus, err = svc.RuntimeBootstrapStatus(context.Background())
	if err != nil || runtimeStatus.State != model.RuntimeReady || runtimeStatus.RuntimePath != libraryPath || runtimeStatus.Version != rt.Runtime.Version {
		t.Fatalf("ready runtime status %#v %v", runtimeStatus, err)
	}
}

func TestSeparationRuntimeSettingsUpdateFutureJobs(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(ServiceOptions{AppDataDir: dir, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
		return newFakeBackend(4096), nil
	}})
	if err := svc.SetStemMode(model.StemModeFour); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetModelVariant(model.ModelVariantHtdemucsFT); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetExecutionProvider(model.ExecutionProviderXNNPACK); err != nil {
		t.Fatal(err)
	}
	if svc.opts.StemMode != model.StemModeFour || svc.opts.ModelVariant != model.ModelVariantHtdemucsFT || svc.opts.ExecutionProvider != model.ExecutionProviderXNNPACK {
		t.Fatalf("options not updated %#v", svc.opts)
	}
	for _, err := range []error{
		svc.SetStemMode(model.StemMode("bogus")),
		svc.SetModelVariant(model.ModelVariant("bogus")),
		svc.SetExecutionProvider(model.ExecutionProvider("bogus")),
	} {
		if err == nil {
			t.Fatal("invalid runtime setting accepted")
		}
	}
}

func TestDowngradeMaterializesPortableRemoteStemPaths(t *testing.T) {
	dir := t.TempDir()
	stemDir := filepath.Join(dir, "library-stems", "song")
	local := map[string]string{
		"stems/song/vocals.ogg": stemFile(t, filepath.Join(stemDir, "vocals.ogg"), []float32{0.1, 0.1}),
		"stems/song/drums.ogg":  stemFile(t, filepath.Join(stemDir, "drums.ogg"), []float32{0.2, 0.2}),
		"stems/song/bass.ogg":   stemFile(t, filepath.Join(stemDir, "bass.ogg"), []float32{0.3, 0.3}),
		"stems/song/other.ogg":  stemFile(t, filepath.Join(stemDir, "other.ogg"), []float32{0.4, 0.4}),
	}
	portable := func(path string) *string { return &path }
	store := &storedStemStore{recordsBySong: map[string]StemCacheRecord{}, recordingStemStore: recordingStemStore{dir: stemDir}}
	store.recordsBySong["song"] = StemCacheRecord{SongID: "song", Mode: model.StemModeFour, ModelVariant: model.ModelVariantHtdemucs, Paths: model.StemPaths{Vocals: portable("stems/song/vocals.ogg"), Drums: portable("stems/song/drums.ogg"), Bass: portable("stems/song/bass.ogg"), Other: portable("stems/song/other.ogg")}}
	materialized := map[string]int{}
	queued := []string{}
	svc := NewService(ServiceOptions{AppDataDir: dir, StemStore: store, QueueStemDelete: func(_ context.Context, songID string, paths []string) error {
		if songID != "song" {
			t.Fatalf("queue song %q", songID)
		}
		queued = append(queued, paths...)
		return nil
	}, MaterializeStem: func(_ context.Context, songID, path string) (string, error) {
		if songID != "song" {
			t.Fatalf("materialize song %q", songID)
		}
		materialized[path]++
		return local[path], nil
	}})
	st, err := svc.DowngradeStems(context.Background(), "song")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != model.SeparationCompleted {
		t.Fatalf("status %#v", st)
	}
	for _, path := range []string{"stems/song/vocals.ogg", "stems/song/drums.ogg", "stems/song/bass.ogg", "stems/song/other.ogg"} {
		if materialized[path] == 0 {
			t.Fatalf("%s was not materialized: %#v", path, materialized)
		}
	}
	for _, path := range []string{local["stems/song/drums.ogg"], local["stems/song/bass.ogg"], local["stems/song/other.ogg"]} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("materialized optional stem %s was not removed", path)
		}
	}
	if _, err := os.Stat(local["stems/song/vocals.ogg"]); err != nil {
		t.Fatalf("materialized vocals were removed: %v", err)
	}
	wantQueued := map[string]bool{"stems/song/drums.ogg": true, "stems/song/bass.ogg": true, "stems/song/other.ogg": true}
	if len(queued) != len(wantQueued) {
		t.Fatalf("queued deletions %#v", queued)
	}
	for _, path := range queued {
		if !wantQueued[path] {
			t.Fatalf("unexpected queued deletion %#v", queued)
		}
	}
}
