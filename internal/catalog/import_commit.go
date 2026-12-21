package catalog

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/library"
	lyricslib "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
)

func identitySHA256(songID string, stored streamIdentity, ok bool) string {
	if ok && stored.SHA256 != "" {
		return stored.SHA256
	}
	return songID
}

func (s *Service) libraryDecisionMeta(ctx context.Context, songID string, incoming model.LibraryDecisionMeta) model.LibraryDecisionMeta {
	if db, root, err := s.openLibraryDatabase(); err == nil {
		var title, artist, album, ext, filePath sql.NullString
		var duration sql.NullInt64
		if scanErr := db.QueryRowContext(ctx, `SELECT title,artist,album,duration_ms,original_ext,file_path FROM songs WHERE hash=?`, songID).Scan(&title, &artist, &album, &duration, &ext, &filePath); scanErr == nil {
			meta := model.LibraryDecisionMeta{Title: nullStringPtr(title), Artist: nullStringPtr(artist), Album: nullStringPtr(album), Format: ext.String}
			if duration.Valid {
				meta.DurationMS = durationPtr(duration.Int64)
			}
			if filePath.Valid {
				if info, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(filePath.String))); statErr == nil {
					meta.FileSizeBytes = uint64(info.Size())
				}
			}
			return meta
		}
	}
	if song, err := s.findSong(ctx, songID); err == nil {
		return model.LibraryDecisionMeta{Title: song.Title, Artist: song.Artist, Album: song.Album, DurationMS: durationPtr(song.DurationMS), Format: incoming.Format, FileSizeBytes: incoming.FileSizeBytes}
	}
	return incoming
}

func (s *Service) songWithHash(ctx context.Context, sha string) (string, bool) {
	_, err := s.findSong(ctx, sha)
	return sha, err == nil
}

type importCommitUnit struct {
	db   *cache.DB
	root string
}

func (s *Service) newImportCommitUnit() importCommitUnit {
	db, root, err := s.openLibraryDatabase()
	if err != nil {
		return importCommitUnit{}
	}
	return importCommitUnit{db: db, root: root}
}

func (s *Service) applyImportedDetails(ctx context.Context, unit importCommitUnit, job *importJob, track model.StreamingTrack, songID string) {
	db, rootPath := unit.db, unit.root
	if db == nil {
		// Narrow test doubles cannot describe albums/artwork, but still honor the
		// public title/artist update operation when they implement it.
		if updater, ok := s.library.(interface {
			UpdateSongMetadata(context.Context, string, *string, *string) error
		}); ok {
			title, artist := track.Title, track.Artist
			_ = updater.UpdateSongMetadata(ctx, songID, &title, &artist)
		}
		return
	}
	var album any
	if track.Album != nil {
		album = *track.Album
	}
	_, _ = db.ExecContext(ctx, `UPDATE songs SET title=COALESCE(NULLIF(title,''),?),artist=COALESCE(NULLIF(artist,''),?),album=COALESCE(NULLIF(album,''),?) WHERE hash=?`, track.Title, track.Artist, album, songID)
	if track.CoverURL != nil {
		if data, _, artErr := s.artwork.Load(ctx, *track.CoverURL); artErr == nil && len(data) > 0 {
			if root, rootErr := library.OpenRoot(rootPath); rootErr == nil {
				if d, genErr := library.GenerateArtworkDerivatives(root, data); genErr == nil {
					_, _ = db.ExecContext(ctx, `UPDATE songs SET artwork_thumb_path=?,artwork_preview_path=? WHERE hash=? AND artwork_thumb_path IS NULL AND artwork_preview_path IS NULL`, d.ThumbPath, d.PreviewPath, songID)
				}
			}
		}
	}
	// Preserve manual/sidecar lyrics. Otherwise cache the source's timed lyrics
	// so a streaming import does not silently lose singable text.
	if raw, lyricErr := s.Lyrics(ctx, job.sourceID, track.RemoteTrackID); lyricErr == nil && strings.TrimSpace(raw) != "" {
		source := model.StreamingLyricsSource(job.sourceID)
		if lyricslib.AcceptsAsTimed(source, raw) {
			_, _ = db.ExecContext(ctx, `INSERT OR REPLACE INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at)
				SELECT ?,?,?,?,?,NULL WHERE NOT EXISTS (SELECT 1 FROM lyrics WHERE song_hash=? AND (source IN ('manual','manual_ttml','manual_lys') OR source LIKE 'sidecar%'))`,
				songID, raw, string(source), lyricslib.OffsetMSForRaw(raw), time.Now().Unix(), songID)
		}
	}
}

