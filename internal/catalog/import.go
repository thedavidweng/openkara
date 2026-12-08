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
	"github.com/thedavidweng/openkara/internal/events"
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
	paused           *pausedImport
	failures         []model.StreamingImportFailure
	importedIDs      []string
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
	Media *resolvedMedia `json:"media"`
}

func stateKind(kind string) model.StreamingImportTrackState {
	return model.StreamingImportTrackState{Kind: kind}
}

func (j *importJob) snapshot() model.StreamingImportJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	tracks := make([]model.StreamingImportTrackSnapshot, 0, len(j.items))
	for _, item := range j.items {
		state := j.states[item.RemoteTrackID]
		if state.Kind == "" {
			state = stateKind("queued")
		}
		tracks = append(tracks, model.StreamingImportTrackSnapshot{RemoteTrackID: item.RemoteTrackID, Title: item.Title, Artist: item.Artist, State: state})
	}
	return model.StreamingImportJob{SourceID: j.sourceID, JobID: j.jobID, Phase: j.phase, Completed: j.completed, Total: uint32(len(j.items)), Tracks: tracks}
}

func (s *Service) report(job *importJob, track model.StreamingTrack, state model.StreamingImportTrackState) {
	job.mu.Lock()
	old := job.states[track.RemoteTrackID]
	terminalOld := old.Kind == "imported" || old.Kind == "skipped" || old.Kind == "failed"
	terminalNew := state.Kind == "imported" || state.Kind == "skipped" || state.Kind == "failed"
	job.states[track.RemoteTrackID] = state
	if terminalNew && !terminalOld {
		job.completed++
	}
	completed, total := job.completed, uint32(len(job.items))
	job.mu.Unlock()
	if s.bus != nil {
		events.Publish(s.bus, events.StreamingImportProgress, model.StreamingImportEvent{SourceID: job.sourceID, JobID: job.jobID, RemoteTrackID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, State: state, Completed: completed, Total: total})
	}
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

func (s *Service) importTracksDetails(ctx context.Context, sourceID string, trackIDs []string) ([]model.StreamingTrack, error) {
	missing := make([]string, 0)
	byID := map[string]model.StreamingTrack{}
	for _, id := range trackIDs {
		if track, ok := s.tracks.Get(sourceID, id); ok {
			byID[id] = track
		} else {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		var details struct {
			Items      []pluginTrack `json:"items"`
			MissingIDs []string      `json:"missing_ids"`
		}
		if err := s.source.CallSource(ctx, sourceID, "tracks.get", map[string]any{"track_ids": missing}, &details); err != nil {
			return nil, err
		}
		tracks, err := s.tracksFrom(ctx, sourceID, details.Items)
		if err != nil {
			return nil, err
		}
		for _, track := range tracks {
			byID[track.RemoteTrackID] = track
		}
		if len(details.MissingIDs) > 0 {
			return nil, fmt.Errorf("source tracks unavailable: %s", strings.Join(details.MissingIDs, ","))
		}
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
	job := &importJob{sourceID: sourceID, jobID: uuid.NewString(), remotePlaylistID: playlistID, playlistName: playlistName, items: items, states: map[string]model.StreamingImportTrackState{}, phase: "running"}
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

func (s *Service) downloadMedia(ctx context.Context, job *importJob, track model.StreamingTrack, media resolvedMedia) (string, string, error) {
	if media.URL == "" {
		return "", "", errors.New("source returned an empty media URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, media.URL, nil)
	if err != nil {
		return "", "", err
	}
	for name, value := range media.Headers {
		req.Header.Set(name, value)
	}
	res, err := s.http.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", "", errors.New("media upstream returned " + res.Status)
	}
	ext := strings.TrimPrefix(media.FileExtension, ".")
	if ext == "" {
		ext = "bin"
	}
	path := filepath.Join(os.TempDir(), "openkara-stream-"+job.jobID+"-"+track.RemoteTrackID+"."+ext)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", "", err
	}
	hash := sha256.New()
	var written int64
	buf := make([]byte, 128*1024)
	total := res.ContentLength
	lastPercent := -1
	for {
		n, readErr := res.Body.Read(buf)
		if n > 0 {
			if _, err := file.Write(buf[:n]); err != nil {
				file.Close()
				return "", "", err
			}
			hash.Write(buf[:n])
			written += int64(n)
			if written > 1024<<20 {
				file.Close()
				return "", "", errors.New("downloaded media exceeds 1 GiB")
			}
			if total > 0 {
				percent := int(written * 100 / total)
				if percent != lastPercent {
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
			file.Close()
			return "", "", readErr
		}
		job.mu.Lock()
		cancelled := job.cancelled
		job.mu.Unlock()
		if cancelled {
			file.Close()
			return "", "", context.Canceled
		}
	}
	if err := file.Close(); err != nil {
		return "", "", err
	}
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

func (s *Service) libraryDecisionMeta(ctx context.Context, songID string, incoming model.LibraryDecisionMeta) model.LibraryDecisionMeta {
	if db, root, err := s.openLibraryDatabase(); err == nil {
		var title, artist, album, ext, filePath sql.NullString
		var duration sql.NullInt64
		row := db.QueryRowContext(ctx, `SELECT title,artist,album,duration_ms,original_extension,file_path FROM songs WHERE hash=?`, songID)
		if scanErr := row.Scan(&title, &artist, &album, &duration, &ext, &filePath); scanErr == nil {
			meta := model.LibraryDecisionMeta{Format: ext.String, DurationMS: nil}
			if title.Valid && title.String != "" {
				meta.Title = &title.String
			}
			if artist.Valid && artist.String != "" {
				meta.Artist = &artist.String
			}
			if album.Valid && album.String != "" {
				value := album.String
				meta.Album = &value
			}
			if duration.Valid {
				value := uint64(duration.Int64)
				meta.DurationMS = &value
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

func durationPtr(ms int64) *uint64 {
	if ms <= 0 {
		return nil
	}
	value := uint64(ms)
	return &value
}

func (s *Service) songWithHash(ctx context.Context, sha string) (string, bool) {
	if s.library == nil {
		return "", false
	}
	songs, err := s.library.ListSongs(ctx)
	if err != nil {
		return "", false
	}
	for _, song := range songs {
		if song.Hash == sha {
			return sha, true
		}
	}
	return "", false
}

func (s *Service) ensureImportPlaylist(ctx context.Context, job *importJob) string {
	job.mu.Lock()
	if job.playlistID != nil {
		id := *job.playlistID
		job.mu.Unlock()
		return id
	}
	remote := ""
	if job.remotePlaylistID != nil {
		remote = *job.remotePlaylistID
	}
	name := job.playlistName
	job.mu.Unlock()
	if remote == "" {
		return ""
	}
	db, _, err := s.openLibraryDatabase()
	if err != nil {
		return ""
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ""
	}
	id, err := ensurePlaylistInTx(ctx, tx, job.sourceID, remote, name)
	if err == nil {
		err = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	if err != nil {
		return ""
	}
	job.mu.Lock()
	job.playlistID = &id
	job.mu.Unlock()
	return id
}

func (s *Service) addSongToImportPlaylist(ctx context.Context, job *importJob, songID string) {
	playlistID := s.ensureImportPlaylist(ctx, job)
	if playlistID == "" {
		return
	}
	db, _, err := s.openLibraryDatabase()
	if err != nil {
		return
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	if err = addSongToPlaylistTx(ctx, tx, playlistID, songID); err == nil {
		err = tx.Commit()
	} else {
		_ = tx.Rollback()
	}
	if err == nil && s.bus != nil {
		events.Publish(s.bus, events.LibraryUpdated, events.LibraryUpdatedEvent{Reason: "streaming-import-playlist"})
	}
}

func (s *Service) applyImportedDetails(ctx context.Context, job *importJob, track model.StreamingTrack, songID string) {
	db, _, err := s.openLibraryDatabase()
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
	var title, artist, album sql.NullString
	var cover any
	_ = db.QueryRowContext(ctx, `SELECT title,artist,album,cover_art FROM songs WHERE hash=?`, songID).Scan(&title, &artist, &album, &cover)
	sets := []string{}
	args := []any{}
	if (!title.Valid || title.String == "") && track.Title != "" {
		sets = append(sets, "title=?")
		args = append(args, track.Title)
	}
	if (!artist.Valid || artist.String == "") && track.Artist != "" {
		sets = append(sets, "artist=?")
		args = append(args, track.Artist)
	}
	if (!album.Valid || album.String == "") && track.Album != nil && *track.Album != "" {
		sets = append(sets, "album=?")
		args = append(args, *track.Album)
	}
	if len(sets) > 0 {
		args = append(args, songID)
		_, _ = db.ExecContext(ctx, `UPDATE songs SET `+strings.Join(sets, ",")+` WHERE hash=?`, args...)
	}
	if cover == nil && track.CoverURL != nil {
		if data, _, artErr := s.artwork.Load(ctx, *track.CoverURL); artErr == nil && len(data) > 0 {
			_, _ = db.ExecContext(ctx, `UPDATE songs SET cover_art=? WHERE hash=? AND cover_art IS NULL`, data, songID)
		}
	}
	// Preserve manual/sidecar lyrics. Otherwise cache the source's timed lyrics
	// so a streaming import does not silently lose singable text.
	var protected int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(1) FROM lyrics WHERE song_hash=? AND (source IN ('manual','manual_ttml','manual_lys') OR source LIKE 'sidecar%')`, songID).Scan(&protected)
	if protected == 0 {
		if raw, lyricErr := s.Lyrics(ctx, job.sourceID, track.RemoteTrackID); lyricErr == nil && strings.TrimSpace(raw) != "" {
			source := model.StreamingLyricsSource(job.sourceID)
			if lyricslib.AcceptsAsTimed(source, raw) {
				_, _ = db.ExecContext(ctx, `INSERT OR REPLACE INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at) VALUES(?,?,?,?,?,NULL)`, songID, raw, string(source), lyricslib.OffsetMSForRaw(raw), timeNowUnix())
			}
		}
	}
}

func timeNowUnix() int64 { return time.Now().Unix() }

type oldSongLayout struct {
	filePath sql.NullString
}

func (s *Service) replaceExistingSong(ctx context.Context, job *importJob, track model.StreamingTrack, existing streamIdentity, path, sha string) (string, error) {
	oldID := existing.SongID
	db, root, dbErr := s.openLibraryDatabase()
	var old oldSongLayout
	if dbErr == nil {
		_ = db.QueryRowContext(ctx, `SELECT file_path FROM songs WHERE hash=?`, oldID).Scan(&old.filePath)
	}
	newID, err := s.importFile(ctx, job, track, path)
	if err != nil {
		if dbErr == nil {
		}
		return "", err
	}
	if newID == oldID {
		if dbErr == nil {
		}
		return newID, nil
	}
	if dbErr == nil {
		tx, err := db.BeginTx(ctx, nil)
		if err == nil {
			// Keep playlist membership and every lyric (manual lyrics included), then
			// remove the old row and derived rows in the same transaction.
			stmts := []struct {
				query string
				args  []any
			}{
				{`INSERT OR REPLACE INTO lyrics(song_hash,lrc,source,offset_ms,fetched_at,word_timed_checked_at) SELECT ?,lrc,source,offset_ms,fetched_at,word_timed_checked_at FROM lyrics WHERE song_hash=?`, []any{newID, oldID}},
				{`UPDATE OR IGNORE playlist_songs SET song_hash=? WHERE song_hash=?`, []any{newID, oldID}},
				{`DELETE FROM playlist_songs WHERE song_hash=?`, []any{oldID}},
				{`DELETE FROM waveforms WHERE song_hash=?`, []any{oldID}},
				{`DELETE FROM stems WHERE song_hash=?`, []any{oldID}},
				{`DELETE FROM lyrics WHERE song_hash=?`, []any{oldID}},
				{`DELETE FROM streaming_track_identities WHERE song_hash=?`, []any{oldID}},
				{`DELETE FROM songs WHERE hash=?`, []any{oldID}},
			}
			for _, stmt := range stmts {
				if _, err = tx.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
					break
				}
			}
			if err == nil {
				err = tx.Commit()
			} else {
				_ = tx.Rollback()
			}
		}
		if err != nil {
			return "", err
		}
		if root != "" {
			if old.filePath.Valid && old.filePath.String != "" {
				_ = os.Remove(filepath.Join(root, filepath.FromSlash(old.filePath.String)))
			}
			_ = os.RemoveAll(filepath.Join(root, "stems", oldID))
		}
		return newID, nil
	}
	if deleter, ok := s.library.(interface {
		DeleteSongs(context.Context, []string) error
	}); ok {
		_ = deleter.DeleteSongs(ctx, []string{oldID})
	}
	return newID, nil
}

func (s *Service) finishImportedTrack(ctx context.Context, job *importJob, track model.StreamingTrack, songID, sha string) (bool, error) {
	s.storeImportedSongID(ctx, job.sourceID, track.RemoteTrackID, songID, sha)
	s.applyImportedDetails(ctx, job, track, songID)
	s.addSongToImportPlaylist(ctx, job, songID)
	s.report(job, track, model.StreamingImportTrackState{Kind: "imported", SongID: songID})
	job.mu.Lock()
	job.importedIDs = append(job.importedIDs, songID)
	job.mu.Unlock()
	return true, nil
}

func (s *Service) processDownloadedImport(ctx context.Context, job *importJob, track model.StreamingTrack, path, sha string, overwrite *bool) (bool, error) {
	identityKey := key(job.sourceID, track.RemoteTrackID)
	s.mu.Lock()
	stored, memoryIdentity := s.identities[identityKey]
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
			libraryMeta := s.libraryDecisionMeta(ctx, existingID, incoming)
			prompt := model.ImportConflictPrompt{SourceID: job.sourceID, RemoteTrackID: track.RemoteTrackID, Library: libraryMeta, Incoming: incoming}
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
			reason := model.StreamingImportFailureImportFailed
			s.report(job, track, model.StreamingImportTrackState{Kind: "failed", Reason: &reason})
			return true, err
		}
		return s.finishImportedTrack(ctx, job, track, songID, sha)
	}
	songID, err := s.importFile(ctx, job, track, path)
	_ = os.Remove(path)
	if err != nil {
		reason := model.StreamingImportFailureImportFailed
		s.report(job, track, model.StreamingImportTrackState{Kind: "failed", Reason: &reason})
		return true, err
	}
	return s.finishImportedTrack(ctx, job, track, songID, sha)
}

func (s *Service) processImportTrack(ctx context.Context, job *importJob, track model.StreamingTrack, overwrite *bool) (bool, error) {
	job.mu.Lock()
	if job.cancelled {
		job.mu.Unlock()
		reason := model.StreamingImportFailureCancelled
		s.report(job, track, model.StreamingImportTrackState{Kind: "failed", Reason: &reason})
		return false, context.Canceled
	}
	job.mu.Unlock()
	if track.Refusal != nil {
		s.report(job, track, model.StreamingImportTrackState{Kind: "skipped", Refusal: track.Refusal})
		job.mu.Lock()
		job.failures = append(job.failures, model.StreamingImportFailure{RemoteTrackID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, Reason: model.StreamingImportFailureRefusal, Refusal: track.Refusal})
		job.mu.Unlock()
		return true, nil
	}
	s.report(job, track, stateKind("downloading"))
	resolution, err := s.resolveMedia(ctx, job.sourceID, track.RemoteTrackID)
	if err != nil {
		reason := model.StreamingImportFailureImportFailed
		s.report(job, track, model.StreamingImportTrackState{Kind: "failed", Reason: &reason})
		return true, err
	}
	if resolution.Kind == "refusal" {
		reason := "unavailable"
		if resolution.Refusal != nil {
			reason = resolution.Refusal.Reason
		}
		refusal := refusalModel(track, reason)
		s.report(job, track, model.StreamingImportTrackState{Kind: "skipped", Refusal: &refusal})
		job.mu.Lock()
		job.failures = append(job.failures, model.StreamingImportFailure{RemoteTrackID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, Reason: model.StreamingImportFailureRefusal, Refusal: &refusal})
		job.mu.Unlock()
		return true, nil
	}
	if resolution.Kind != "media" || resolution.Media == nil {
		reason := model.StreamingImportFailureImportFailed
		s.report(job, track, model.StreamingImportTrackState{Kind: "failed", Reason: &reason})
		return true, errors.New("source returned invalid media resolution")
	}
	path, sha, err := s.downloadMedia(ctx, job, track, *resolution.Media)
	if err != nil {
		reason := model.StreamingImportFailureImportFailed
		if errors.Is(err, context.Canceled) {
			reason = model.StreamingImportFailureCancelled
		}
		s.report(job, track, model.StreamingImportTrackState{Kind: "failed", Reason: &reason})
		return true, err
	}
	return s.processDownloadedImport(ctx, job, track, path, sha, overwrite)
}

func (s *Service) runJob(ctx context.Context, job *importJob, start int, overwrite *bool) (model.StreamingImportProgress, error) {
	if start == 0 {
		_ = s.ensureImportPlaylist(ctx, job)
	}
	for i := start; i < len(job.items); i++ {
		job.mu.Lock()
		if job.cancelled {
			job.mu.Unlock()
			break
		}
		job.mu.Unlock()
		cont, err := s.processImportTrack(ctx, job, job.items[i], overwrite)
		if err != nil && !errors.Is(err, context.Canceled) {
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
	if s.bus != nil {
		events.Publish(s.bus, events.StreamingImportComplete, progress)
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
	job := s.newJob(sourceID, items, nil, "")
	return s.runJob(ctx, job, 0, nil)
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
	job := s.newJob(sourceID, items, &playlistID, playlistName)
	return s.runJob(ctx, job, 0, nil)
}

func (s *Service) ImportJob(ctx context.Context, sourceID, jobID string) (model.StreamingImportJob, error) {
	s.mu.Lock()
	job := s.jobs[jobID]
	s.mu.Unlock()
	if job == nil || job.sourceID != sourceID {
		return model.StreamingImportJob{}, errors.New("import job not found")
	}
	return job.snapshot(), nil
}

func (s *Service) CancelImport(ctx context.Context, sourceID, jobID string) error {
	s.mu.Lock()
	job := s.jobs[jobID]
	s.mu.Unlock()
	if job == nil || job.sourceID != sourceID {
		return errors.New("import job not found")
	}
	job.mu.Lock()
	job.cancelled = true
	if job.paused != nil {
		_ = os.Remove(job.paused.path)
		job.paused = nil
	}
	job.mu.Unlock()
	return nil
}

func (s *Service) ResolveImportConflict(ctx context.Context, sourceID, jobID string, overwrite bool) (model.StreamingImportProgress, error) {
	s.mu.Lock()
	job := s.jobs[jobID]
	s.mu.Unlock()
	if job == nil || job.sourceID != sourceID {
		return model.StreamingImportProgress{}, errors.New("import job not found")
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
