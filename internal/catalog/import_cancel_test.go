package catalog

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
)

// cancelAfterCommitLibrary cancels the running import job right after the
// first song commits, simulating a user pressing Cancel while the catalog
// finishes the track's identity, details, and playlist writes.
type cancelAfterCommitLibrary struct {
	*sqlImportLibrary
	service *Service
	once    sync.Once
}

func (l *cancelAfterCommitLibrary) ImportSongs(ctx context.Context, paths []string, options model.ImportSongsOptions) (model.ImportSongsResult, error) {
	out, err := l.sqlImportLibrary.ImportSongs(ctx, paths, options)
	l.once.Do(func() {
		status, statusErr := l.service.CurrentImportStatus(context.Background())
		if statusErr == nil && status != nil {
			_ = l.service.CancelImport(context.Background(), "fixture", status.JobID)
		}
	})
	return out, err
}

func TestCancelAfterSongCommitStillWritesIdentityAndPlaylist(t *testing.T) {
	service, _, _, mediaServer := catalogFixture(t, mediaHandler())
	defer mediaServer.Close()
	ctx := context.Background()
	root := t.TempDir()
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	libraryID := "library-local"
	if err := cfg.Update(func(c *config.AppConfig) {
		c.Libraries = []model.RegisteredLibrary{{Kind: model.LibraryKindLocal, ID: libraryID, RootPath: root}}
		c.ActiveLibraryID = &libraryID
	}); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(root, cache.LibraryDatabaseFilename)
	service.config = cfg
	service.library = &cancelAfterCommitLibrary{sqlImportLibrary: &sqlImportLibrary{dbPath: dbPath}, service: service}
	defer closeLibraryDatabasesForTest(service)

	progress, err := service.ImportPlaylist(ctx, "fixture", "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(progress.ImportedSongIDs) != 1 {
		t.Fatalf("expected the committed song to be reported as imported, got %+v", progress)
	}
	songID := progress.ImportedSongIDs[0]
	if songID != hashBytes([]byte("media-data")) {
		t.Fatalf("unexpected imported song id %q", songID)
	}
	if progress.PlaylistID == nil {
		t.Fatalf("expected an import playlist, got %+v", progress)
	}

	db, err := cache.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT COUNT(1) FROM playlist_songs WHERE playlist_id=? AND song_hash=?`, *progress.PlaylistID, songID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("imported song missing from playlist despite post-commit cancel count=%d err=%v", count, err)
	}
	var stamped string
	if err := db.QueryRow(`SELECT song_hash FROM streaming_track_identities WHERE source='fixture' AND remote_track_id='1'`).Scan(&stamped); err != nil || stamped != songID {
		t.Fatalf("source identity not persisted despite post-commit cancel %q err=%v", stamped, err)
	}
}
