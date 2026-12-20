package catalog

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/google/uuid"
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
		if db, _, err := s.openLibraryDatabase(); err == nil {
			_, _ = s.ensureImportPlaylist(jobCtx, db, job)
		}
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