func (s *Service) replaceExistingSong(ctx context.Context, job *importJob, track model.StreamingTrack, existing streamIdentity, path, sha string) (string, error) {
	oldID := existing.SongID
	db, root, dbErr := s.openLibraryDatabase()
	var oldPath sql.NullString
	if dbErr == nil {
		_ = db.QueryRowContext(ctx, `SELECT file_path FROM songs WHERE hash=?`, oldID).Scan(&oldPath)
	}
	newID, err := s.importFile(ctx, job, track, path)
	if err != nil || newID == oldID || dbErr != nil {
		if err == nil && dbErr != nil && newID != oldID {
			if deleter, ok := s.library.(interface {
				DeleteSongs(context.Context, []string) error
			}); ok {
				_ = deleter.DeleteSongs(ctx, []string{oldID})
			}
		}
		return newID, err
	}
	err = db.WithTx(ctx, func(tx *sql.Tx) error {
		stmts := []struct {
			query string
			args  []any
		}{
			{`INSERT OR REPLACE INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at) SELECT ?,lrc,source,offset_ms,fetched_at,word_timed_checked_at FROM lyrics WHERE song_hash=?`, []any{newID, oldID}},
			{`UPDATE OR IGNORE playlist_songs SET song_hash=? WHERE song_hash=?`, []any{newID, oldID}},
			{`DELETE FROM playlist_songs WHERE song_hash=?`, []any{oldID}},
			{`DELETE FROM stems WHERE song_hash=?`, []any{oldID}},
			{`DELETE FROM lyrics WHERE song_hash=?`, []any{oldID}},
			{`DELETE FROM streaming_track_identities WHERE song_hash=?`, []any{oldID}},
			{`DELETE FROM songs WHERE hash=?`, []any{oldID}},
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if root != "" {
		if oldPath.Valid && oldPath.String != "" {
			_ = os.Remove(filepath.Join(root, filepath.FromSlash(oldPath.String)))
		}
		_ = os.RemoveAll(filepath.Join(root, "stems", oldID))
	}
	return newID, nil
}

func (s *Service) finishImportedTrack(ctx context.Context, job *importJob, track model.StreamingTrack, songID, sha string) (bool, error) {
	// The song is already committed to the library at this point, so the
	// required identity and playlist writes must finish even when the user
	// cancels the job mid-track; cancellation still applies to the optional
	// artwork/lyrics fetches in applyImportedDetails.
	commitCtx := context.WithoutCancel(ctx)
	unit := s.newImportCommitUnit()
	identityErr := s.storeImportedSongID(commitCtx, unit.db, job.sourceID, track.RemoteTrackID, songID, sha)
	s.applyImportedDetails(ctx, unit, job, track, songID)
	// Record the song writes before the playlist write notifies listeners, so
	// they never read a stale snapshot; record again so sync sees the playlist.
	if unit.db != nil {
		_ = unit.db.RecordMutation(commitCtx)
	}
	playlistErr := s.addSongToImportPlaylist(commitCtx, unit, job, songID)
	if unit.db != nil {
		_ = unit.db.RecordMutation(commitCtx)
	}
	if err := errors.Join(identityErr, playlistErr); err != nil {
		s.failTrack(job, track, model.StreamingImportFailureImportFailed)
		job.mu.Lock()
		job.failures = append(job.failures, model.StreamingImportFailure{RemoteTrackID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, Reason: model.StreamingImportFailureImportFailed})
		job.mu.Unlock()
		return true, nil
	}
	s.report(job, track, model.StreamingImportTrackState{Kind: "imported", SongID: songID})
	job.mu.Lock()
	job.importedIDs = append(job.importedIDs, songID)
	job.mu.Unlock()
	return true, nil
}

func (s *Service) processDownloadedImport(ctx context.Context, job *importJob, track model.StreamingTrack, path, sha string, overwrite *bool) (bool, error) {
	s.mu.Lock()
	stored, memoryIdentity := s.identities[key(job.sourceID, track.RemoteTrackID)]
	s.mu.Unlock()
	existingID, hasExisting := s.lookupImportedSongID(ctx, job.sourceID, track.RemoteTrackID)
	if !hasExisting {
		if duplicate, ok := s.songWithHash(ctx, sha); ok {
			_ = os.Remove(path)
			return s.finishImportedTrack(ctx, job, track, duplicate, sha)
		}
	} else {
		existingSHA := identitySHA256(existingID, stored, memoryIdentity)
		if existingSHA == sha {
			_ = os.Remove(path)
			return s.finishImportedTrack(ctx, job, track, existingID, sha)
		}
		if overwrite == nil {
			incoming := decisionMeta(track, path)
			prompt := model.ImportConflictPrompt{SourceID: job.sourceID, RemoteTrackID: track.RemoteTrackID, Library: s.libraryDecisionMeta(ctx, existingID, incoming), Incoming: incoming}
			job.mu.Lock()
			job.paused = &pausedImport{track: track, path: path, sha256: sha, existing: streamIdentity{SongID: existingID, SHA256: existingSHA}, prompt: prompt}
			job.phase = "awaiting_decision"
			job.mu.Unlock()
			return false, nil
		}
		if !*overwrite {
			_ = os.Remove(path)
			return s.finishImportedTrack(ctx, job, track, existingID, sha)
		}
		songID, err := s.replaceExistingSong(ctx, job, track, streamIdentity{SongID: existingID, SHA256: existingSHA}, path, sha)
		_ = os.Remove(path)
		if err != nil {
			s.failTrack(job, track, model.StreamingImportFailureImportFailed)
			return true, err
		}
		return s.finishImportedTrack(ctx, job, track, songID, sha)
	}
	songID, err := s.importFile(ctx, job, track, path)
	_ = os.Remove(path)
	if err != nil {
		return s.importFailure(job, track, err)
	}
	return s.finishImportedTrack(ctx, job, track, songID, sha)
}

func (s *Service) importFailure(job *importJob, track model.StreamingTrack, err error) (bool, error) {
	reason := model.StreamingImportFailureImportFailed
	if errors.Is(err, context.Canceled) || job.isCancelled() {
		reason = model.StreamingImportFailureCancelled
	}
	s.failTrack(job, track, reason)
	return true, err
}

var errLibraryDatabaseUnavailable = errors.New("active library database is unavailable")

type sqlExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// activeLibraryLocation returns the portable library working copy. Remote
// libraries intentionally use the mirror root that contains their synced
// openkara.db; no remote object is ever treated as the library database.
func (s *Service) activeLibraryLocation() (root, database string, ok bool) {
	if s.config == nil {
		return "", "", false
	}
	cfg := s.config.Config()
	active := cfg.ActiveLibrary()
	if active == nil {
		return "", "", false
	}
	if active.Kind == model.LibraryKindLocal {
		if active.RootPath == "" {
			return "", "", false
		}
		return active.RootPath, filepath.Join(active.RootPath, cache.LibraryDatabaseFilename), true
	}
	if active.CachedDBPath == nil || *active.CachedDBPath == "" {
		return "", "", false
	}
	database = *active.CachedDBPath
	return filepath.Dir(database), database, true
}

type libraryDatabaseHandle struct {
	db   *cache.DB
	root string
}

func (s *Service) openLibraryDatabase() (*cache.DB, string, error) {
	if provider, ok := s.library.(interface {
		ActiveLibraryDatabase() (*cache.DB, string, error)
	}); ok {
		return provider.ActiveLibraryDatabase()
	}
	root, database, ok := s.activeLibraryLocation()
	if !ok {
		return nil, "", errLibraryDatabaseUnavailable
	}
	s.libraryDBMu.Lock()
	defer s.libraryDBMu.Unlock()
	if handle, ok := s.libraryDBs[database]; ok {
		return handle.db, handle.root, nil
	}
	db, err := cache.Open(database)
	if err != nil {
		return nil, "", err
	}
	s.libraryDBs[database] = libraryDatabaseHandle{db: db, root: root}
	return db, root, nil
}

// Close releases the cached library database handles.
func (s *Service) Close() error {
	s.libraryDBMu.Lock()
	defer s.libraryDBMu.Unlock()
	var result error
	for path, handle := range s.libraryDBs {
		result = errors.Join(result, handle.db.Close())
		delete(s.libraryDBs, path)
	}
	return result
}

func lookupOne(ctx context.Context, q sqlExecutor, query string, args ...any) (string, bool, error) {
	var value string
	err := q.QueryRowContext(ctx, query, args...).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return value, err == nil, err
}

func lookupIdentity(ctx context.Context, q sqlExecutor, sourceID, remoteTrackID string) (string, bool, error) {
	return lookupOne(ctx, q, `SELECT song_hash FROM streaming_track_identities WHERE source=? AND remote_track_id=?`, sourceID, remoteTrackID)
}

func storeIdentity(ctx context.Context, q sqlExecutor, sourceID, remoteTrackID, songID string) error {
	_, err := q.ExecContext(ctx, `INSERT OR REPLACE INTO streaming_track_identities(source,remote_track_id,song_hash) VALUES(?,?,?)`, sourceID, remoteTrackID, songID)
	return err
}

func (s *Service) storeImportedSongID(ctx context.Context, db *cache.DB, sourceID, remoteTrackID, songID, sha256 string) error {
	var err error
	if db != nil {
		err = storeIdentity(ctx, db, sourceID, remoteTrackID, songID)
	}
	s.mu.Lock()
	s.identities[key(sourceID, remoteTrackID)] = streamIdentity{SongID: songID, SHA256: sha256}
	s.mu.Unlock()
	return err
}
