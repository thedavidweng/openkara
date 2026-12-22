package catalog

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	librarylib "github.com/thedavidweng/openkara/internal/library"
	"github.com/thedavidweng/openkara/internal/model"
)

func writeMediaGZip(t *testing.T, path string, audio, cdg []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	audioFile, err := zw.Create("song.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := audioFile.Write(audio); err != nil {
		t.Fatal(err)
	}
	cdgFile, err := zw.Create("song.cdg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cdgFile.Write(cdg); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Two freshly downloaded Media+G zips must stay attached to the tracks whose
// bytes produced them, no matter how the library orders a batch internally.
func TestBatchKeepsContainerSongsMatchedToTheirTracks(t *testing.T) {
	libSvc, cfg, db := newRealLibraryForCatalogTest(t)
	service, err := New(Options{DataRoot: t.TempDir(), Source: &fakeSource{handlers: map[string]func(any) (any, error){}}, Library: libSvc, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	dir := t.TempDir()
	cdg := []byte("review cdg")
	audioA := makeTestWAVBytes(401)
	audioZ := makeTestWAVBytes(402)
	// The batch is in remote playlist order (z first, then a). Like the real
	// importer, library.ExpandImportPaths sorts these paths before importing.
	zipA := writeMediaGZip(t, filepath.Join(dir, "a.zip"), audioA, cdg)
	zipZ := writeMediaGZip(t, filepath.Join(dir, "z.zip"), audioZ, cdg)
	pathA := filepath.Join(dir, "a.zip")
	pathZ := filepath.Join(dir, "z.zip")

	trackZ := model.StreamingTrack{SourceID: "fixture", RemoteTrackID: "track-z", Title: "Z", Artist: "Artist"}
	trackA := model.StreamingTrack{SourceID: "fixture", RemoteTrackID: "track-a", Title: "A", Artist: "Artist"}
	remotePlaylistID := "p-review"
	job := service.newJob("fixture", []model.StreamingTrack{trackZ, trackA}, &remotePlaylistID, "Review Playlist")
	err = service.commitBatch(context.Background(), job, []fetchedImportTrack{
		{track: trackZ, path: pathZ, sha256: hashBytes(zipZ)},
		{track: trackA, path: pathA, sha256: hashBytes(zipA)},
	})
	if err != nil {
		t.Fatal(err)
	}

	wantZ := librarylib.MediaGHash(audioZ, cdg)
	wantA := librarylib.MediaGHash(audioA, cdg)
	for remoteID, want := range map[string]string{"track-z": wantZ, "track-a": wantA} {
		var got string
		if err := db.QueryRow(`SELECT song_hash FROM streaming_track_identities WHERE source='fixture' AND remote_track_id=?`, remoteID).Scan(&got); err != nil {
			t.Fatalf("%s identity: %v", remoteID, err)
		}
		if got != want {
			t.Errorf("%s was stamped with song %s, want %s", remoteID, got, want)
		}
	}
	if job.playlistID == nil {
		t.Fatal("missing playlist")
	}
	rows, err := db.Query(`SELECT song_hash FROM playlist_songs WHERE playlist_id=? ORDER BY sort_order`, *job.playlistID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var order []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			t.Fatal(err)
		}
		order = append(order, hash)
	}
	if len(order) != 2 || order[0] != wantZ || order[1] != wantA {
		t.Errorf("playlist order = %v, want [%s %s]", order, wantZ, wantA)
	}
}

type blockingFirstImportLibrary struct {
	*librarylib.Service
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (l *blockingFirstImportLibrary) ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error) {
	l.once.Do(func() {
		close(l.entered)
		<-l.release
	})
	return l.Service.ImportSongs(ctx, paths, options)
}

// A ResolveImportConflict call carries the answer to one specific prompt. If it
// is repeated while that answer is still being applied, it must be refused, not
// reused for the next track's prompt.
func TestRepeatedConflictAnswerIsRefused(t *testing.T) {
	f := newPipelineFixture(t, 2, nil, Options{})
	if _, err := f.importPlaylist(); err != nil {
		t.Fatal(err)
	}
	f.version.Store(1)

	blocker := &blockingFirstImportLibrary{Service: f.library, entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(blocker.release) }) }
	t.Cleanup(unblock)
	f.service.library = blocker

	progress, err := f.importPlaylist()
	if err != nil || progress.Status != model.StreamingImportAwaitingDecision {
		t.Fatalf("second import did not pause: %+v err=%v", progress, err)
	}
	jobID := progress.JobID

	type resolveResult struct {
		progress model.StreamingImportProgress
		err      error
	}
	first := make(chan resolveResult, 1)
	go func() {
		p, err := f.service.ResolveImportConflict(context.Background(), "fixture", jobID, true)
		first <- resolveResult{p, err}
	}()
	select {
	case <-blocker.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first resolution did not reach the blocked replacement import")
	}

	if p, err := f.service.ResolveImportConflict(context.Background(), "fixture", jobID, true); err == nil {
		t.Fatalf("a second answer to the same prompt was accepted: %+v", p)
	}

	unblock()
	result := <-first
	if result.err != nil || result.progress.Status != model.StreamingImportAwaitingDecision {
		t.Fatalf("the next conflict was not left for the user: %+v err=%v", result.progress, result.err)
	}
}

type refusingLibrary struct {
	*librarylib.Service
}

func (l *refusingLibrary) ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error) {
	refused := paths[len(paths)-1]
	result, err := l.Service.ImportSongs(ctx, paths[:len(paths)-1], options)
	result.Failed = append(result.Failed, model.ImportFailure{Path: refused, Error: &model.CommandError{Message: "disk error"}})
	return result, err
}

func TestSongRefusedByLibraryEndsImportAndKeepsItsBatch(t *testing.T) {
	f := newPipelineFixture(t, importCommitBatchSize+4, nil, Options{})
	f.service.library = &refusingLibrary{Service: f.library}
	progress, err := f.importPlaylist()
	if err == nil {
		t.Fatal("import went on after the library refused a song")
	}
	if len(progress.ImportedSongIDs) < importCommitBatchSize-1 || len(progress.Failed) == 0 {
		t.Fatalf("imported=%d failed=%d", len(progress.ImportedSongIDs), len(progress.Failed))
	}
}
