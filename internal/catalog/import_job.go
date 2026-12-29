package catalog

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/thedavidweng/openkara/internal/model"
)

const (
	importFetchWorkers    = 4
	importCommitBatchSize = 8
	importMaxInFlight     = importCommitBatchSize + importFetchWorkers
	// maxTrackDetailIDs is the protocol's bound on one tracks.get call.
	maxTrackDetailIDs = 100
)

type importJob struct {
	// run is held by the goroutine consuming the pipeline.
	run sync.Mutex
	// ctx outlives the calls that drive the job, so downloads continue while it
	// is paused on a conflict.
	ctx    context.Context
	cancel context.CancelFunc
	// pipeline and next belong to the holder of run, or to whoever took paused.
	pipeline *importPipeline
	next     int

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
	paused           *model.ImportConflictPrompt
	failures         []model.StreamingImportFailure
	importedIDs      []string
	createdSeq       uint64
}

func (j *importJob) isCancelled() bool { return j.ctx.Err() != nil }

// importPipeline downloads tracks ahead of the consumer. A slot is held from
// dispatch until the track's temp file is gone, which bounds the prefetch.
type importPipeline struct {
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	slots   chan struct{}
	results []chan fetchedImportTrack
	batch   []fetchedImportTrack
}

func (s *Service) startImportPipeline(job *importJob, fetchDetails bool) *importPipeline {
	ctx, cancel := context.WithCancel(job.ctx)
	p := &importPipeline{cancel: cancel, slots: make(chan struct{}, importMaxInFlight), results: make([]chan fetchedImportTrack, len(job.items))}
	for i := range p.results {
		p.results[i] = make(chan fetchedImportTrack, 1)
	}
	tasks := make(chan int)
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		defer close(tasks)
		for i := range job.items {
			select {
			case p.slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			select {
			case tasks <- i:
			case <-ctx.Done():
				return
			}
		}
	}()
	for range min(importFetchWorkers, len(job.items)) {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			for i := range tasks {
				p.results[i] <- s.fetchImportTrack(ctx, job, job.items[i], fetchDetails)
			}
		}()
	}
	return p
}

// stop ends the downloads and removes every file the consumer has not taken.
func (p *importPipeline) stop() {
	p.cancel()
	p.wg.Wait()
	for _, result := range p.results {
		select {
		case item := <-result:
			if item.path != "" {
				_ = os.Remove(item.path)
			}
		default:
		}
	}
}

func stateKind(kind string) model.StreamingImportTrackState {
	return model.StreamingImportTrackState{Kind: kind}
}

func terminalState(kind string) bool {
	return kind == "imported" || kind == "skipped" || kind == "failed"
}

func (s *Service) report(job *importJob, track model.StreamingTrack, state model.StreamingImportTrackState) {
	job.mu.Lock()
	finished := terminalState(job.states[track.RemoteTrackID].Kind)
	if finished && !terminalState(state.Kind) {
		// A download can still report progress after its track was cancelled.
		job.mu.Unlock()
		return
	}
	if !finished && terminalState(state.Kind) {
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
	case "sign_in_required":
		out = model.ImportRefusalSignInRequired
	case "unsupported_codec":
		out = model.ImportRefusalUnsupportedCodec
	case "region_unavailable":
		out = model.ImportRefusalRegionUnavailable
	case "entitlement_unavailable":
		out = model.ImportRefusalEntitlementUnavailable
	}
	return model.ImportRefusal{Reason: out, Title: track.Title, Artist: track.Artist}
}

func (s *Service) skipRefusal(job *importJob, track model.StreamingTrack, refusal *model.ImportRefusal) {
	s.report(job, track, model.StreamingImportTrackState{Kind: "skipped", Refusal: refusal})
	job.mu.Lock()
	job.failures = append(job.failures, model.StreamingImportFailure{RemoteTrackID: track.RemoteTrackID, Title: track.Title, Artist: track.Artist, Reason: model.StreamingImportFailureRefusal, Refusal: refusal})
	job.mu.Unlock()
}

