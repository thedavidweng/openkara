package remote

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/model"
)

type benchRemoteStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	latency time.Duration
}

func newBenchRemoteStore(latency time.Duration) *benchRemoteStore {
	return &benchRemoteStore{objects: map[string][]byte{}, latency: latency}
}

func (s *benchRemoteStore) wait(ctx context.Context) error {
	if s.latency <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(s.latency)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *benchRemoteStore) reset() {
	s.mu.Lock()
	s.objects = map[string][]byte{}
	s.mu.Unlock()
}

func (s *benchRemoteStore) Stat(ctx context.Context, path string) (string, int64, error) {
	if err := s.wait(ctx); err != nil {
		return "", 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.objects[path]
	if !ok {
		return "", 0, ErrNotFound
	}
	return fmt.Sprintf("%x", len(data)), int64(len(data)), nil
}

func (s *benchRemoteStore) ReadRange(ctx context.Context, path string, off, n int64) (io.ReadCloser, error) {
	if err := s.wait(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	data, ok := s.objects[path]
	s.mu.Unlock()
	if !ok {
		return nil, ErrNotFound
	}
	if off > int64(len(data)) {
		off = int64(len(data))
	}
	data = data[off:]
	if n >= 0 && n < int64(len(data)) {
		data = data[:n]
	}
	return io.NopCloser(strings.NewReader(string(data))), nil
}

func (s *benchRemoteStore) Put(ctx context.Context, path string, r io.Reader, size int64, ifRev string) (string, error) {
	if err := s.wait(ctx); err != nil {
		return "", err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, exists := s.objects[path]
	if (ifRev == "" && exists) || (ifRev != "" && (!exists || fmt.Sprintf("%x", len(existing)) != ifRev)) {
		return "", ErrConflict
	}
	s.objects[path] = data
	return fmt.Sprintf("%x", len(data)), nil
}

func (s *benchRemoteStore) ListDirs(ctx context.Context, path string) ([]Dir, error) {
	return nil, s.wait(ctx)
}

func (s *benchRemoteStore) ListFiles(ctx context.Context, folder string, pageSize int, yield func([]ListedFile) error) error {
	if err := s.wait(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	paths := make([]string, 0, len(s.objects))
	for path := range s.objects {
		paths = append(paths, path)
	}
	s.mu.Unlock()
	sort.Strings(paths)
	page := make([]ListedFile, 0, listFilesPageSize(pageSize))
	flush := func() error {
		if len(page) == 0 {
			return nil
		}
		out := append([]ListedFile(nil), page...)
		page = page[:0]
		return yield(out)
	}
	for _, path := range paths {
		s.mu.Lock()
		size := int64(len(s.objects[path]))
		s.mu.Unlock()
		page = append(page, ListedFile{Path: path, Size: size, Revision: fmt.Sprintf("%x", size)})
		if len(page) >= listFilesPageSize(pageSize) {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

func (s *benchRemoteStore) Delete(ctx context.Context, path string) error {
	if err := s.wait(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.objects, path)
	s.mu.Unlock()
	return nil
}

func benchPublishRuntime(b *testing.B, mediaFiles int, latency time.Duration) (*Service, *libraryRuntime, *benchRemoteStore) {
	b.Helper()
	root := b.TempDir()
	appData := filepath.Join(root, "app")
	mediaRoot := filepath.Join(root, "media-root")
	if err := os.MkdirAll(filepath.Join(mediaRoot, "media"), 0o755); err != nil {
		b.Fatal(err)
	}
	dbPath := filepath.Join(mediaRoot, cache.LibraryDatabaseFilename)
	db, err := cache.Open(dbPath)
	if err != nil {
		b.Fatal(err)
	}
	payload := strings.Repeat("x", 1024)
	for i := 0; i < mediaFiles; i++ {
		rel := fmt.Sprintf("media/song-%03d.mp3", i)
		path := filepath.Join(mediaRoot, filepath.FromSlash(rel))
		if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
			b.Fatal(err)
		}
		filePath := rel
		title := fmt.Sprintf("song %03d", i)
		song := &model.Song{Hash: fmt.Sprintf("song-%03d", i), FilePath: &filePath, Title: &title, ImportedAt: 1, AudioSourceKind: model.AudioSourceOriginal}
		if err := db.UpsertSong(context.Background(), song); err != nil {
			b.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		b.Fatal(err)
	}
	store := newBenchRemoteStore(latency)
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "bench-library", CachedDBPath: &dbPath}
	svc := &Service{appData: appData}
	rt := &libraryRuntime{library: lib, store: store}
	return svc, rt, store
}

func resetBenchPublishRuntime(svc *Service, rt *libraryRuntime, store *benchRemoteStore) {
	store.reset()
	rt.mu.Lock()
	rt.state = libraryState{Dirty: true, MutationSeq: 1, Status: StatePublishing}
	rt.mu.Unlock()
	_ = os.Remove(svc.statePath(rt.library.ID))
}

func BenchmarkPublishMissingMedia_100x1KiB(b *testing.B) {
	svc, rt, store := benchPublishRuntime(b, 100, 500*time.Microsecond)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		resetBenchPublishRuntime(svc, rt, store)
		b.StartTimer()
		if err := svc.publishRuntimeFromMediaRoot(ctx, rt, false, ""); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMediaCacheReadAt_MemHit(b *testing.B) {
	data := make([]byte, cacheBlock)
	for i := range data {
		data[i] = byte(i*31 + i/257)
	}
	store := newBenchRemoteStore(0)
	store.objects["media/bench.bin"] = data
	mediaCache := NewMediaCache(b.TempDir(), 0)
	defer mediaCache.Close()
	reader, err := mediaCache.OpenRangeReader(context.Background(), store, "lib", "media/bench.bin", uint64(len(data)))
	if err != nil {
		b.Fatal(err)
	}
	defer reader.Close()
	key := cacheKey("lib", "media/bench.bin", reader.Revision(), uint64(len(data)))
	mediaCache.putMemBlock(memBlockKey{entryKey: key, blockStart: 0}, data)
	buf := make([]byte, 32<<10)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err = reader.ReadAt(buf, 128)
	}
	b.StopTimer()
	if err != nil {
		b.Fatal(err)
	}
}

func BenchmarkPublishStateJournal_1000Uploads(b *testing.B) {
	root := b.TempDir()
	svc := &Service{appData: root}
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "bench-library"}
	rt := &libraryRuntime{library: lib, store: newBenchRemoteStore(0)}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		rt.mu.Lock()
		rt.state = libraryState{}
		rt.mu.Unlock()
		_ = os.Remove(svc.statePath(lib.ID))
		b.StartTimer()
		for upload := 0; upload < 1000; upload++ {
			svc.recordUpload(rt, model.UploadStatusSnapshot{SongID: fmt.Sprintf("song-%04d", upload), State: model.UploadCompleted, Percent: 100})
		}
	}
}

func BenchmarkReconcileStemRows_5000Songs(b *testing.B) {
	root := b.TempDir()
	db, err := cache.Open(filepath.Join(root, cache.LibraryDatabaseFilename))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	const count = 5000
	songs := make([]model.Song, 0, count)
	order := make([]string, 0, count*2)
	for i := 0; i < count; i++ {
		hash := fmt.Sprintf("song-%05d", i)
		filePath := fmt.Sprintf("media/%s.mp3", hash)
		songs = append(songs, model.Song{Hash: hash, FilePath: &filePath})
		if err := db.UpsertSong(ctx, &model.Song{Hash: hash, FilePath: &filePath, ImportedAt: 1, AudioSourceKind: model.AudioSourceOriginal}); err != nil {
			b.Fatal(err)
		}
		vocals := fmt.Sprintf("stems/%s/vocals.wav", hash)
		accomp := fmt.Sprintf("stems/%s/accomp.wav", hash)
		order = append(order, vocals, accomp)
		if err := db.UpsertStems(ctx, cache.StemCacheEntry{SongHash: hash, VocalsPath: vocals, AccompPath: accomp, SeparatedAt: 1, ModelVariant: string(model.ModelVariantHtdemucs)}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := reconcileStemRows(ctx, db, songs, order, root, map[string]bool{}, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReconcileStemRows_5000ChangedSongs(b *testing.B) {
	root := b.TempDir()
	db, err := cache.Open(filepath.Join(root, cache.LibraryDatabaseFilename))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	const count = 5000
	songs := make([]model.Song, 0, count)
	order := make([]string, 0, count*2)
	mediaUploaded := make(map[string]bool, count*3)
	objectIDs := make(map[string]string, count*3)
	uploadStatuses := make(map[string]model.UploadStatusSnapshot, count)
	for i := 0; i < count; i++ {
		hash := fmt.Sprintf("song-%05d", i)
		filePath := fmt.Sprintf("media/%s.mp3", hash)
		songs = append(songs, model.Song{Hash: hash, FilePath: &filePath})
		if err := db.UpsertSong(ctx, &model.Song{Hash: hash, FilePath: &filePath, ImportedAt: 1, AudioSourceKind: model.AudioSourceOriginal}); err != nil {
			b.Fatal(err)
		}
		vocals := fmt.Sprintf("stems/%s/vocals.wav", hash)
		accomp := fmt.Sprintf("stems/%s/accomp.wav", hash)
		order = append(order, vocals, accomp)
		mediaUploaded[filePath] = true
		mediaUploaded[vocals] = true
		mediaUploaded[accomp] = true
		objectIDs[filePath] = "obj-m-" + hash
		objectIDs[vocals] = "obj-v-" + hash
		objectIDs[accomp] = "obj-a-" + hash
		uploadStatuses[hash] = model.UploadStatusSnapshot{SongID: hash, State: model.UploadCompleted, Percent: 100}
	}
	svc := &Service{appData: filepath.Join(root, "app")}
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "bench-library"}
	rt := &libraryRuntime{
		library: lib,
		store:   newBenchRemoteStore(0),
		state: libraryState{
			PublishedRev:   "rev-1",
			MediaUploaded:  mediaUploaded,
			ObjectIDs:      objectIDs,
			UploadStatuses: uploadStatuses,
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if _, err := db.ExecContext(ctx, `DELETE FROM stems`); err != nil {
			b.Fatal(err)
		}
		rt.mu.Lock()
		rt.state.Dirty = false
		rt.state.MutationSeq = 0
		rt.stateJournalDirty = false
		rt.mu.Unlock()
		_ = os.Remove(svc.statePath(lib.ID))
		b.StartTimer()
		changed, err := reconcileStemRows(ctx, db, songs, order, root, mediaUploaded, func() { svc.markRuntimeLocalMutation(rt) })
		if err != nil {
			b.Fatal(err)
		}
		if !changed {
			b.Fatal("expected stem rows to change")
		}
	}
}

func BenchmarkPendingDeletes_200Objects(b *testing.B) {
	root := b.TempDir()
	svc := &Service{appData: root}
	store := newBenchRemoteStore(500 * time.Microsecond)
	lib := model.RegisteredLibrary{Kind: model.LibraryKindRemote, ID: "bench-library"}
	rt := &libraryRuntime{library: lib, store: store}
	ctx := context.Background()
	paths := make([]string, 200)
	for i := range paths {
		paths[i] = fmt.Sprintf("stems/song-%03d/vocals.wav", i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		store.reset()
		rt.mu.Lock()
		rt.state = libraryState{PendingDeletes: map[string]bool{}, MediaUploaded: map[string]bool{}}
		for _, path := range paths {
			rt.state.PendingDeletes[path] = true
			rt.state.MediaUploaded[path] = true
			store.objects[path] = []byte("x")
		}
		rt.mu.Unlock()
		b.StartTimer()
		if err := svc.processPendingDeletes(ctx, rt, nil); err != nil {
			b.Fatal(err)
		}
	}
}
