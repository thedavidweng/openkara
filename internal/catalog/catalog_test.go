package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

type fakeSource struct {
	handlers map[string]func(any) (any, error)
	calls    []string
}

func (f *fakeSource) CallSource(ctx context.Context, sourceID, method string, params any, out any) error {
	f.calls = append(f.calls, method)
	handler := f.handlers[method]
	if handler == nil {
		return errors.New("unexpected method " + method)
	}
	result, err := handler(params)
	if err != nil {
		return err
	}
	data, _ := json.Marshal(result)
	return json.Unmarshal(data, out)
}

type fakeHost struct{ sources []model.StreamingSource }

func (f fakeHost) ListSources(ctx context.Context) ([]model.StreamingSource, error) {
	return f.sources, nil
}

type fakeLibrary struct {
	songs         []model.Song
	importedPaths []string
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (f *fakeLibrary) ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error) {
	var out model.ImportSongsResult
	for _, path := range paths {
		f.importedPaths = append(f.importedPaths, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return out, err
		}
		hash := hashBytes(data)
		found := false
		for _, song := range f.songs {
			if song.Hash == hash {
				found = true
			}
		}
		if !found {
			title := "Imported"
			f.songs = append(f.songs, model.Song{Hash: hash, Title: &title, DurationMS: 1000})
		}
		out.Imported = append(out.Imported, model.Song{Hash: hash})
		out.ImportedPaths = append(out.ImportedPaths, path)
	}
	return out, nil
}

func (f *fakeLibrary) ListSongs(ctx context.Context) ([]model.Song, error) { return f.songs, nil }

func catalogFixture(t *testing.T, media http.Handler) (*Service, *fakeSource, *fakeLibrary, *httptest.Server) {
	t.Helper()
	mediaServer := httptest.NewServer(media)
	source := &fakeSource{handlers: map[string]func(any) (any, error){}}
	artwork := map[string]any{"url": mediaServer.URL + "/cover.png", "headers": map[string]string{"x-test": "yes"}}
	tracks := []map[string]any{
		{"id": "1", "title": "Song One", "artists": []string{"Artist"}, "album": "Album", "duration_ms": 1000, "artwork": artwork, "isrc": "us-rc1-2345678"},
		{"id": "2", "title": "Song Two", "artists": []string{"Artist"}, "duration_ms": 1000, "refusal": map[string]any{"reason": "trial_clip"}},
	}
	source.handlers["liked_tracks"] = func(params any) (any, error) {
		return map[string]any{"items": tracks[:1], "next_cursor": "next"}, nil
	}
	source.handlers["search"] = func(params any) (any, error) {
		return map[string]any{"items": tracks, "next_cursor": nil}, nil
	}
	source.handlers["playlists"] = func(params any) (any, error) {
		return map[string]any{"items": []map[string]any{{"id": "p1", "name": "Playlist", "track_count": 2, "artwork": artwork}}, "next_cursor": nil}, nil
	}
	source.handlers["playlist.tracks"] = func(params any) (any, error) {
		return map[string]any{"playlist": map[string]any{"id": "p1", "name": "Playlist", "track_count": 2, "artwork": artwork}, "items": tracks, "next_cursor": nil}, nil
	}
	source.handlers["tracks.get"] = func(params any) (any, error) {
		return map[string]any{"items": tracks, "missing_ids": []string{}}, nil
	}
	source.handlers["media.resolve"] = func(params any) (any, error) {
		body, _ := json.Marshal(params)
		if strings.Contains(string(body), `"track_id":"2"`) {
			return map[string]any{"kind": "refusal", "refusal": map[string]any{"reason": "trial_clip"}}, nil
		}
		return map[string]any{"kind": "media", "media": map[string]any{"url": mediaServer.URL + "/media.bin", "headers": map[string]string{}, "file_extension": "bin"}}, nil
	}
	library := &fakeLibrary{}
	service, err := New(Options{DataRoot: t.TempDir(), Source: source, Host: fakeHost{sources: []model.StreamingSource{{SourceID: "fixture", Enabled: true, State: model.SourceReady}}}, Library: library, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	service.artwork.allowLoopback = true
	return service, source, library, mediaServer
}

func mediaHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media.bin":
			w.Write([]byte("media-data"))
		case "/cover.png":
			w.Header().Set("content-type", "image/png")
			w.Write([]byte("png-data"))
		default:
			http.NotFound(w, r)
		}
	})
}

