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
			{`INSERT OR REPLACE INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at,pinned) SELECT ?,lrc,source,offset_ms,fetched_at,word_timed_checked_at,pinned FROM lyrics WHERE song_hash=?`, []any{newID, oldID}},
			{`INSERT OR REPLACE INTO lyrics_candidates(song_hash,source,lrc,timing,offset_ms,fetched_at) SELECT ?,source,lrc,timing,offset_ms,fetched_at FROM lyrics_candidates WHERE song_hash=?`, []any{newID, oldID}},
			{`DELETE FROM song_languages WHERE song_hash=? AND origin='user' AND EXISTS(SELECT 1 FROM song_languages WHERE song_hash=? AND origin='user')`, []any{newID, oldID}},
			{`UPDATE songs SET language=(SELECT language FROM songs WHERE hash=?) WHERE hash=? AND EXISTS(SELECT 1 FROM song_languages WHERE song_hash=? AND origin='user')`, []any{oldID, newID, oldID}},
			{`INSERT OR REPLACE INTO song_languages(song_hash,origin,language,position) SELECT ?,origin,language,position FROM song_languages WHERE song_hash=? AND origin='user'`, []any{newID, oldID}},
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
		// The new song is in the library, and its import notification was suppressed.
		_ = db.RecordMutation(context.WithoutCancel(ctx))
		if s.hooks.LibraryChanged != nil {
			s.hooks.LibraryChanged("streaming-import")
		}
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

// admitImport routes a downloaded track into the pending batch or a replacement.
// It returns a prompt, leaving the track untouched, when the user has to decide.
func (s *Service) admitImport(job *importJob, item fetchedImportTrack, overwrite *bool) (*model.ImportConflictPrompt, error) {
	p := job.pipeline
	for _, pending := range p.batch {
		if pending.track.RemoteTrackID == item.track.RemoteTrackID || pending.sha256 == item.sha256 {
			if err := s.flushImports(job); err != nil {
				return nil, err
			}
			break
		}
	}

	lookupCtx := context.WithoutCancel(job.ctx)
	s.mu.Lock()
	stored, memoryIdentity := s.identities[key(job.sourceID, item.track.RemoteTrackID)]
	s.mu.Unlock()
	existingID, hasExisting := s.lookupImportedSongID(lookupCtx, job.sourceID, item.track.RemoteTrackID)
	if !hasExisting {
		duplicate, ok := s.songWithHash(lookupCtx, item.sha256)
		if !ok {
			p.batch = append(p.batch, item)
			return nil, nil
		}
		item.songID = duplicate
	} else if existingSHA := identitySHA256(existingID, stored, memoryIdentity); existingSHA == item.sha256 || overwrite != nil && !*overwrite {
		item.songID = existingID
	} else {
		// Commit what precedes this track so the playlist keeps its order.
		if err := s.flushImports(job); err != nil {
			return nil, err
		}
		if overwrite == nil {
			incoming := decisionMeta(item.track, item.path)
			return &model.ImportConflictPrompt{SourceID: job.sourceID, RemoteTrackID: item.track.RemoteTrackID, Library: s.libraryDecisionMeta(lookupCtx, existingID, incoming), Incoming: incoming}, nil
		}
		songID, err := s.replaceExistingSong(job.ctx, job, item.track, streamIdentity{SongID: existingID, SHA256: existingSHA}, item.path, item.sha256)
		_ = os.Remove(item.path)
		<-p.slots
		if err != nil {
			s.failTrack(job, item.track, failureReason(job, err))
			return nil, err
		}
		item.path, item.songID = "", songID
		s.finishCommittedBatch(job.ctx, job, []fetchedImportTrack{item})
		return nil, nil
	}

	// The library already has this audio; only the bookkeeping is left.
	_ = os.Remove(item.path)
	item.path = ""
	<-p.slots
	p.batch = append(p.batch, item)
	return nil, nil
}

// flushImports commits the pending batch. A cancelled job still commits what it
// has already downloaded.
func (s *Service) flushImports(job *importJob) error {
	p := job.pipeline
	batch := p.batch
	p.batch = nil
	downloaded := 0
	for _, item := range batch {
		if item.path != "" {
			downloaded++
		}
	}
	ctx := job.ctx
	if ctx.Err() != nil {
		ctx = context.WithoutCancel(ctx)
	}
	err := s.commitBatch(ctx, job, batch)
	for range downloaded {
		<-p.slots
	}
	return err
}

