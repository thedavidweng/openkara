package catalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/thedavidweng/openkara/internal/cache"
	"github.com/thedavidweng/openkara/internal/library"
	lyricslib "github.com/thedavidweng/openkara/internal/lyrics"
	"github.com/thedavidweng/openkara/internal/model"
)

type importJob struct {
	mu               sync.Mutex
	sourceID         string
	jobID            string
	playlistID       *string
	remotePlaylistID *string
	playlistName     string
	items            []model.StreamingTrack
	states           map[string]model.StreamingImportTrackState
	completed        uint32
	phase            string
	cancelled        bool
	cancelJob        context.CancelFunc
	cancelDownload   context.CancelFunc
	paused           *pausedImport
	failures         []model.StreamingImportFailure
	importedIDs      []string
	createdSeq       uint64
}

func (j *importJob) isCancelled() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.cancelled
}

type pausedImport struct {
	track    model.StreamingTrack
	path     string
	sha256   string
	existing streamIdentity
	prompt   model.ImportConflictPrompt
}

type resolvedMedia struct {
	URL           string            `json:"url"`
	Headers       map[string]string `json:"headers"`
	ExpiresAt     *string           `json:"expires_at"`
	ContentType   string            `json:"content_type"`
	FileExtension string            `json:"file_extension"`
	SizeBytes     *uint64           `json:"size_bytes"`
	DurationMS    *uint64           `json:"duration_ms"`
	BitRate       *uint32           `json:"bit_rate"`
}

type mediaResolution struct {
	Kind    string `json:"kind"`
	Refusal *struct {
		Reason  string `json:"reason"`
		Message string `json:"message"`
	} `json:"refusal"`
	Media     *resolvedMedia          `json:"media"`
	Container *model.PreviewContainer `json:"container"`
	StemSpecs []model.PreviewStemSpec `json:"stems"`
}

func stateKind(kind string) model.StreamingImportTrackState {
	return model.StreamingImportTrackState{Kind: kind}
}

func terminalState(kind string) bool {
	return kind == "imported" || kind == "skipped" || kind == "failed"
}

func (s *Service) report(job *importJob, track model.StreamingTrack, state model.StreamingImportTrackState) {
	job.mu.Lock()
	if !terminalState(job.states[track.RemoteTrackID].Kind) && terminalState(state.Kind) {
		job.completed++
	}
	job.states[track.RemoteTrackID] = state
	completed, total := job.completed, uint32(len(job.items))
	job.mu.Unlock()
	if s.hooks.ImportProgress != nil {
		s.hooks.ImportProgress(model.StreamingImportEvent{SourceID: job.sourceID, JobID: job.jobID, RemoteTrackID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, State: state, Completed: completed, Total: total})
	}
}

func (s *Service) failTrack(job *importJob, track model.StreamingTrack, reason model.StreamingImportFailureReason) {
	s.report(job, track, model.StreamingImportTrackState{Kind: "failed", Reason: &reason})
}

func refusalModel(track model.StreamingTrack, reason string) model.ImportRefusal {
	out := model.ImportRefusalUnavailable
	switch reason {
	case "no_play_rights":
		out = model.ImportRefusalNoPlayRights
	case "trial_clip":
		out = model.ImportRefusalTrialClip
	case "no_media", "empty_url":
		out = model.ImportRefusalEmptyURL
	}
	return model.ImportRefusal{Reason: out, Title: track.Title, Artist: track.Artist}
}

func (s *Service) skipRefusal(job *importJob, track model.StreamingTrack, refusal *model.ImportRefusal) {
	s.report(job, track, model.StreamingImportTrackState{Kind: "skipped", Refusal: refusal})
	job.mu.Lock()
	job.failures = append(job.failures, model.StreamingImportFailure{RemoteTrackID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, Reason: model.StreamingImportFailureRefusal, Refusal: refusal})
	job.mu.Unlock()
}