// importTracksDetails returns the tracks in the requested order. It asks the
// source only for tracks that no earlier listing has described.
func (s *Service) importTracksDetails(ctx context.Context, sourceID string, trackIDs []string) ([]model.StreamingTrack, error) {
	byID := map[string]model.StreamingTrack{}
	var unknown []string
	s.mu.Lock()
	for _, id := range trackIDs {
		if track, ok := s.trackCache[key(sourceID, id)]; ok {
			byID[id] = track
		} else {
			unknown = append(unknown, id)
		}
	}
	s.mu.Unlock()
	for ids := range slices.Chunk(unknown, maxTrackDetailIDs) {
		var details struct {
			Items      []pluginTrack `json:"items"`
			MissingIDs []string      `json:"missing_ids"`
		}
		if err := s.source.CallSource(ctx, sourceID, "tracks.get", map[string]any{"track_ids": ids}, &details); err != nil {
			return nil, err
		}
		if len(details.MissingIDs) > 0 {
			return nil, fmt.Errorf("source tracks unavailable: %s", strings.Join(details.MissingIDs, ","))
		}
		tracks, err := s.tracksFrom(ctx, sourceID, details.Items)
		if err != nil {
			return nil, err
		}
		for _, track := range tracks {
			byID[track.RemoteTrackID] = track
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
	s.mu.Lock()
	s.jobSeq++
	seq := s.jobSeq
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	job := &importJob{
		ctx:              ctx,
		cancel:           cancel,
		sourceID:         sourceID,
		jobID:            uuid.NewString(),
		remotePlaylistID: playlistID,
		playlistName:     playlistName,
		items:            items,
		states:           map[string]model.StreamingImportTrackState{},
		phase:            "running",
		createdSeq:       seq,
	}
	for _, item := range items {
		job.states[item.RemoteTrackID] = stateKind("queued")
	}
	s.mu.Lock()
	s.jobs[job.jobID] = job
	s.mu.Unlock()
	return job
}

// runJob drives the job until it ends or pauses on a conflict. The caller holds
// job.run. overwrite answers the conflict the job was paused on.
func (s *Service) runJob(ctx context.Context, job *importJob, overwrite *bool) (model.StreamingImportProgress, error) {
	defer context.AfterFunc(ctx, job.cancel)()
	if job.pipeline == nil {
		db, _, err := s.openLibraryDatabase()
		hasDB := err == nil && db != nil
		if hasDB {
			_, _ = s.ensureImportPlaylist(job.ctx, db, job)
		}
		job.pipeline = s.startImportPipeline(job, hasDB)
	}

	prompt, err := s.consumeImports(job, overwrite)
	if prompt != nil {
		job.mu.Lock()
		// CancelImport cancels under mu, so a cancelled job never pauses.
		paused := !job.isCancelled()
		if paused {
			job.paused = prompt
			job.phase = "awaiting_decision"
		}
		job.mu.Unlock()
		if paused {
			return s.progress(job, model.StreamingImportAwaitingDecision), nil
		}
	}

	job.pipeline.stop()
	if flushErr := s.flushImports(job); err == nil {
		err = flushErr
	}
	cancelled := job.isCancelled() || errors.Is(err, context.Canceled)
	s.endJob(job)
	progress := s.progress(job, model.StreamingImportCompleted)
	if s.hooks.ImportComplete != nil {
		s.hooks.ImportComplete(progress)
	}
	if cancelled {
		return progress, nil
	}
	return progress, err
}

// consumeImports takes fetched tracks in playlist order. It returns a prompt
// when the next track needs the user's decision.
func (s *Service) consumeImports(job *importJob, overwrite *bool) (*model.ImportConflictPrompt, error) {
	p := job.pipeline
	for job.next < len(job.items) {
		if err := job.ctx.Err(); err != nil {
			s.failTrack(job, job.items[job.next], model.StreamingImportFailureCancelled)
			return nil, err
		}
		var item fetchedImportTrack
		select {
		case item = <-p.results[job.next]:
		case <-job.ctx.Done():
			item = fetchedImportTrack{track: job.items[job.next], err: job.ctx.Err()}
		}
		switch {
		case item.refusal != nil:
			s.skipRefusal(job, item.track, item.refusal)
			<-p.slots
		case item.err != nil:
			s.failTrack(job, item.track, failureReason(job, item.err))
			return nil, item.err
		default:
			prompt, err := s.admitImport(job, item, overwrite)
			if prompt != nil {
				// Keeps its slot and file until the answer.
				p.results[job.next] <- item
				return prompt, nil
			}
			if err != nil {
				_ = os.Remove(item.path)
				return nil, err
			}
		}
		overwrite = nil
		job.next++
		if len(p.batch) >= importCommitBatchSize {
			if err := s.flushImports(job); err != nil {
				return nil, err
			}
		}
	}
	return nil, nil
}

// endJob stops the downloads, returns unfinished tracks to the queue and marks
// the job completed.
func (s *Service) endJob(job *importJob) {
	job.cancel()
	job.pipeline.stop()
	job.mu.Lock()
	defer job.mu.Unlock()
	for id, state := range job.states {
		if !terminalState(state.Kind) {
			job.states[id] = stateKind("queued")
		}
	}
	job.phase = "completed"
}

func (s *Service) progress(job *importJob, status model.StreamingImportStatus) model.StreamingImportProgress {
	job.mu.Lock()
	defer job.mu.Unlock()
	out := model.StreamingImportProgress{SourceID: job.sourceID, JobID: job.jobID, Status: status, ImportedSongIDs: append([]string(nil), job.importedIDs...), Failed: append([]model.StreamingImportFailure(nil), job.failures...), PlaylistID: job.playlistID}
	if job.paused != nil && status == model.StreamingImportAwaitingDecision {
		conflict := *job.paused
		out.Conflict = &conflict
	}
	return out
}

func (s *Service) ImportTracks(ctx context.Context, sourceID string, trackIDs []string) (model.StreamingImportProgress, error) {
	items, err := s.importTracksDetails(ctx, sourceID, trackIDs)
	if err != nil {
		return model.StreamingImportProgress{}, err
	}
	return s.startJob(ctx, s.newJob(sourceID, items, nil, ""))
}

func (s *Service) ImportPlaylist(ctx context.Context, sourceID, playlistID string) (model.StreamingImportProgress, error) {
	var items []model.StreamingTrack
	var cursor *string
	playlistName := playlistID
	for {
		detail, err := s.Playlist(ctx, sourceID, playlistID, cursor)
		if err != nil {
			return model.StreamingImportProgress{}, err
		}
		playlistName = detail.Name
		items = append(items, detail.Tracks...)
		if detail.NextCursor == nil {
			break
		}
		cursor = detail.NextCursor
	}
	return s.startJob(ctx, s.newJob(sourceID, items, &playlistID, playlistName))
}

func (s *Service) startJob(ctx context.Context, job *importJob) (model.StreamingImportProgress, error) {
	job.run.Lock()
	defer job.run.Unlock()
	return s.runJob(ctx, job, nil)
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
	if s.cancelImportJob(job) && s.hooks.ImportComplete != nil {
		s.hooks.ImportComplete(s.progress(job, model.StreamingImportCompleted))
	}
	return nil
}

// cancelImportJob cancels the job. A running job winds down in runJob; a paused
// one has no runner, so it is ended here and reported by the return value.
func (s *Service) cancelImportJob(job *importJob) bool {
	job.mu.Lock()
	job.cancel()
	paused := job.paused != nil
	job.paused = nil
	job.mu.Unlock()
	if paused {
		s.endJob(job)
	}
	return paused
}

func (s *Service) ResolveImportConflict(ctx context.Context, sourceID, jobID string, overwrite bool) (model.StreamingImportProgress, error) {
	job, err := s.importJobFor(sourceID, jobID)
	if err != nil {
		return model.StreamingImportProgress{}, err
	}
	// Claimed before waiting for run, so an answer never reaches a later prompt.
	job.mu.Lock()
	if job.paused == nil {
		job.mu.Unlock()
		return model.StreamingImportProgress{}, errors.New("import job is not awaiting a decision")
	}
	job.paused = nil
	job.phase = "running"
	job.mu.Unlock()
	job.run.Lock()
	defer job.run.Unlock()
	return s.runJob(ctx, job, &overwrite)
}