func TestBrowseSearchPlaylistsAndArtwork(t *testing.T) {
	service, source, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	ctx := context.Background()
	listing, err := service.Browse(ctx, "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Tracks) != 1 || *listing.NextCursor != "next" || listing.Tracks[0].CoverURL == nil || !strings.HasPrefix(*listing.Tracks[0].CoverURL, ArtworkScheme+"://") {
		t.Fatalf("bad listing %+v", listing)
	}
	if listing.Tracks[0].ISRC == nil || *listing.Tracks[0].ISRC != "USRC12345678" {
		t.Fatalf("bad isrc %+v", listing.Tracks[0].ISRC)
	}
	bytes, mime, err := service.artwork.Load(ctx, *listing.Tracks[0].CoverURL)
	if err != nil || string(bytes) != "png-data" || mime != "image/png" {
		t.Fatalf("bad artwork %q %s %v", bytes, mime, err)
	}
	search, err := service.Search(ctx, "fixture", "song", nil)
	if err != nil || len(search.Tracks) != 2 || search.Tracks[1].Refusal == nil {
		t.Fatalf("bad search %+v err=%v", search, err)
	}
	playlists, err := service.ListPlaylists(ctx, "fixture", nil)
	if err != nil || len(playlists.Items) != 1 || playlists.Items[0].RemoteID != "p1" {
		t.Fatalf("bad playlists %+v err=%v", playlists, err)
	}
	detail, err := service.Playlist(ctx, "fixture", "p1", nil)
	if err != nil || len(detail.Tracks) != 2 || detail.Name != "Playlist" {
		t.Fatalf("bad detail %+v err=%v", detail, err)
	}
	if len(source.calls) < 4 {
		t.Fatal("plugin methods not called")
	}
}

func TestPlaylistPreservesSection(t *testing.T) {
	service, source, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	ctx := context.Background()

	for _, section := range []string{"personal", "charts", ""} {
		source.handlers["playlist.tracks"] = func(params any) (any, error) {
			playlist := map[string]any{"id": "p1", "name": "Playlist"}
			if section != "" {
				playlist["section"] = section
			}
			return map[string]any{"playlist": playlist, "items": []map[string]any{}, "next_cursor": nil}, nil
		}
		detail, err := service.Playlist(ctx, "fixture", "p1", nil)
		if err != nil {
			t.Fatalf("section %q: unexpected err: %v", section, err)
		}
		if detail.Section != section {
			t.Fatalf("section %q: got %q, want %q", section, detail.Section, section)
		}
	}
}

func TestImportSuccessAndRefusal(t *testing.T) {
	service, _, library, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	ctx := context.Background()
	progress, err := service.ImportTracks(ctx, "fixture", []string{"1", "2"})
	if err != nil {
		t.Fatal(err)
	}
	if progress.Status != model.StreamingImportCompleted || len(progress.ImportedSongIDs) != 1 || len(progress.Failed) != 1 {
		t.Fatalf("bad progress %+v", progress)
	}
	if progress.Failed[0].Reason != model.StreamingImportFailureRefusal || progress.Failed[0].Refusal.Reason != model.ImportRefusalTrialClip {
		t.Fatalf("bad failure %+v", progress.Failed[0])
	}
	if len(library.songs) != 1 || library.songs[0].Hash != hashBytes([]byte("media-data")) {
		t.Fatalf("bad library %+v", library.songs)
	}
	job, err := service.CurrentImportStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if job == nil || job.Completed != 2 || job.Total != 2 || job.Phase != "completed" || len(job.Tracks) != 2 {
		t.Fatalf("bad job %+v", job)
	}
}