func (s *Service) importTracksDetails(ctx context.Context, sourceID string, trackIDs []string) ([]model.StreamingTrack, error) {
	var details struct {
		Items      []pluginTrack `json:"items"`
		MissingIDs []string      `json:"missing_ids"`
	}
	if err := s.source.CallSource(ctx, sourceID, "tracks.get", map[string]any{"track_ids": trackIDs}, &details); err != nil {
		return nil, err
	}
	if len(details.MissingIDs) > 0 {
		return nil, fmt.Errorf("source tracks unavailable: %s", strings.Join(details.MissingIDs, ","))
	}
	tracks, err := s.tracksFrom(ctx, sourceID, details.Items)
	if err != nil {
		return nil, err
	}
	byID := map[string]model.StreamingTrack{}
	for _, track := range tracks {
		byID[track.RemoteTrackID] = track
	}
	out := make([]model.StreamingTrack, 0, len(trackIDs))
	for _, id := range trackIDs {
		track, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("source track unavailable: %s", id)
		}
		out = append(out, track)
	}
	return out, nil
}

func (s *Service) newJob(sourceID string, items []model.StreamingTrack, playlistID *string, playlistName string) *importJob {
	s.mu.Lock()
	s.jobSeq++
	seq := s.jobSeq
	s.mu.Unlock()
	job := &importJob{sourceID: sourceID, jobID: uuid.NewString(), remotePlaylistID: playlistID, playlistName: playlistName, items: items, states: map[string]model.StreamingImportTrackState{}, phase: "running", createdSeq: seq}
	for _, item := range items {
		job.states[item.RemoteTrackID] = stateKind("queued")
	}
	s.mu.Lock()
	s.jobs[job.jobID] = job
	s.mu.Unlock()
	return job
}

func (s *Service) resolveMediaPurpose(ctx context.Context, sourceID, remoteID, purpose string) (mediaResolution, error) {
	var resolution mediaResolution
	err := s.source.CallSource(ctx, sourceID, "media.resolve", map[string]any{"track_id": remoteID, "purpose": purpose}, &resolution)
	return resolution, err
}

func (s *Service) resolveMedia(ctx context.Context, sourceID, remoteID string) (mediaResolution, error) {
	return s.resolveMediaPurpose(ctx, sourceID, remoteID, "import")
}

func sanitizeDownloadExtension(ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	if len(ext) == 0 || len(ext) > 8 {
		return "bin"
	}
	for _, c := range []byte(ext) {
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return "bin"
		}
	}
	return ext
}

