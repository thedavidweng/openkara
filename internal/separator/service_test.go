package separator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/events"
	"github.com/thedavidweng/openkara/internal/model"
)

type fakeBackend struct {
	segment         int
	inputs, outputs []TensorSpec
	runs            int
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
func (f *fakeBackend) Run(ctx context.Context, in map[string][]float32) (map[string][]float32, error) {
	f.runs++
	mix := in["mix"]
	t := ForwardFrames(f.segment)
	sout := make([]float32, 4*2*2*ContractFreqs*t)
	tout := make([]float32, 4*2*f.segment)
	for s := 0; s < 4; s++ {
		copy(tout[s*2*f.segment:(s+1)*2*f.segment], mix)
	}
	return map[string][]float32{"spectral_out": sout, "time_out": tout}, ctx.Err()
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

func TestEndToEndFakeBackendWritesTwoAndFourStemFiles(t *testing.T) {
	for _, mode := range []model.StemMode{model.StemModeTwo, model.StemModeFour} {
		dir := t.TempDir()
		bus := events.NewBus()
		defer bus.Close()
		backend := newFakeBackend(4096)
		svc := NewService(ServiceOptions{AppDataDir: dir, Bus: bus, StemMode: mode, LoadPCM: func(context.Context, string) (PCM, error) { return testPCM(1200), nil }, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }})
		_, err := svc.Separate(context.Background(), "song")
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			st, _ := svc.Status(context.Background(), "song")
			return st.State == model.SeparationCompleted || st.State == model.SeparationFailed
		})
		st, _ := svc.Status(context.Background(), "song")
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
		if backend.runs != 1 {
			t.Fatalf("runs=%d", backend.runs)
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
		st, _ := svc.Status(context.Background(), "song")
		return st.State == model.SeparationCompleted
	})
	st, e := svc.Separate(context.Background(), "song")
	if e != nil {
		t.Fatal(e)
	}
	if !st.CacheHit || backend.runs != 1 {
		t.Fatalf("cache hit %v runs %d", st.CacheHit, backend.runs)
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
		st, _ := svc.Status(context.Background(), "a")
		return st.State == model.SeparationRunning
	})
	if e := svc.Cancel(context.Background(), "a"); e != nil {
		t.Fatal(e)
	}
	close(block)
	waitFor(t, func() bool {
		st, _ := svc.Status(context.Background(), "a")
		return st.State != model.SeparationRunning
	})
	if e := svc.CancelBatch(context.Background()); e == nil {
		t.Fatal("expected no-batch error")
	}
}

func TestBatchSeparationCompletes(t *testing.T) {
	dir := t.TempDir()
	bus := events.NewBus()
	defer bus.Close()
	backend := newFakeBackend(4096)
	factory := func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) { return backend, nil }
	load := func(context.Context, string) (PCM, error) { return testPCM(100), nil }
	svc := NewService(ServiceOptions{AppDataDir: dir, Bus: bus, LoadPCM: load, BackendFactory: factory})
	if err := svc.StartBatch(context.Background(), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		b, _ := svc.BatchStatus(context.Background())
		return b.Total == 2 && b.CurrentSongID == nil && (b.Completed+b.Skipped+b.Failed) == 2
	})
	b, _ := svc.BatchStatus(context.Background())
	if b.Completed != 2 || b.Failed != 0 {
		t.Fatalf("batch %#v", b)
	}
	if err := svc.StartBatch(context.Background(), nil); err == nil {
		t.Fatal("expected empty batch error")
	}
}

func TestStemSinkAtomicPromotionAndDiscard(t *testing.T) {
	dir := t.TempDir()
	sink := newStemSink(dir, "vocals", StemFormatWAV)
	if err := sink.Write([]float32{0.1, -0.1, 0.2, -0.2}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(StemOutputPath(dir, "vocals", StemFormatWAV)); !os.IsNotExist(err) {
		t.Fatal("final stem appeared before close")
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(StemOutputPath(dir, "vocals", StemFormatWAV)); err != nil {
		t.Fatal("final stem missing after close", err)
	}
	if _, err := os.Stat(StemOutputPath(dir, "vocals", StemFormatWAV) + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("temporary stem remained after close")
	}

	discarded := newStemSink(dir, "drums", StemFormatWAV)
	if err := discarded.Write([]float32{0.1, -0.1}); err != nil {
		t.Fatal(err)
	}
	discarded.Discard()
	if _, err := os.Stat(StemOutputPath(dir, "drums", StemFormatWAV)); !os.IsNotExist(err) {
		t.Fatal("discarded stem promoted")
	}
	if _, err := os.Stat(StemOutputPath(dir, "drums", StemFormatWAV) + ".tmp"); !os.IsNotExist(err) {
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
		if err := WriteWAV(StemOutputPath(dir, stem, StemFormatWAV), samples, SampleRate, Channels); err != nil {
			t.Fatal(err)
		}
	}
	write("vocals", []float32{0.1, 0.1, 0.1, 0.1})
	write("drums", []float32{0.2, 0.2, 0.2, 0.2})
	write("bass", []float32{0.3, 0.3, 0.3, 0.3})
	write("other", []float32{0.6, 0.6, 0.6, 0.6, 0.2, 0.2})
	svc := NewService(ServiceOptions{AppDataDir: filepath.Dir(filepath.Dir(dir)), StemFormat: StemFormatWAV, BackendFactory: func(context.Context, string, model.ExecutionProvider) (InferenceBackend, error) {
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
		if _, err := os.Stat(StemOutputPath(dir, stem, StemFormatWAV)); !os.IsNotExist(err) {
			t.Fatalf("%s was not removed", stem)
		}
	}
	accomp, err := readWAVSamples(*st.StemPaths.Accomp)
	if err != nil {
		t.Fatal(err)
	}
	if len(accomp) != 6 {
		t.Fatalf("mixed samples len %d", len(accomp))
	}
	// 0.2+0.3+0.6=1.1, so the first frame is normalized to 1.1/1.1=1;
	// the zero-padded tail is 0.2/1.1.
	if accomp[0] < 0.999 || accomp[4] < 0.17 || accomp[4] > 0.19 {
		t.Fatalf("unexpected mix samples %v", accomp)
	}
}

func readWAVSamples(path string) ([]float32, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) < 44 || string(b[:4]) != "RIFF" {
		return nil, os.ErrInvalid
	}
	out := make([]float32, (len(b)-44)/2)
	for i := range out {
		v := int16(uint16(b[44+i*2]) | uint16(b[45+i*2])<<8)
		out[i] = float32(v) / 32767
	}
	return out, nil
}

type recordingStemStore struct {
	dir     string
	records []StemCacheRecord
	deleted []string
}

func (s *recordingStemStore) StemDirectory(context.Context, string) (string, error) {
	return s.dir, nil
}
func (s *recordingStemStore) SaveStems(_ context.Context, r StemCacheRecord) error {
	s.records = append(s.records, r)
	return nil
}
func (s *recordingStemStore) DeleteStems(_ context.Context, id string) error {
	s.deleted = append(s.deleted, id)
	return nil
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
		st, _ := svc.Status(context.Background(), "song")
		return st.State == model.SeparationCompleted || st.State == model.SeparationFailed
	})
	st, _ := svc.Status(context.Background(), "song")
	if st.State != model.SeparationCompleted {
		t.Fatalf("state %#v", st)
	}
	if len(store.records) != 1 || store.records[0].SongID != "song" || store.records[0].Paths.Accomp == nil {
		t.Fatalf("records %#v", store.records)
	}
	if _, err := os.Stat(filepath.Join(store.dir, "vocals.wav")); err != nil {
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