func TestCancelImportUnblocksStalledDownload(t *testing.T) {
	started := make(chan struct{})
	media := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media.bin":
			w.Header().Set("Content-Length", "1024")
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			close(started)
			<-r.Context().Done()
		case "/cover.png":
			w.Header().Set("content-type", "image/png")
			_, _ = w.Write([]byte("png-data"))
		default:
			http.NotFound(w, r)
		}
	})
	service, _, _, mediaServer := catalogFixture(t, media)
	defer mediaServer.Close()

	type importResult struct {
		progress model.StreamingImportProgress
		err      error
	}
	finished := make(chan importResult, 1)
	go func() {
		progress, err := service.ImportTracks(context.Background(), "fixture", []string{"1"})
		finished <- importResult{progress: progress, err: err}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled download did not start")
	}
	var jobID string
	service.mu.Lock()
	for id, job := range service.jobs {
		if job.phase == "running" {
			jobID = id
		}
	}
	service.mu.Unlock()
	if jobID == "" {
		t.Fatal("running import job not found")
	}
	if err := service.CancelImport(context.Background(), "fixture", jobID); err != nil {
		t.Fatal(err)
	}

	select {
	case result := <-finished:
		if result.err != nil {
			t.Fatalf("ImportTracks returned error after cancellation: %v", result.err)
		}
		if result.progress.Status != model.StreamingImportCompleted {
			t.Fatalf("import status after cancellation = %v", result.progress.Status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stalled download remained active after CancelImport")
	}
	job, err := service.CurrentImportStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if job == nil || len(job.Tracks) != 1 || job.Tracks[0].State.Reason == nil || *job.Tracks[0].State.Reason != model.StreamingImportFailureCancelled {
		t.Fatalf("cancelled track state %#v", job)
	}
}

func TestImportConflictDecision(t *testing.T) {
	service, _, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	ctx := context.Background()
	progress, err := service.ImportTracks(ctx, "fixture", []string{"1"})
	if err != nil || progress.Status != model.StreamingImportCompleted {
		t.Fatalf("first import %+v err=%v", progress, err)
	}
	service.mu.Lock()
	identity := service.identities[key("fixture", "1")]
	identity.SHA256 = "different"
	service.identities[key("fixture", "1")] = identity
	service.mu.Unlock()
	progress, err = service.ImportTracks(ctx, "fixture", []string{"1"})
	if err != nil {
		t.Fatal(err)
	}
	if progress.Status != model.StreamingImportAwaitingDecision || progress.Conflict == nil {
		t.Fatalf("expected conflict %+v", progress)
	}
	var jobID string
	service.mu.Lock()
	for id, job := range service.jobs {
		if job.phase == "awaiting_decision" {
			jobID = id
		}
	}
	service.mu.Unlock()
	if jobID == "" {
		t.Fatal("awaiting import job not found")
	}
	keep, err := service.ResolveImportConflict(ctx, "fixture", jobID, false)
	if err != nil {
		t.Fatal(err)
	}
	if keep.Status != model.StreamingImportCompleted || len(keep.ImportedSongIDs) != 1 {
		t.Fatalf("bad decision progress %+v", keep)
	}
}

func TestPreviewResolvesStreamMetadata(t *testing.T) {
	service, source, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	purposes := make(chan string, 2)
	source.handlers["media.resolve"] = func(params any) (any, error) {
		if values, ok := params.(map[string]any); ok {
			if purpose, ok := values["purpose"].(string); ok {
				purposes <- purpose
			}
		}
		return map[string]any{"kind": "media", "media": map[string]any{
			"url": mediaServer.URL + "/media.bin", "headers": map[string]string{"Authorization": "Bearer token"},
			"expires_at": "2030-01-02T03:04:05Z", "file_extension": "bin", "duration_ms": 1234,
		}}, nil
	}
	ctx := context.Background()
	if _, err := service.Browse(ctx, "fixture", nil); err != nil {
		t.Fatal(err)
	}
	preview, err := service.Preview(ctx, "fixture", "1")
	if err != nil {
		t.Fatal(err)
	}
	if got := <-purposes; got != "preview" {
		t.Fatalf("media.resolve purpose = %q", got)
	}
	if preview.SourceID != "fixture" || preview.RemoteTrackID != "1" || preview.Title != "Song One" || preview.Artist != "Artist" || preview.Album != "Album" {
		t.Fatalf("bad preview metadata %+v", preview)
	}
	if preview.StreamURL != mediaServer.URL+"/media.bin" || preview.Headers["Authorization"] != "Bearer token" || preview.DurationMs != 1234 || preview.ExpiresAtMs == 0 {
		t.Fatalf("bad preview stream %+v", preview)
	}
	if preview.ArtworkURL == "" {
		t.Fatalf("preview artwork missing %+v", preview)
	}
}

func multitrackResolution(url string) map[string]any {
	return map[string]any{
		"kind":      "multitrack",
		"container": map[string]any{"format": "kit_mux_v1", "url": url, "headers": map[string]string{}, "expires_at": nil, "size_bytes": 1000, "duration_ms": 2000},
		"stems": []map[string]any{
			{"id": "accompaniment", "entry_id": 2, "role": "accompaniment", "label": nil, "file_extension": "wav", "content_type": "audio/wav", "size_bytes": 500},
			{"id": "lead_vocal_0", "entry_id": 3, "role": "lead_vocal", "label": "Singer 1", "file_extension": "wav", "content_type": "audio/wav", "size_bytes": 400},
		},
	}
}

func TestPreviewAcceptsValidMultitrackResolution(t *testing.T) {
	service, source, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	source.handlers["media.resolve"] = func(params any) (any, error) {
		return multitrackResolution(mediaServer.URL + "/song.mux"), nil
	}
	preview, err := service.Preview(context.Background(), "fixture", "1")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Multitrack == nil || len(preview.Multitrack.Stems) != 2 || preview.Multitrack.Stems[1].Role != model.PreviewStemRoleLeadVocal || preview.Multitrack.Stems[1].Label == nil || *preview.Multitrack.Stems[1].Label != "Singer 1" {
		t.Fatalf("multitrack preview did not survive validation: %+v", preview.Multitrack)
	}
}

func TestPreviewRejectsInvalidMultitrackResolution(t *testing.T) {
	service, source, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	source.handlers["media.resolve"] = func(params any) (any, error) {
		resolution := multitrackResolution(mediaServer.URL + "/song.mux")
		resolution["stems"].([]map[string]any)[0]["role"] = "backing_vocal"
		return resolution, nil
	}
	if _, err := service.Preview(context.Background(), "fixture", "1"); err == nil || !strings.Contains(err.Error(), "invalid multitrack") {
		t.Fatalf("expected invalid multitrack error, got %v", err)
	}
}

func TestImportRejectsMultitrackResolution(t *testing.T) {
	service, source, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	source.handlers["media.resolve"] = func(params any) (any, error) {
		return multitrackResolution(mediaServer.URL + "/song.mux"), nil
	}
	if _, err := service.ImportTracks(context.Background(), "fixture", []string{"1"}); err == nil || !strings.Contains(err.Error(), "only for preview") {
		t.Fatalf("expected preview-only multitrack error, got %v", err)
	}
}

func TestSanitizeDownloadExtension(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "mp3", want: "mp3"},
		{in: ".FLAC", want: "flac"},
		{in: ".m4a", want: "m4a"},
		{in: "opus", want: "opus"},
		{in: "", want: "bin"},
		{in: ".", want: "bin"},
		{in: "..", want: "bin"},
		{in: "..mp3", want: "bin"},
		{in: "/../../outside-canary.txt", want: "bin"},
		{in: "../evil", want: "bin"},
		{in: `mp3\..\..\evil`, want: "bin"},
		{in: "a.b", want: "bin"},
		{in: "123456789", want: "bin"},
		{in: "mp3 ", want: "bin"},
	}
	for _, tc := range cases {
		if got := sanitizeDownloadExtension(tc.in); got != tc.want {
			t.Errorf("sanitizeDownloadExtension(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestImportMediaPathTraversalPrevented(t *testing.T) {
	runDir := t.TempDir()
	tmpDir := filepath.Join(runDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)

	canaryPath := filepath.Join(runDir, "outside-canary.txt")
	const canaryContent = "original-canary-content"
	if err := os.WriteFile(canaryPath, []byte(canaryContent), 0o600); err != nil {
		t.Fatal(err)
	}

	service, source, library, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()

	const traversalTrackID = "../../outside-id"
	source.handlers["tracks.get"] = func(params any) (any, error) {
		return map[string]any{
			"items": []map[string]any{
				{"id": "1", "title": "Song One", "artists": []string{"Artist"}, "duration_ms": 1000},
				{"id": traversalTrackID, "title": "Traversal Track", "artists": []string{"Artist"}, "duration_ms": 1000},
			},
			"missing_ids": []string{},
		}, nil
	}
	source.handlers["media.resolve"] = func(params any) (any, error) {
		body, _ := json.Marshal(params)
		if strings.Contains(string(body), traversalTrackID) {
			return map[string]any{
				"kind": "media",
				"media": map[string]any{
					"url":            mediaServer.URL + "/media.bin",
					"headers":        map[string]string{},
					"file_extension": ".FLAC",
				},
			}, nil
		}
		return map[string]any{
			"kind": "media",
			"media": map[string]any{
				"url":            mediaServer.URL + "/media.bin",
				"headers":        map[string]string{},
				"file_extension": "/../../outside-canary.txt",
			},
		}, nil
	}

	ctx := context.Background()
	progress, err := service.ImportTracks(ctx, "fixture", []string{"1"})
	if err != nil {
		t.Fatal(err)
	}
	if progress.Status != model.StreamingImportCompleted || len(progress.ImportedSongIDs) != 1 {
		t.Fatalf("unexpected import progress for traversal extension: %+v", progress)
	}
	if len(library.importedPaths) != 1 {
		t.Fatalf("expected 1 imported path, got %v", library.importedPaths)
	}
	gotExtPath := library.importedPaths[0]
	if filepath.Clean(filepath.Dir(gotExtPath)) != filepath.Clean(os.TempDir()) {
		t.Fatalf("downloaded file escaped TempDir: %q (TempDir=%q)", gotExtPath, os.TempDir())
	}
	if filepath.Ext(gotExtPath) != ".bin" {
		t.Fatalf("expected fallback .bin extension, got %q", gotExtPath)
	}
	data, err := os.ReadFile(canaryPath)
	if err != nil || string(data) != canaryContent {
		t.Fatalf("canary file outside TempDir was modified or deleted: data=%q err=%v", data, err)
	}

	// Second import with traversal in track.id (clear songs so it doesn't deduplicate before importFile).
	library.songs = nil
	progress, err = service.ImportTracks(ctx, "fixture", []string{traversalTrackID})
	if err != nil {
		t.Fatal(err)
	}
	if progress.Status != model.StreamingImportCompleted || len(progress.ImportedSongIDs) != 1 {
		t.Fatalf("unexpected import progress for traversal track id: %+v", progress)
	}
	if len(library.importedPaths) != 2 {
		t.Fatalf("expected 2 imported paths, got %v", library.importedPaths)
	}
	gotIDPath := library.importedPaths[1]
	if filepath.Clean(filepath.Dir(gotIDPath)) != filepath.Clean(os.TempDir()) {
		t.Fatalf("downloaded file escaped TempDir: %q (TempDir=%q)", gotIDPath, os.TempDir())
	}
	if filepath.Ext(gotIDPath) != ".flac" {
		t.Fatalf("expected normalized .flac extension, got %q", gotIDPath)
	}
	if strings.Contains(filepath.Base(gotIDPath), "outside-id") || strings.Contains(gotIDPath, "..") {
		t.Fatalf("track ID leaked into temp filename: %q", gotIDPath)
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected TempDir to be clean after imports, found %d entries", len(entries))
	}
}

func TestDownloadMediaCleansUpTempFileOnError(t *testing.T) {
	runDir := t.TempDir()
	tmpDir := filepath.Join(runDir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TMP", tmpDir)
	t.Setenv("TEMP", tmpDir)

	brokenMedia := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Hijack and abruptly close to trigger an unexpected EOF on the client read.
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	})
	service, _, _, mediaServer := catalogFixture(t, brokenMedia)
	defer mediaServer.Close()

	_, _, err := service.downloadMedia(
		context.Background(),
		&importJob{jobID: "job1", states: map[string]model.StreamingImportTrackState{}},
		model.StreamingTrack{RemoteTrackID: "1"},
		resolvedMedia{URL: mediaServer.URL + "/media.bin", FileExtension: "mp3"},
	)
	if err == nil {
		t.Fatal("expected download error on truncated response")
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected partial temp file to be cleaned up on error, found %d entries", len(entries))
	}
}

func TestCancelDuringSourceLookupCompletesImport(t *testing.T) {
	resolveStarted := make(chan struct{})
	releaseResolve := make(chan struct{})
	var once sync.Once
	service, source, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	source.handlers["media.resolve"] = func(params any) (any, error) {
		once.Do(func() { close(resolveStarted) })
		<-releaseResolve
		return nil, errors.New("cancelled")
	}

	type importResult struct {
		progress model.StreamingImportProgress
		err      error
	}
	finished := make(chan importResult, 1)
	go func() {
		progress, err := service.ImportTracks(context.Background(), "fixture", []string{"1"})
		finished <- importResult{progress: progress, err: err}
	}()
	select {
	case <-resolveStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("source lookup did not start")
	}
	var jobID string
	service.mu.Lock()
	for id := range service.jobs {
		jobID = id
	}
	service.mu.Unlock()
	if jobID == "" {
		t.Fatal("import job not found")
	}
	if err := service.CancelImport(context.Background(), "fixture", jobID); err != nil {
		t.Fatal(err)
	}
	close(releaseResolve)

	select {
	case result := <-finished:
		if result.err != nil {
			t.Fatalf("ImportTracks returned error after cancellation: %v", result.err)
		}
		if result.progress.Status != model.StreamingImportCompleted {
			t.Fatalf("import status after cancellation = %v", result.progress.Status)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled source lookup left import active")
	}
	job, err := service.CurrentImportStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if job == nil || job.Phase != "completed" || len(job.Tracks) != 1 || job.Tracks[0].State.Reason == nil || *job.Tracks[0].State.Reason != model.StreamingImportFailureCancelled {
		t.Fatalf("cancelled lookup job state %#v", job)
	}
}