func (s *Service) downloadMedia(ctx context.Context, job *importJob, track model.StreamingTrack, media resolvedMedia) (string, string, error) {
	if media.URL == "" {
		return "", "", errors.New("source returned an empty media URL")
	}
	if err := s.validateMediaRequest(job.sourceID, media.URL, media.Headers); err != nil {
		return "", "", err
	}
	client, err := s.mediaClientFor(job.sourceID)
	if err != nil {
		return "", "", err
	}
	downloadCtx, cancel := context.WithTimeout(ctx, s.importDownloadTimeout())
	defer cancel()
	job.mu.Lock()
	if job.cancelled {
		job.mu.Unlock()
		return "", "", context.Canceled
	}
	job.cancelDownload = cancel
	job.mu.Unlock()
	defer func() {
		job.mu.Lock()
		job.cancelDownload = nil
		job.mu.Unlock()
	}()
	req, err := http.NewRequestWithContext(downloadCtx, http.MethodGet, media.URL, nil)
	if err != nil {
		return "", "", err
	}
	for name, value := range media.Headers {
		req.Header.Set(name, value)
	}
	res, err := client.Do(req)
	if err != nil {
		if job.isCancelled() {
			return "", "", context.Canceled
		}
		return "", "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", "", errors.New("media upstream returned " + res.Status)
	}
	ext := sanitizeDownloadExtension(media.FileExtension)
	file, err := os.CreateTemp("", "openkara-stream-*."+ext)
	if err != nil {
		return "", "", err
	}
	path := file.Name()
	keepFile := false
	defer func() {
		if !keepFile {
			_ = file.Close()
			_ = os.Remove(path)
		}
	}()
	hash, written, total, lastPercent := sha256.New(), int64(0), res.ContentLength, -1
	buf := make([]byte, 128*1024)
	for {
		n, readErr := res.Body.Read(buf)
		if n > 0 {
			if _, err := file.Write(buf[:n]); err != nil {
				return "", "", err
			}
			hash.Write(buf[:n])
			written += int64(n)
			if written > 1024<<20 {
				return "", "", errors.New("downloaded media exceeds 1 GiB")
			}
			if total > 0 {
				if percent := int(written * 100 / total); percent != lastPercent {
					lastPercent = percent
					p := uint8(min(100, percent))
					s.report(job, track, model.StreamingImportTrackState{Kind: "downloading", Percent: &p})
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if job.isCancelled() {
				return "", "", context.Canceled
			}
			return "", "", readErr
		}
		if job.isCancelled() {
			return "", "", context.Canceled
		}
	}
	if err := file.Close(); err != nil {
		return "", "", err
	}
	keepFile = true
	return path, hex.EncodeToString(hash.Sum(nil)), nil
}

func decisionMeta(track model.StreamingTrack, path string) model.LibraryDecisionMeta {
	meta := model.LibraryDecisionMeta{Title: &track.Title, Artist: &track.Artist, Album: track.Album, DurationMS: track.DurationMS, Format: strings.TrimPrefix(filepath.Ext(path), ".")}
	if info, err := os.Stat(path); err == nil {
		meta.FileSizeBytes = uint64(info.Size())
	}
	return meta
}

func (s *Service) importFile(ctx context.Context, job *importJob, track model.StreamingTrack, path string) (string, error) {
	if s.library == nil {
		return "", errors.New("library service is not configured")
	}
	s.report(job, track, stateKind("importing"))
	result, err := s.library.ImportSongs(ctx, []string{path}, model.ImportSongsOptions{})
	if err != nil {
		return "", err
	}
	if len(result.Imported) == 0 {
		if len(result.Failed) > 0 && result.Failed[0].Error != nil {
			return "", errors.New(result.Failed[0].Error.Message)
		}
		return "", errors.New("library did not import downloaded track")
	}
	return result.Imported[0].Hash, nil
}

func identitySHA256(songID string, stored streamIdentity, ok bool) string {
	if ok && stored.SHA256 != "" {
		return stored.SHA256
	}
	return songID
}

func nullStringPtr(value sql.NullString) *string {
	if value.Valid && value.String != "" {
		return &value.String
	}
	return nil
}

func durationPtr(ms int64) *uint64 {
	if ms <= 0 {
		return nil
	}
	value := uint64(ms)
	return &value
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

func (s *Service) ensureImportPlaylist(ctx context.Context, job *importJob) string {
	job.mu.Lock()
	if job.playlistID != nil {
		id := *job.playlistID
		job.mu.Unlock()
		return id
	}
	remote, name := "", job.playlistName
	if job.remotePlaylistID != nil {
		remote = *job.remotePlaylistID
	}
	job.mu.Unlock()
	if remote == "" {
		return ""
	}
	db, _, err := s.openLibraryDatabase()
	if err != nil {
		return ""
	}
	var id string
	err = db.WithTx(ctx, func(tx *sql.Tx) error {
		var txErr error
		id, txErr = ensurePlaylistInTx(ctx, tx, job.sourceID, remote, name)
		return txErr
	})
	if err != nil {
		return ""
	}
	job.mu.Lock()
	job.playlistID = &id
	job.mu.Unlock()
	return id
}

func (s *Service) addSongToImportPlaylist(ctx context.Context, job *importJob, songID string) {
	// The song has already been committed to the library when this runs. Keep
	// the short playlist writes alive even if the import was cancelled while
	// optional metadata such as artwork was still being fetched.
	writeCtx := context.WithoutCancel(ctx)
	playlistID := s.ensureImportPlaylist(writeCtx, job)
	if playlistID == "" {
		return
	}
	db, _, err := s.openLibraryDatabase()
	if err != nil {
		return
	}
	err = db.WithTx(writeCtx, func(tx *sql.Tx) error { return addSongToPlaylistTx(writeCtx, tx, playlistID, songID) })
	if err == nil && s.hooks.LibraryChanged != nil {
		s.hooks.LibraryChanged("streaming-import-playlist")
	}
}

func (s *Service) applyImportedDetails(ctx context.Context, job *importJob, track model.StreamingTrack, songID string) {
	db, rootPath, err := s.openLibraryDatabase()
	if err != nil {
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
	s.storeImportedSongID(commitCtx, job.sourceID, track.RemoteTrackID, songID, sha)
	s.applyImportedDetails(ctx, job, track, songID)
	s.addSongToImportPlaylist(commitCtx, job, songID)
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

func (s *Service) processImportTrack(ctx context.Context, job *importJob, track model.StreamingTrack, overwrite *bool) (bool, error) {
	job.mu.Lock()
	cancelled := job.cancelled
	job.mu.Unlock()
	if cancelled {
		s.failTrack(job, track, model.StreamingImportFailureCancelled)
		return false, context.Canceled
	}
	if track.Refusal != nil {
		s.skipRefusal(job, track, track.Refusal)
		return true, nil
	}
	s.report(job, track, stateKind("downloading"))
	resolution, err := s.resolveMedia(ctx, job.sourceID, track.RemoteTrackID)
	if err != nil {
		return s.importFailure(job, track, err)
	}
	if resolution.Kind == "refusal" {
		reason := "unavailable"
		if resolution.Refusal != nil {
			reason = resolution.Refusal.Reason
		}
		refusal := refusalModel(track, reason)
		s.skipRefusal(job, track, &refusal)
		return true, nil
	}
	if resolution.Kind == "multitrack" {
		return s.importFailure(job, track, errors.New("multitrack media is available only for preview"))
	}
	if resolution.Kind != "media" || resolution.Media == nil {
		return s.importFailure(job, track, errors.New("source returned invalid media resolution"))
	}
	path, sha, err := s.downloadMedia(ctx, job, track, *resolution.Media)
	if err != nil {
		return s.importFailure(job, track, err)
	}
	return s.processDownloadedImport(ctx, job, track, path, sha, overwrite)
}

func (s *Service) runJob(ctx context.Context, job *importJob, start int, overwrite *bool) (model.StreamingImportProgress, error) {
	jobCtx, cancelJob := context.WithCancel(ctx)
	defer cancelJob()
	job.mu.Lock()
	if job.cancelled {
		job.mu.Unlock()
		cancelJob()
	} else {
		job.cancelJob = cancelJob
		job.mu.Unlock()
	}
	defer func() {
		job.mu.Lock()
		job.cancelJob = nil
		job.mu.Unlock()
	}()
	if start == 0 {
		_ = s.ensureImportPlaylist(jobCtx, job)
	}
	for i := start; i < len(job.items); i++ {
		if job.isCancelled() {
			break
		}
		cont, err := s.processImportTrack(jobCtx, job, job.items[i], overwrite)
		if err != nil {
			if errors.Is(err, context.Canceled) || job.isCancelled() {
				break
			}
			job.mu.Lock()
			job.phase = "completed"
			job.mu.Unlock()
			return s.progress(job, model.StreamingImportCompleted), err
		}
		if !cont {
			return s.progress(job, model.StreamingImportAwaitingDecision), nil
		}
		overwrite = nil
	}
	job.mu.Lock()
	job.phase = "completed"
	job.mu.Unlock()
	progress := s.progress(job, model.StreamingImportCompleted)
	if s.hooks.ImportComplete != nil {
		s.hooks.ImportComplete(progress)
	}
	return progress, nil
}

func (s *Service) progress(job *importJob, status model.StreamingImportStatus) model.StreamingImportProgress {
	job.mu.Lock()
	defer job.mu.Unlock()
	out := model.StreamingImportProgress{SourceID: job.sourceID, Status: status, ImportedSongIDs: append([]string(nil), job.importedIDs...), Failed: append([]model.StreamingImportFailure(nil), job.failures...), PlaylistID: job.playlistID}
	if job.paused != nil && status == model.StreamingImportAwaitingDecision {
		conflict := job.paused.prompt
		out.Conflict = &conflict
	}
	return out
}

func (s *Service) ImportTracks(ctx context.Context, sourceID string, trackIDs []string) (model.StreamingImportProgress, error) {
	items, err := s.importTracksDetails(ctx, sourceID, trackIDs)
	if err != nil {
		return model.StreamingImportProgress{}, err
	}
	return s.runJob(ctx, s.newJob(sourceID, items, nil, ""), 0, nil)
}

func (s *Service) ImportPlaylist(ctx context.Context, sourceID, playlistID string) (model.StreamingImportProgress, error) {
	var ids []string
	var cursor *string
	playlistName := playlistID
	for {
		detail, err := s.Playlist(ctx, sourceID, playlistID, cursor)
		if err != nil {
			return model.StreamingImportProgress{}, err
		}
		playlistName = detail.Name
		for _, track := range detail.Tracks {
			ids = append(ids, track.RemoteTrackID)
		}
		if detail.NextCursor == nil {
			break
		}
		cursor = detail.NextCursor
	}
	items, err := s.importTracksDetails(ctx, sourceID, ids)
	if err != nil {
		return model.StreamingImportProgress{}, err
	}
	return s.runJob(ctx, s.newJob(sourceID, items, &playlistID, playlistName), 0, nil)
}

func snapshotImportJob(job *importJob) model.StreamingImportJob {
	job.mu.Lock()
	defer job.mu.Unlock()
	tracks := make([]model.StreamingImportTrackSnapshot, len(job.items))
	for i, track := range job.items {
		tracks[i] = model.StreamingImportTrackSnapshot{RemoteTrackID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, State: job.states[track.RemoteTrackID]}
	}
	return model.StreamingImportJob{SourceID: job.sourceID, JobID: job.jobID, Phase: job.phase, Completed: job.completed, Total: uint32(len(job.items)), Tracks: tracks}
}

func (s *Service) CurrentImportStatus(ctx context.Context) (*model.StreamingImportJob, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	jobs := make([]*importJob, 0, len(s.jobs))
	for _, job := range s.jobs {
		jobs = append(jobs, job)
	}
	s.mu.Unlock()
	var selected *importJob
	var selectedSeq uint64
	selectedActive := false
	for _, job := range jobs {
		job.mu.Lock()
		phase, seq := job.phase, job.createdSeq
		job.mu.Unlock()
		active := phase != "completed"
		if selected == nil || active && !selectedActive || active == selectedActive && seq > selectedSeq {
			selected, selectedSeq, selectedActive = job, seq, active
		}
	}
	if selected == nil {
		return nil, nil
	}
	snapshot := snapshotImportJob(selected)
	return &snapshot, nil
}

func (s *Service) PlaylistLibraryID(ctx context.Context, sourceID, remotePlaylistID string) (*string, error) {
	db, _, err := s.openLibraryDatabase()
	if err != nil {
		return nil, err
	}
	playlistID, ok, err := lookupPlaylistOrigin(ctx, db, sourceID, remotePlaylistID)
	if err != nil || !ok {
		return nil, err
	}
	return &playlistID, nil
}

func (s *Service) importJobFor(sourceID, jobID string) (*importJob, error) {
	s.mu.Lock()
	job := s.jobs[jobID]
	s.mu.Unlock()
	if job == nil || job.sourceID != sourceID {
		return nil, errors.New("import job not found")
	}
	return job, nil
}

func (s *Service) CancelImport(ctx context.Context, sourceID, jobID string) error {
	job, err := s.importJobFor(sourceID, jobID)
	if err != nil {
		return err
	}
	job.mu.Lock()
	job.cancelled = true
	cancelJob := job.cancelJob
	cancelDownload := job.cancelDownload
	if job.paused != nil {
		_ = os.Remove(job.paused.path)
		job.paused = nil
	}
	job.mu.Unlock()
	if cancelDownload != nil {
		cancelDownload()
	}
	if cancelJob != nil {
		cancelJob()
	}
	return nil
}

func (s *Service) ResolveImportConflict(ctx context.Context, sourceID, jobID string, overwrite bool) (model.StreamingImportProgress, error) {
	job, err := s.importJobFor(sourceID, jobID)
	if err != nil {
		return model.StreamingImportProgress{}, err
	}
	job.mu.Lock()
	paused := job.paused
	if paused == nil {
		job.mu.Unlock()
		return model.StreamingImportProgress{}, errors.New("import job is not awaiting a decision")
	}
	job.paused = nil
	job.phase = "running"
	job.mu.Unlock()
	index := 0
	for i, item := range job.items {
		if item.RemoteTrackID == paused.track.RemoteTrackID {
			index = i
			break
		}
	}
	cont, err := s.processDownloadedImport(ctx, job, paused.track, paused.path, paused.sha256, &overwrite)
	if err != nil {
		return s.progress(job, model.StreamingImportCompleted), err
	}
	if !cont {
		return s.progress(job, model.StreamingImportAwaitingDecision), nil
	}
	return s.runJob(ctx, job, index+1, nil)
}

var errLibraryDatabaseUnavailable = errors.New("active library database is unavailable")

type sqlExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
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

func lookupPlaylistOrigin(ctx context.Context, q sqlExecutor, sourceID, remotePlaylistID string) (string, bool, error) {
	return lookupOne(ctx, q, `SELECT playlist_id FROM playlist_origin_stamps WHERE source=? AND remote_playlist_id=?`, sourceID, remotePlaylistID)
}

func ensurePlaylistInTx(ctx context.Context, tx *sql.Tx, sourceID, remotePlaylistID, name string) (string, error) {
	if existing, ok, err := lookupPlaylistOrigin(ctx, tx, sourceID, remotePlaylistID); err != nil || ok {
		return existing, err
	}
	if name == "" {
		name = "Streaming playlist"
	}
	now, playlistID := time.Now().Unix(), uuid.NewString()
	if _, err := tx.ExecContext(ctx, `INSERT INTO playlists(id,name,created_at,updated_at,sort_order) VALUES(?,?,?,?,0)`, playlistID, name, now, now); err != nil {
		return "", err
	}
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO playlist_origin_stamps(source,remote_playlist_id,playlist_id) VALUES(?,?,?)`, sourceID, remotePlaylistID, playlistID)
	return playlistID, err
}

func addSongToPlaylistTx(ctx context.Context, tx *sql.Tx, playlistID, songID string) error {
	var maxSort sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX(sort_order) FROM playlist_songs WHERE playlist_id=?`, playlistID).Scan(&maxSort); err != nil {
		return err
	}
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO playlist_songs(playlist_id,song_hash,added_at,sort_order) VALUES(?,?,?,?)`, playlistID, songID, now, maxSort.Int64+1); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE playlists SET updated_at=? WHERE id=?`, now, playlistID)
	return err
}

func storePlayableMatch(ctx context.Context, q sqlExecutor, sourceID, remoteTrackID string, target model.PlayableMatchTarget) error {
	_, err := q.ExecContext(ctx, `INSERT OR REPLACE INTO playable_matches(source,remote_track_id,match_source,match_remote_track_id,matched_at_ms) VALUES(?,?,?,?,?)`, sourceID, remoteTrackID, target.SourceID, target.RemoteTrackID, time.Now().UnixMilli())
	return err
}
