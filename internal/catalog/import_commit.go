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

type pendingCommitTrack struct {
	track        model.StreamingTrack
	path         string
	sha256       string
	existingID   string
	artworkData  []byte
	lyricsRaw    string
	holdsSlot    bool
	detailsReady bool
}

type committedBatchTrack struct {
	track        model.StreamingTrack
	songID       string
	sha256       string
	artworkData  []byte
	lyricsRaw    string
	detailsReady bool
	derivatives  *library.ArtworkDerivatives
}

func (s *Service) commitBatch(ctx context.Context, job *importJob, batch []pendingCommitTrack) error {
	if len(batch) == 0 {
		return nil
	}
	defer func() {
		for _, item := range batch {
			if item.path != "" {
				_ = os.Remove(item.path)
			}
		}
	}()

	importIndices := make([]int, 0, len(batch))
	importPaths := make([]string, 0, len(batch))
	for i, item := range batch {
		if item.path != "" {
			importIndices = append(importIndices, i)
			importPaths = append(importPaths, item.path)
		}
	}

	importedSongIDs := make(map[int]string, len(importIndices))
	failedItems := make(map[int]error)
	var firstImportErr error
	if len(importPaths) > 0 {
		if s.library == nil {
			return errors.New("library service is not configured")
		}
		for _, idx := range importIndices {
			s.report(job, batch[idx].track, stateKind("importing"))
		}
		result, err := s.library.ImportSongs(ctx, importPaths, model.ImportSongsOptions{SuppressUpdateHook: true})
		if err != nil {
			return err
		}
		failedByPath := make(map[string]error, len(result.Failed))
		for _, failure := range result.Failed {
			msg := "library did not import downloaded track"
			if failure.Error != nil && failure.Error.Message != "" {
				msg = failure.Error.Message
			}
			failedByPath[failure.Path] = errors.New(msg)
		}
		importedByHash := make(map[string]int, len(result.Imported))
		for i, song := range result.Imported {
			if _, exists := importedByHash[song.Hash]; !exists {
				importedByHash[song.Hash] = i
			}
		}
		usedImported := make([]bool, len(result.Imported))
		nextUnused := 0
		for _, idx := range importIndices {
			item := batch[idx]
			if fErr, ok := failedByPath[item.path]; ok {
				failedItems[idx] = fErr
				if firstImportErr == nil {
					firstImportErr = fErr
				}
				continue
			}
			if pos, ok := importedByHash[item.sha256]; ok && !usedImported[pos] {
				importedSongIDs[idx] = result.Imported[pos].Hash
				usedImported[pos] = true
				continue
			}
			for nextUnused < len(result.Imported) && usedImported[nextUnused] {
				nextUnused++
			}
			if nextUnused < len(result.Imported) {
				importedSongIDs[idx] = result.Imported[nextUnused].Hash
				usedImported[nextUnused] = true
				nextUnused++
				continue
			}
			fErr := errors.New("library did not import downloaded track")
			failedItems[idx] = fErr
			if firstImportErr == nil {
				firstImportErr = fErr
			}
		}
	}

	committed := make([]committedBatchTrack, 0, len(batch))
	for i, item := range batch {
		if fErr, failed := failedItems[i]; failed {
			s.failTrack(job, item.track, model.StreamingImportFailureImportFailed)
			job.mu.Lock()
			job.failures = append(job.failures, model.StreamingImportFailure{
				RemoteTrackID: item.track.RemoteTrackID,
				Title:         item.track.Title,
				Artist:        item.track.Artist,
				Reason:        model.StreamingImportFailureImportFailed,
			})
			job.mu.Unlock()
			_ = fErr
			continue
		}
		songID := item.existingID
		if item.path != "" {
			songID = importedSongIDs[i]
		}
		committed = append(committed, committedBatchTrack{
			track:        item.track,
			songID:       songID,
			sha256:       item.sha256,
			artworkData:  item.artworkData,
			lyricsRaw:    item.lyricsRaw,
			detailsReady: item.detailsReady,
		})
	}
	if len(committed) == 0 {
		return firstImportErr
	}
	s.finishCommittedBatch(ctx, job, committed)
	return nil
}