// commitBatch imports the downloaded files of the batch, then finishes every
// track that is in the library.
func (s *Service) commitBatch(ctx context.Context, job *importJob, batch []fetchedImportTrack) error {
	var indices []int
	var paths []string
	for i, item := range batch {
		if item.path != "" {
			indices = append(indices, i)
			paths = append(paths, item.path)
			defer os.Remove(item.path)
		}
	}

	var importErr, firstFailure error
	if len(paths) > 0 {
		var result model.ImportSongsResult
		if s.library == nil {
			importErr = errors.New("library service is not configured")
		} else {
			for _, i := range indices {
				s.report(job, batch[i].track, stateKind("importing"))
			}
			result, importErr = s.library.ImportSongs(ctx, paths, model.ImportSongsOptions{SuppressUpdateHook: true})
		}
		if importErr != nil {
			for _, i := range indices {
				s.failTrack(job, batch[i].track, failureReason(job, importErr))
			}
		} else {
			failedByPath := make(map[string]error, len(result.Failed))
			for _, failure := range result.Failed {
				msg := "library did not import downloaded track"
				if failure.Error != nil && failure.Error.Message != "" {
					msg = failure.Error.Message
				}
				failedByPath[failure.Path] = errors.New(msg)
			}
			// The library reorders paths, and stores containers under the hash of
			// their audio, so only the path ties a song to its track.
			songByPath := make(map[string]string, len(result.Imported))
			for i, path := range result.ImportedPaths {
				songByPath[path] = result.Imported[i].Hash
			}
			for _, i := range indices {
				item := &batch[i]
				if item.songID = songByPath[item.path]; item.songID != "" {
					continue
				}
				fErr := failedByPath[item.path]
				if fErr == nil {
					fErr = errors.New("library did not import downloaded track")
				}
				s.recordFailure(job, item.track, failureReason(job, fErr))
				if firstFailure == nil {
					firstFailure = fErr
				}
			}
		}
	}

	committed := make([]fetchedImportTrack, 0, len(batch))
	for _, item := range batch {
		if item.songID != "" {
			committed = append(committed, item)
		}
	}
	if len(committed) > 0 {
		s.finishCommittedBatch(ctx, job, committed)
	}
	// Like a failed download, a song the library refuses ends the import.
	return errors.Join(importErr, firstFailure)
}

