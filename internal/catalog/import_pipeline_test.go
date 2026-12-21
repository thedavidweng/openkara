package catalog

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	librarylib "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

type concurrentFakeSource struct {
	mu       sync.Mutex
	handlers map[string]func(ctx context.Context, params any) (any, error)
}

func (f *concurrentFakeSource) CallSource(ctx context.Context, sourceID, method string, params any, out any) error {
	f.mu.Lock()
	handler := f.handlers[method]
	f.mu.Unlock()
	if handler == nil {
		return errors.New("unexpected method " + method)
	}
	result, err := handler(ctx, params)
	if err != nil {
		return err
	}
	data, _ := json.Marshal(result)
	return json.Unmarshal(data, out)
}

type trackingImportLibrary struct {
	*librarylib.Service
	mu            sync.Mutex
	batchSizes    []int
	suppressFlags []bool
}

func (l *trackingImportLibrary) ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error) {
	l.mu.Lock()
	l.batchSizes = append(l.batchSizes, len(paths))
	l.suppressFlags = append(l.suppressFlags, options.SuppressUpdateHook)
	l.mu.Unlock()
	return l.Service.ImportSongs(ctx, paths, options)
}

func makeTestWAVBytes(seed int) []byte {
	const (
		sampleRate = 8000
		numSamples = 800
		dataSize   = numSamples * 2
	)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	freq := 220.0 + float64(seed*17)
	for i := 0; i < numSamples; i++ {
		sample := int16(math.Sin(2*math.Pi*freq*float64(i)/float64(sampleRate)) * 8000)
		_ = binary.Write(&buf, binary.LittleEndian, sample)
	}
	return buf.Bytes()
}

func makeTestPNGBytes() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 180, B: 240, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func newRealLibraryForCatalogTest(t testing.TB) (*librarylib.Service, *config.Manager, *cache.DB) {
	t.Helper()
	libraryRoot := filepath.Join(t.TempDir(), "library")
	if _, err := librarylib.CreateRoot(libraryRoot); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	libraryID := "local-lib"
	if err := cfg.Update(func(c *config.AppConfig) {
		c.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: libraryID, RootPath: libraryRoot}}
		c.ActiveLibraryID = &libraryID
	}); err != nil {
		t.Fatal(err)
	}
	libSvc, err := librarylib.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = libSvc.Close() })
	if err := libSvc.OpenActive(); err != nil {
		t.Fatal(err)
	}
	db, _, err := libSvc.ActiveLibraryDatabase()
	if err != nil {
		t.Fatal(err)
	}
	return libSvc, cfg, db
}