func (s *Service) finishCommittedBatch(ctx context.Context, job *importJob, committed []committedBatchTrack) {
	if len(committed) == 0 {
		return
	}
	// The songs are already committed to the library at this point, so the
	// required identity and playlist writes must finish even when the user
	// cancels the job mid-batch; cancellation still applies to any optional
	// artwork/lyrics fetches that were not prefetched.
	commitCtx := context.WithoutCancel(ctx)
	unit := s.newImportCommitUnit()
	if unit.db == nil {
		updater, hasUpdater := s.library.(interface {
			UpdateSongMetadata(context.Context, string, *string, *string) error
		})
		for _, item := range committed {
			s.mu.Lock()
			s.identities[key(job.sourceID, item.track.RemoteTrackID)] = streamIdentity{SongID: item.songID, SHA256: item.sha256}
			s.mu.Unlock()
			if hasUpdater {
				title, artist := item.track.Title, item.track.Artist
				_ = updater.UpdateSongMetadata(commitCtx, item.songID, &title, &artist)
			}
			s.report(job, item.track, model.StreamingImportTrackState{Kind: "imported", SongID: item.songID})
			job.mu.Lock()
			job.importedIDs = append(job.importedIDs, item.songID)
			job.mu.Unlock()
		}
		if s.hooks.LibraryChanged != nil {
			s.hooks.LibraryChanged("streaming-import")
		}
		return
	}

	// Fetch optional artwork/lyrics for any items that bypassed the parallel
	// fetch stage (e.g. direct processDownloadedImport / finishImportedTrack calls).
	for i := range committed {
		if committed[i].detailsReady {
			continue
		}
		if committed[i].track.CoverURL != nil && s.artwork != nil {
			if data, _, artErr := s.artwork.Load(ctx, *committed[i].track.CoverURL); artErr == nil && len(data) > 0 {
				committed[i].artworkData = data
			}
		}
		if raw, lyricErr := s.Lyrics(ctx, job.sourceID, committed[i].track.RemoteTrackID); lyricErr == nil && strings.TrimSpace(raw) != "" {
			committed[i].lyricsRaw = raw
		}
		committed[i].detailsReady = true
	}

	// Generate artwork derivatives outside the SQLite write transaction.
	if unit.root != "" {
		var root *library.Root
		var rootOpened bool
		for i := range committed {
			if len(committed[i].artworkData) == 0 {
				continue
			}
			if !rootOpened {
				rootOpened = true
				if r, err := library.OpenRoot(unit.root); err == nil {
					root = r
				}
			}
			if root != nil {
				if d, genErr := library.GenerateArtworkDerivatives(root, committed[i].artworkData); genErr == nil {
					committed[i].derivatives = d
				}
			}
		}
	}

	job.mu.Lock()
	var playlistID, remotePlaylistID string
	if job.playlistID != nil {
		playlistID = *job.playlistID
	}
	if job.remotePlaylistID != nil {
		remotePlaylistID = *job.remotePlaylistID
	}
	playlistName := job.playlistName
	job.mu.Unlock()

	now := time.Now().Unix()
	lyricSource := model.StreamingLyricsSource(job.sourceID)
	resolvedPlaylistID := playlistID

	txErr := unit.db.WithTx(commitCtx, func(tx *sql.Tx) error {
		songIDs := make([]string, 0, len(committed))
		for _, item := range committed {
			if err := storeIdentity(commitCtx, tx, job.sourceID, item.track.RemoteTrackID, item.songID); err != nil {
				return err
			}
			var album any
			if item.track.Album != nil {
				album = *item.track.Album
			}
			if _, err := tx.ExecContext(commitCtx, `UPDATE songs SET title=COALESCE(NULLIF(title,''),?),artist=COALESCE(NULLIF(artist,''),?),album=COALESCE(NULLIF(album,''),?) WHERE hash=?`, item.track.Title, item.track.Artist, album, item.songID); err != nil {
				return err
			}
			if item.derivatives != nil {
				if _, err := tx.ExecContext(commitCtx, `UPDATE songs SET artwork_thumb_path=?,artwork_preview_path=? WHERE hash=? AND artwork_thumb_path IS NULL AND artwork_preview_path IS NULL`, item.derivatives.ThumbPath, item.derivatives.PreviewPath, item.songID); err != nil {
					return err
				}
			}
			// Preserve manual/sidecar lyrics. Otherwise cache the source's timed lyrics
			// so a streaming import does not silently lose singable text.
			if strings.TrimSpace(item.lyricsRaw) != "" && lyricslib.AcceptsAsTimed(lyricSource, item.lyricsRaw) {
				if _, err := tx.ExecContext(commitCtx, `INSERT OR REPLACE INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at)
					SELECT ?,?,?,?,?,NULL WHERE NOT EXISTS (SELECT 1 FROM lyrics WHERE song_hash=? AND (source IN ('manual','manual_ttml','manual_lys') OR source LIKE 'sidecar%'))`,
					item.songID, item.lyricsRaw, string(lyricSource), lyricslib.OffsetMSForRaw(item.lyricsRaw), now, item.songID); err != nil {
					return err
				}
			}
			songIDs = append(songIDs, item.songID)
		}
		if remotePlaylistID != "" {
			if resolvedPlaylistID == "" {
				id, err := ensurePlaylistInTx(commitCtx, tx, job.sourceID, remotePlaylistID, playlistName)
				if err != nil {
					return err
				}
				resolvedPlaylistID = id
			}
			if err := addSongsToPlaylistTx(commitCtx, tx, resolvedPlaylistID, songIDs); err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		for _, item := range committed {
			s.failTrack(job, item.track, model.StreamingImportFailureImportFailed)
			job.mu.Lock()
			job.failures = append(job.failures, model.StreamingImportFailure{
				RemoteTrackID: item.track.RemoteTrackID,
				Title:         item.track.Title,
				Artist:        item.track.Artist,
				Reason:        model.StreamingImportFailureImportFailed,
			})
			job.mu.Unlock()
		}
		return
	}

	if resolvedPlaylistID != "" {
		job.mu.Lock()
		if job.playlistID == nil {
			id := resolvedPlaylistID
			job.playlistID = &id
		}
		job.mu.Unlock()
	}
	s.mu.Lock()
	for _, item := range committed {
		s.identities[key(job.sourceID, item.track.RemoteTrackID)] = streamIdentity{SongID: item.songID, SHA256: item.sha256}
	}
	s.mu.Unlock()
	_ = unit.db.RecordMutation(commitCtx)

	for _, item := range committed {
		s.report(job, item.track, model.StreamingImportTrackState{Kind: "imported", SongID: item.songID})
		job.mu.Lock()
		job.importedIDs = append(job.importedIDs, item.songID)
		job.mu.Unlock()
	}
	if s.hooks.LibraryChanged != nil {
		reason := "streaming-import"
		if resolvedPlaylistID != "" {
			reason = "streaming-import-playlist"
		}
		s.hooks.LibraryChanged(reason)
	}
}

func (s *Service) finishImportedTrack(ctx context.Context, job *importJob, track model.StreamingTrack, songID, sha string) (bool, error) {
	s.finishCommittedBatch(ctx, job, []committedBatchTrack{{
		track:  track,
		songID: songID,
		sha256: sha,
	}})
	return true, nil
}

func (s *Service) finishImportedTrackWithDetails(ctx context.Context, job *importJob, track model.StreamingTrack, songID, sha string, artworkData []byte, lyricsRaw string, detailsReady bool) (bool, error) {
	s.finishCommittedBatch(ctx, job, []committedBatchTrack{{
		track:        track,
		songID:       songID,
		sha256:       sha,
		artworkData:  artworkData,
		lyricsRaw:    lyricsRaw,
		detailsReady: detailsReady,
	}})
	return true, nil
}

func (s *Service) processDownloadedImport(ctx context.Context, job *importJob, track model.StreamingTrack, path, sha string, overwrite *bool) (bool, error) {
	return s.processDownloadedImportWithDetails(ctx, job, track, path, sha, nil, "", false, overwrite)
}

func (s *Service) processDownloadedImportWithDetails(ctx context.Context, job *importJob, track model.StreamingTrack, path, sha string, artworkData []byte, lyricsRaw string, detailsReady bool, overwrite *bool) (bool, error) {
	s.mu.Lock()
	stored, memoryIdentity := s.identities[key(job.sourceID, track.RemoteTrackID)]
	s.mu.Unlock()
	existingID, hasExisting := s.lookupImportedSongID(ctx, job.sourceID, track.RemoteTrackID)
	if !hasExisting {
		if duplicate, ok := s.songWithHash(ctx, sha); ok {
			_ = os.Remove(path)
			return s.finishImportedTrackWithDetails(ctx, job, track, duplicate, sha, artworkData, lyricsRaw, detailsReady)
		}
	} else {
		existingSHA := identitySHA256(existingID, stored, memoryIdentity)
		if existingSHA == sha {
			_ = os.Remove(path)
			return s.finishImportedTrackWithDetails(ctx, job, track, existingID, sha, artworkData, lyricsRaw, detailsReady)
		}
		if overwrite == nil {
			incoming := decisionMeta(track, path)
			prompt := model.ImportConflictPrompt{SourceID: job.sourceID, RemoteTrackID: track.RemoteTrackID, Library: s.libraryDecisionMeta(ctx, existingID, incoming), Incoming: incoming}
			job.mu.Lock()
			job.paused = &pausedImport{track: track, path: path, sha256: sha, existing: streamIdentity{SongID: existingID, SHA256: existingSHA}, prompt: prompt, artworkData: artworkData, lyricsRaw: lyricsRaw, detailsReady: detailsReady}
			job.phase = "awaiting_decision"
			job.mu.Unlock()
			return false, nil
		}
		if !*overwrite {
			_ = os.Remove(path)
			return s.finishImportedTrackWithDetails(ctx, job, track, existingID, sha, artworkData, lyricsRaw, detailsReady)
		}
		songID, err := s.replaceExistingSong(ctx, job, track, streamIdentity{SongID: existingID, SHA256: existingSHA}, path, sha)
		_ = os.Remove(path)
		if err != nil {
			s.failTrack(job, track, model.StreamingImportFailureImportFailed)
			return true, err
		}
		return s.finishImportedTrackWithDetails(ctx, job, track, songID, sha, artworkData, lyricsRaw, detailsReady)
	}
	songID, err := s.importFile(ctx, job, track, path)
	_ = os.Remove(path)
	if err != nil {
		return s.importFailure(job, track, err)
	}
	return s.finishImportedTrackWithDetails(ctx, job, track, songID, sha, artworkData, lyricsRaw, detailsReady)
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