func (s *Service) finishCommittedBatch(ctx context.Context, job *importJob, committed []fetchedImportTrack) {
	// The songs are already in the library, so these writes must finish even when
	// the user cancels the job mid-batch.
	commitCtx := context.WithoutCancel(ctx)
	db, root, err := s.openLibraryDatabase()
	if err != nil {
		db = nil
	}
	failed := make([]bool, len(committed))
	reason := "streaming-import"
	if db == nil {
		updater, hasUpdater := s.library.(interface {
			UpdateSongMetadata(context.Context, string, *string, *string) error
		})
		if hasUpdater {
			for _, item := range committed {
				title, artist := item.track.Title, item.track.Artist
				_ = updater.UpdateSongMetadata(commitCtx, item.songID, &title, &artist)
			}
		}
	} else {
		// Generate artwork derivatives outside the SQLite write transaction.
		derivatives := make([]*library.ArtworkDerivatives, len(committed))
		if root != "" {
			if opened, openErr := library.OpenRoot(root); openErr == nil {
				for i, item := range committed {
					if len(item.artworkData) == 0 {
						continue
					}
					if d, genErr := library.GenerateArtworkDerivatives(opened, item.artworkData); genErr == nil {
						derivatives[i] = d
					}
				}
			}
		}

		now := time.Now().Unix()
		lyricSource := model.StreamingLyricsSource(job.sourceID)
		// Committed apart from the playlist, so its failure cannot undo these.
		txErr := db.WithTx(commitCtx, func(tx *sql.Tx) error {
			for i, item := range committed {
				failed[i] = storeIdentity(commitCtx, tx, job.sourceID, item.track.RemoteTrackID, item.songID) != nil
				// The writes below are optional: a failure leaves the track imported.
				var album any
				if item.track.Album != nil {
					album = *item.track.Album
				}
				// An untagged file is titled after its temporary download file.
				_, _ = tx.ExecContext(commitCtx, `UPDATE songs SET title=CASE WHEN COALESCE(title,'')='' OR title GLOB 'openkara-stream-[0-9]*' THEN ? ELSE title END,artist=COALESCE(NULLIF(artist,''),?),album=COALESCE(NULLIF(album,''),?) WHERE hash=?`, item.track.Title, item.track.Artist, album, item.songID)
				if len(item.track.Languages) > 0 {
					_ = cache.SetSongLanguages(commitCtx, tx, item.songID, cache.LanguagesFromSource, item.track.Languages)
				}
				if d := derivatives[i]; d != nil {
					_, _ = tx.ExecContext(commitCtx, `UPDATE songs SET artwork_thumb_path=?,artwork_preview_path=? WHERE hash=? AND artwork_thumb_path IS NULL AND artwork_preview_path IS NULL`, d.ThumbPath, d.PreviewPath, item.songID)
				}
				// Preserve manual/sidecar lyrics. Otherwise cache the source's timed lyrics
				// so a streaming import does not silently lose singable text.
				if strings.TrimSpace(item.lyricsRaw) != "" && lyricslib.AcceptsAsTimed(lyricSource, item.lyricsRaw) {
					_, _ = tx.ExecContext(commitCtx, `INSERT OR REPLACE INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at)
						SELECT ?,?,?,?,?,NULL WHERE NOT EXISTS (SELECT 1 FROM lyrics WHERE song_hash=? AND (pinned=1 OR source IN ('manual','manual_ttml','manual_lys') OR source LIKE 'sidecar%'))`,
						item.songID, item.lyricsRaw, string(lyricSource), lyricslib.OffsetMSForRaw(item.lyricsRaw), now, item.songID)
				}
			}
			return nil
		})

		playlistID, playlistErr := s.ensureImportPlaylist(commitCtx, db, job)
		if playlistErr == nil && playlistID != "" {
			reason = "streaming-import-playlist"
			songIDs := make([]string, len(committed))
			for i, item := range committed {
				songIDs[i] = item.songID
			}
			playlistErr = db.WithTx(commitCtx, func(tx *sql.Tx) error {
				return addSongsToPlaylistTx(commitCtx, tx, playlistID, songIDs)
			})
		}
		if txErr != nil || playlistErr != nil {
			for i := range failed {
				failed[i] = true
			}
		}
		_ = db.RecordMutation(commitCtx)
	}

	s.mu.Lock()
	for _, item := range committed {
		s.identities[key(job.sourceID, item.track.RemoteTrackID)] = streamIdentity{SongID: item.songID, SHA256: item.sha256}
	}
	s.mu.Unlock()
	for i, item := range committed {
		if failed[i] {
			s.recordFailure(job, item.track, model.StreamingImportFailureImportFailed)
			continue
		}
		s.report(job, item.track, model.StreamingImportTrackState{Kind: "imported", SongID: item.songID})
		job.mu.Lock()
		job.importedIDs = append(job.importedIDs, item.songID)
		job.mu.Unlock()
	}
	if s.hooks.LibraryChanged != nil {
		s.hooks.LibraryChanged(reason)
	}
}

func failureReason(job *importJob, err error) model.StreamingImportFailureReason {
	if errors.Is(err, context.Canceled) || job.isCancelled() {
		return model.StreamingImportFailureCancelled
	}
	return model.StreamingImportFailureImportFailed
}

func (s *Service) recordFailure(job *importJob, track model.StreamingTrack, reason model.StreamingImportFailureReason) {
	s.failTrack(job, track, reason)
	job.mu.Lock()
	defer job.mu.Unlock()
	job.failures = append(job.failures, model.StreamingImportFailure{RemoteTrackID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, Reason: reason})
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

// Close cancels imports, waits for them to remove their temp files and releases
// the cached library database handles.
func (s *Service) Close() error {
	s.mu.Lock()
	jobs := make([]*importJob, 0, len(s.jobs))
	for _, job := range s.jobs {
		jobs = append(jobs, job)
	}
	s.mu.Unlock()
	for _, job := range jobs {
		s.cancelImportJob(job)
		job.run.Lock()
		job.run.Unlock() // the Lock only waits for the runner to finish
	}
	s.flushOfflineSaves()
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