func TestImportPlaylistBoundedParallelFetchAndBatchedCommit(t *testing.T) {
	runDir := t.TempDir()
	tmpDir := filepath.Join(runDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)

	const trackCount = 20
	wavs := make([][]byte, trackCount)
	expectedHashes := make([]string, trackCount)
	for i := 0; i < trackCount; i++ {
		wavs[i] = makeTestWAVBytes(i + 1)
		expectedHashes[i] = hashBytes(wavs[i])
	}
	coverPNG := makeTestPNGBytes()

	var (
		activeDownloads atomic.Int32
		peakDownloads   atomic.Int32
		artOverlap      atomic.Int32
		lyricsOverlap   atomic.Int32
		activeAudio     atomic.Int32
	)
	recordPeak := func(cur int32) {
		for {
			prev := peakDownloads.Load()
			if cur <= prev || peakDownloads.CompareAndSwap(prev, cur) {
				return
			}
		}
	}

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/audio/"):
			idxStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/audio/"), ".wav")
			idx, err := strconv.Atoi(idxStr)
			if err != nil || idx < 0 || idx >= trackCount {
				http.NotFound(w, r)
				return
			}
			cur := activeDownloads.Add(1)
			activeAudio.Add(1)
			recordPeak(cur)
			// Vary latency so earlier tracks finish slower than later tracks,
			// testing out-of-order fetch completion with ordered playlist commit.
			delay := 20 * time.Millisecond
			if idx%4 == 0 {
				delay = 45 * time.Millisecond
			}
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				activeAudio.Add(-1)
				activeDownloads.Add(-1)
				return
			}
			activeAudio.Add(-1)
			activeDownloads.Add(-1)
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wavs[idx])
		case strings.HasPrefix(r.URL.Path, "/cover/"):
			if activeAudio.Load() > 0 {
				artOverlap.Add(1)
			}
			select {
			case <-time.After(20 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(coverPNG)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mediaServer.Close()

	tracks := make([]map[string]any, trackCount)
	for i := 0; i < trackCount; i++ {
		tracks[i] = map[string]any{
			"id":          fmt.Sprintf("t-%02d", i),
			"title":       fmt.Sprintf("Track %02d", i),
			"artists":     []string{fmt.Sprintf("Artist %02d", i)},
			"album":       "Parallel Album",
			"duration_ms": 1000,
			"artwork":     map[string]any{"url": fmt.Sprintf("%s/cover/%d.png", mediaServer.URL, i)},
		}
	}

	source := &concurrentFakeSource{handlers: map[string]func(context.Context, any) (any, error){
		"playlist.tracks": func(ctx context.Context, params any) (any, error) {
			return map[string]any{
				"playlist":    map[string]any{"id": "p-parallel", "name": "Parallel Playlist", "track_count": trackCount},
				"items":       tracks,
				"next_cursor": nil,
			}, nil
		},
		"tracks.get": func(ctx context.Context, params any) (any, error) {
			return map[string]any{"items": tracks, "missing_ids": []string{}}, nil
		},
		"media.resolve": func(ctx context.Context, params any) (any, error) {
			select {
			case <-time.After(15 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			m, _ := params.(map[string]any)
			id, _ := m["track_id"].(string)
			idx, _ := strconv.Atoi(strings.TrimPrefix(id, "t-"))
			return map[string]any{
				"kind": "media",
				"media": map[string]any{
					"url":            fmt.Sprintf("%s/audio/%d.wav", mediaServer.URL, idx),
					"headers":        map[string]string{},
					"file_extension": "wav",
				},
			}, nil
		},
		"lyrics.get": func(ctx context.Context, params any) (any, error) {
			if activeAudio.Load() > 0 {
				lyricsOverlap.Add(1)
			}
			select {
			case <-time.After(20 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			m, _ := params.(map[string]any)
			id, _ := m["track_id"].(string)
			return map[string]any{
				"lyrics": map[string]any{
					"format": "lrc",
					"text":   fmt.Sprintf("[00:01.00]Lyrics for %s\n[00:05.00]Second line", id),
				},
			}, nil
		},
	}}

	libSvc, cfg, db := newRealLibraryForCatalogTest(t)
	tracker := &trackingImportLibrary{Service: libSvc}

	var (
		libraryUpdateCalls  atomic.Int32
		libraryChangedCalls atomic.Int32
		dbMutationCalls     atomic.Int32
	)
	libSvc.SetUpdateHook(func(string) {
		libraryUpdateCalls.Add(1)
	})
	db.SetMutationHook(func() {
		dbMutationCalls.Add(1)
	})

	service, err := New(Options{
		DataRoot:          t.TempDir(),
		Source:            source,
		Host:              fakeHost{sources: []model.StreamingSource{{SourceID: "fixture", Enabled: true, State: model.SourceReady}}},
		Library:           tracker,
		Config:            cfg,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	service.SetHooks(Hooks{
		LibraryChanged: func(string) {
			libraryChangedCalls.Add(1)
		},
	})

	start := time.Now()
	progress, err := service.ImportPlaylist(context.Background(), "fixture", "p-parallel")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ImportPlaylist failed: %v", err)
	}
	if progress.Status != model.StreamingImportCompleted {
		t.Fatalf("status = %v, want completed", progress.Status)
	}
	if len(progress.ImportedSongIDs) != trackCount {
		t.Fatalf("imported count = %d, want %d", len(progress.ImportedSongIDs), trackCount)
	}
	if progress.PlaylistID == nil {
		t.Fatal("missing PlaylistID")
	}

	// Regression check: concurrent fetching must be active and bounded by importFetchWorkers.
	if peak := peakDownloads.Load(); peak <= 1 {
		t.Fatalf("expected concurrent track downloads > 1, got peak=%d (reverted to serial fetch?)", peak)
	} else if peak > importFetchWorkers {
		t.Fatalf("peak concurrent downloads = %d, exceeded cap %d", peak, importFetchWorkers)
	}
	// Serial lower bound is 20 * (15ms resolve + ~26ms audio + 20ms cover + 20ms lyrics) ~= 1.6s.
	// Parallel with 4 workers + concurrent metadata should finish well under 1.0s.
	if elapsed > 1100*time.Millisecond {
		t.Fatalf("20-track parallel import took %v, expected materially faster than serial (~1.6s)", elapsed)
	}
	if artOverlap.Load() == 0 || lyricsOverlap.Load() == 0 {
		t.Fatalf("expected cover art and lyrics fetches to overlap with audio download (artOverlap=%d, lyricsOverlap=%d)", artOverlap.Load(), lyricsOverlap.Load())
	}

	// Regression check: ImportSongs must be batched, not per-track, and must suppress premature update hooks.
	expectedBatches := (trackCount + importCommitBatchSize - 1) / importCommitBatchSize
	tracker.mu.Lock()
	batchSizes := append([]int(nil), tracker.batchSizes...)
	suppressFlags := append([]bool(nil), tracker.suppressFlags...)
	tracker.mu.Unlock()
	if len(batchSizes) != expectedBatches {
		t.Fatalf("ImportSongs called %d times (%v), want %d batched calls", len(batchSizes), batchSizes, expectedBatches)
	}
	for i, suppressed := range suppressFlags {
		if !suppressed {
			t.Fatalf("ImportSongs batch %d did not set SuppressUpdateHook=true", i)
		}
	}
	if got := libraryUpdateCalls.Load(); got != 0 {
		t.Fatalf("expected suppressed library update hook calls = 0 during catalog import, got %d", got)
	}
	if got := libraryChangedCalls.Load(); got != int32(expectedBatches) {
		t.Fatalf("LibraryChanged fired %d times, want %d (once per commit batch)", got, expectedBatches)
	}
	// Each batch fires 1 mutation from BatchImportSongs + 1 mutation from catalog tx = 2 per batch.
	if got := dbMutationCalls.Load(); got > int32(expectedBatches*2) {
		t.Fatalf("SQLite mutations fired %d times, want <= %d (2 per batch)", got, expectedBatches*2)
	}

	// Verify exact remote playlist ordering, metadata, artwork derivatives, and timed lyrics.
	rows, err := db.Query(`SELECT song_hash FROM playlist_songs WHERE playlist_id=? ORDER BY sort_order ASC`, *progress.PlaylistID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var playlistOrder []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		playlistOrder = append(playlistOrder, h)
	}
	if len(playlistOrder) != trackCount {
		t.Fatalf("playlist_songs rows = %d, want %d", len(playlistOrder), trackCount)
	}
	for i := 0; i < trackCount; i++ {
		if playlistOrder[i] != expectedHashes[i] {
			t.Fatalf("playlist_songs[%d] = %s, want %s (remote order broken)", i, playlistOrder[i], expectedHashes[i])
		}
		if progress.ImportedSongIDs[i] != expectedHashes[i] {
			t.Fatalf("ImportedSongIDs[%d] = %s, want %s", i, progress.ImportedSongIDs[i], expectedHashes[i])
		}
		var title, artist, album, thumb, preview string
		if err := db.QueryRow(`SELECT COALESCE(title,''),COALESCE(artist,''),COALESCE(album,''),COALESCE(artwork_thumb_path,''),COALESCE(artwork_preview_path,'') FROM songs WHERE hash=?`, expectedHashes[i]).Scan(&title, &artist, &album, &thumb, &preview); err != nil {
			t.Fatalf("query song %d: %v", i, err)
		}
		if title == "" || artist != fmt.Sprintf("Artist %02d", i) || album != "Parallel Album" {
			t.Fatalf("song %d metadata = (%q, %q, %q)", i, title, artist, album)
		}
		if thumb == "" || preview == "" {
			t.Fatalf("song %d missing artwork derivatives (%q, %q)", i, thumb, preview)
		}
		var lrc string
		if err := db.QueryRow(`SELECT lrc FROM lyrics WHERE song_hash=?`, expectedHashes[i]).Scan(&lrc); err != nil || !strings.Contains(lrc, fmt.Sprintf("Lyrics for t-%02d", i)) {
			t.Fatalf("song %d missing timed lyrics: %q err=%v", i, lrc, err)
		}
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected temp dir to be empty after import, found %d files", len(entries))
	}
}

func TestImportPlaylistConflictPausesCommitsPriorBatchAndResumes(t *testing.T) {
	runDir := t.TempDir()
	tmpDir := filepath.Join(runDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)

	const trackCount = 10
	const conflictIdx = 3
	wavs := make([][]byte, trackCount)
	expectedHashes := make([]string, trackCount)
	for i := 0; i < trackCount; i++ {
		wavs[i] = makeTestWAVBytes(100 + i)
		expectedHashes[i] = hashBytes(wavs[i])
	}
	oldConflictWAV := makeTestWAVBytes(999)
	oldConflictHash := hashBytes(oldConflictWAV)

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		idxStr := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/audio/"), ".wav")
		idx, err := strconv.Atoi(idxStr)
		if err != nil || idx < 0 || idx >= trackCount {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(wavs[idx])
	}))
	defer mediaServer.Close()

	tracks := make([]map[string]any, trackCount)
	for i := 0; i < trackCount; i++ {
		tracks[i] = map[string]any{
			"id":          fmt.Sprintf("c-%02d", i),
			"title":       fmt.Sprintf("Conflict Track %02d", i),
			"artists":     []string{"Artist"},
			"duration_ms": 1000,
		}
	}

	source := &concurrentFakeSource{handlers: map[string]func(context.Context, any) (any, error){
		"playlist.tracks": func(ctx context.Context, params any) (any, error) {
			return map[string]any{
				"playlist":    map[string]any{"id": "p-conflict", "name": "Conflict Playlist", "track_count": trackCount},
				"items":       tracks,
				"next_cursor": nil,
			}, nil
		},
		"tracks.get": func(ctx context.Context, params any) (any, error) {
			return map[string]any{"items": tracks, "missing_ids": []string{}}, nil
		},
		"media.resolve": func(ctx context.Context, params any) (any, error) {
			m, _ := params.(map[string]any)
			id, _ := m["track_id"].(string)
			idx, _ := strconv.Atoi(strings.TrimPrefix(id, "c-"))
			return map[string]any{
				"kind": "media",
				"media": map[string]any{
					"url":            fmt.Sprintf("%s/audio/%d.wav", mediaServer.URL, idx),
					"headers":        map[string]string{},
					"file_extension": "wav",
				},
			}, nil
		},
		"lyrics.get": func(ctx context.Context, params any) (any, error) {
			return map[string]any{"lyrics": nil}, nil
		},
	}}

	libSvc, cfg, db := newRealLibraryForCatalogTest(t)
	// Seed existing song and identity for conflictIdx with a different audio hash.
	oldPath := filepath.Join(t.TempDir(), "old.wav")
	if err := os.WriteFile(oldPath, oldConflictWAV, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := libSvc.ImportSongs(context.Background(), []string{oldPath}, model.ImportSongsOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO streaming_track_identities(source,remote_track_id,song_hash) VALUES('fixture',?,?)`, fmt.Sprintf("c-%02d", conflictIdx), oldConflictHash); err != nil {
		t.Fatal(err)
	}

	service, err := New(Options{
		DataRoot:          t.TempDir(),
		Source:            source,
		Host:              fakeHost{sources: []model.StreamingSource{{SourceID: "fixture", Enabled: true, State: model.SourceReady}}},
		Library:           libSvc,
		Config:            cfg,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	progress, err := service.ImportPlaylist(context.Background(), "fixture", "p-conflict")
	if err != nil {
		t.Fatalf("ImportPlaylist failed: %v", err)
	}
	if progress.Status != model.StreamingImportAwaitingDecision || progress.Conflict == nil {
		t.Fatalf("expected awaiting decision at conflict, got %+v", progress)
	}
	if progress.Conflict.RemoteTrackID != fmt.Sprintf("c-%02d", conflictIdx) {
		t.Fatalf("conflict track = %q, want c-%02d", progress.Conflict.RemoteTrackID, conflictIdx)
	}
	// Tracks 0..conflictIdx-1 must already be committed before pausing!
	if len(progress.ImportedSongIDs) != conflictIdx {
		t.Fatalf("imported before pause = %d, want %d", len(progress.ImportedSongIDs), conflictIdx)
	}
	var committedMembers int
	if err := db.QueryRow(`SELECT COUNT(1) FROM playlist_songs WHERE playlist_id=?`, *progress.PlaylistID).Scan(&committedMembers); err != nil || committedMembers != conflictIdx {
		t.Fatalf("playlist_songs before pause = %d, want %d (err=%v)", committedMembers, conflictIdx, err)
	}
	// Only the single paused conflict track's temp file should remain in tmpDir.
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly 1 temp file (the paused track) during conflict pause, found %d", len(entries))
	}

	status, err := service.CurrentImportStatus(context.Background())
	if err != nil || status == nil {
		t.Fatalf("CurrentImportStatus: %v %+v", err, status)
	}
	resumed, err := service.ResolveImportConflict(context.Background(), "fixture", status.JobID, true)
	if err != nil {
		t.Fatalf("ResolveImportConflict failed: %v", err)
	}
	if resumed.Status != model.StreamingImportCompleted || len(resumed.ImportedSongIDs) != trackCount {
		t.Fatalf("resumed progress = %+v, want %d imported", resumed, trackCount)
	}

	// Verify exact playlist order 0..9 with replaced track at conflictIdx.
	rows, err := db.Query(`SELECT song_hash FROM playlist_songs WHERE playlist_id=? ORDER BY sort_order ASC`, *resumed.PlaylistID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var gotOrder []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		gotOrder = append(gotOrder, h)
	}
	if len(gotOrder) != trackCount {
		t.Fatalf("playlist rows after resume = %d, want %d", len(gotOrder), trackCount)
	}
	for i := 0; i < trackCount; i++ {
		if gotOrder[i] != expectedHashes[i] {
			t.Fatalf("playlist_songs[%d] = %s, want %s", i, gotOrder[i], expectedHashes[i])
		}
	}

	entries, err = os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected temp dir to be clean after resume, found %d files", len(entries))
	}
}

func TestCancelImportCancelsAllConcurrentDownloadsAndCleansTempFiles(t *testing.T) {
	runDir := t.TempDir()
	tmpDir := filepath.Join(runDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)

	const trackCount = 8
	var (
		startedCount   atomic.Int32
		cancelledCount atomic.Int32
		allStarted     = make(chan struct{})
		allStartedOnce sync.Once
	)

	mediaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4096")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial-data"))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		if startedCount.Add(1) >= importFetchWorkers {
			allStartedOnce.Do(func() { close(allStarted) })
		}
		<-r.Context().Done()
		cancelledCount.Add(1)
	}))
	defer mediaServer.Close()

	tracks := make([]map[string]any, trackCount)
	for i := 0; i < trackCount; i++ {
		tracks[i] = map[string]any{
			"id":          fmt.Sprintf("s-%02d", i),
			"title":       fmt.Sprintf("Stall Track %02d", i),
			"artists":     []string{"Artist"},
			"duration_ms": 1000,
		}
	}

	source := &concurrentFakeSource{handlers: map[string]func(context.Context, any) (any, error){
		"playlist.tracks": func(ctx context.Context, params any) (any, error) {
			return map[string]any{
				"playlist":    map[string]any{"id": "p-cancel", "name": "Cancel Playlist", "track_count": trackCount},
				"items":       tracks,
				"next_cursor": nil,
			}, nil
		},
		"tracks.get": func(ctx context.Context, params any) (any, error) {
			return map[string]any{"items": tracks, "missing_ids": []string{}}, nil
		},
		"media.resolve": func(ctx context.Context, params any) (any, error) {
			m, _ := params.(map[string]any)
			id, _ := m["track_id"].(string)
			return map[string]any{
				"kind": "media",
				"media": map[string]any{
					"url":            fmt.Sprintf("%s/audio/%s.wav", mediaServer.URL, id),
					"headers":        map[string]string{},
					"file_extension": "wav",
				},
			}, nil
		},
		"lyrics.get": func(ctx context.Context, params any) (any, error) {
			return map[string]any{"lyrics": nil}, nil
		},
	}}

	libSvc, cfg, _ := newRealLibraryForCatalogTest(t)
	service, err := New(Options{
		DataRoot:          t.TempDir(),
		Source:            source,
		Host:              fakeHost{sources: []model.StreamingSource{{SourceID: "fixture", Enabled: true, State: model.SourceReady}}},
		Library:           libSvc,
		Config:            cfg,
		AllowLoopbackHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	type importRes struct {
		progress model.StreamingImportProgress
		err      error
	}
	done := make(chan importRes, 1)
	go func() {
		p, err := service.ImportPlaylist(context.Background(), "fixture", "p-cancel")
		done <- importRes{progress: p, err: err}
	}()

	select {
	case <-allStarted:
	case <-time.After(3 * time.Second):
		t.Fatalf("expected %d concurrent downloads to start, only %d started", importFetchWorkers, startedCount.Load())
	}

	status, err := service.CurrentImportStatus(context.Background())
	if err != nil || status == nil {
		t.Fatalf("CurrentImportStatus: %v %+v", err, status)
	}
	if err := service.CancelImport(context.Background(), "fixture", status.JobID); err != nil {
		t.Fatalf("CancelImport failed: %v", err)
	}

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("ImportPlaylist returned error on cancel: %v", res.err)
		}
		if res.progress.Status != model.StreamingImportCompleted {
			t.Fatalf("status after cancel = %v, want completed", res.progress.Status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ImportPlaylist did not return promptly after CancelImport")
	}

	deadline := time.Now().Add(2 * time.Second)
	for cancelledCount.Load() < importFetchWorkers && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := cancelledCount.Load(); got < importFetchWorkers {
		t.Fatalf("only %d/%d concurrent downloads observed cancellation", got, importFetchWorkers)
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected temp dir to be empty after cancellation, found %d files", len(entries))
	}
}
