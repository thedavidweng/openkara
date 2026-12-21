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

const (
	importFetchWorkers    = 4
	importCommitBatchSize = 8
	importMaxInFlight     = importCommitBatchSize + importFetchWorkers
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
	cancelDownloads  map[string]context.CancelFunc
	downloadSeq      uint64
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

func (j *importJob) registerDownloadCancel(trackID string, cancel context.CancelFunc) (string, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cancelled {
		return "", false
	}
	if j.cancelDownloads == nil {
		j.cancelDownloads = map[string]context.CancelFunc{}
	}
	j.downloadSeq++
	token := fmt.Sprintf("%s#%d", trackID, j.downloadSeq)
	j.cancelDownloads[token] = cancel
	return token, true
}

func (j *importJob) unregisterDownloadCancel(token string) {
	j.mu.Lock()
	delete(j.cancelDownloads, token)
	j.mu.Unlock()
}

type pausedImport struct {
	index        int
	track        model.StreamingTrack
	path         string
	sha256       string
	existing     streamIdentity
	prompt       model.ImportConflictPrompt
	artworkData  []byte
	lyricsRaw    string
	detailsReady bool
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
	job := &importJob{
		sourceID:         sourceID,
		jobID:            uuid.NewString(),
		remotePlaylistID: playlistID,
		playlistName:     playlistName,
		items:            items,
		states:           map[string]model.StreamingImportTrackState{},
		cancelDownloads:  map[string]context.CancelFunc{},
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
	hasDB := false
	if db, _, err := s.openLibraryDatabase(); err == nil && db != nil {
		hasDB = true
		if start == 0 {
			_, _ = s.ensureImportPlaylist(jobCtx, db, job)
		}
	}

	remaining := len(job.items) - start
	if remaining > 0 && !job.isCancelled() {
		fetchCtx, cancelFetch := context.WithCancel(jobCtx)
		slots := make(chan struct{}, importMaxInFlight)
		tasks := make(chan int)
		results := make(chan fetchedImportTrack, importMaxInFlight)

		workerCount := min(importFetchWorkers, remaining)
		var workersWG sync.WaitGroup
		for range workerCount {
			workersWG.Add(1)
			go func() {
				defer workersWG.Done()
				for idx := range tasks {
					results <- s.fetchImportTrack(fetchCtx, job, idx, job.items[idx], hasDB)
				}
			}()
		}

		go func() {
			defer close(tasks)
			for i := start; i < len(job.items); i++ {
				select {
				case slots <- struct{}{}:
				case <-fetchCtx.Done():
					return
				}
				select {
				case tasks <- i:
				case <-fetchCtx.Done():
					<-slots
					return
				}
			}
		}()

		go func() {
			workersWG.Wait()
			close(results)
		}()

		ready := make(map[int]fetchedImportTrack)
		var pendingBatch []pendingCommitTrack

		releaseSlot := func() {
			select {
			case <-slots:
			default:
			}
		}

		stopAndDrain := func() {
			cancelFetch()
			for res := range results {
				if res.path != "" {
					_ = os.Remove(res.path)
				}
				releaseSlot()
			}
			for idx, res := range ready {
				if res.path != "" {
					_ = os.Remove(res.path)
				}
				delete(ready, idx)
				releaseSlot()
			}
		}

		flushBatch := func(flushCtx context.Context) error {
			if len(pendingBatch) == 0 {
				return nil
			}
			batch := pendingBatch
			pendingBatch = nil
			err := s.commitBatch(flushCtx, job, batch)
			for _, item := range batch {
				if item.holdsSlot {
					releaseSlot()
				}
			}
			return err
		}

		hasPendingDuplicate := func(remoteTrackID, sha string) bool {
			for _, item := range pendingBatch {
				if item.track.RemoteTrackID == remoteTrackID || item.sha256 == sha {
					return true
				}
			}
			return false
		}

		nextIdx := start
		for nextIdx < len(job.items) {
			res, ok := ready[nextIdx]
			if !ok {
				var recvOk bool
				res, recvOk = <-results
				if !recvOk {
					break
				}
				if res.index != nextIdx {
					ready[res.index] = res
					continue
				}
			} else {
				delete(ready, nextIdx)
			}

			if res.refusal != nil {
				s.skipRefusal(job, res.track, res.refusal)
				releaseSlot()
				nextIdx++
				overwrite = nil
				continue
			}

			if res.err != nil {
				if res.path != "" {
					_ = os.Remove(res.path)
				}
				releaseSlot()
				if errors.Is(res.err, context.Canceled) || job.isCancelled() {
					s.failTrack(job, res.track, model.StreamingImportFailureCancelled)
					stopAndDrain()
					_ = flushBatch(context.WithoutCancel(jobCtx))
					break
				}
				stopAndDrain()
				_ = flushBatch(context.WithoutCancel(jobCtx))
				_, _ = s.importFailure(job, res.track, res.err)
				job.mu.Lock()
				job.phase = "completed"
				job.mu.Unlock()
				return s.progress(job, model.StreamingImportCompleted), res.err
			}

			if hasPendingDuplicate(res.track.RemoteTrackID, res.sha256) {
				if err := flushBatch(jobCtx); err != nil {
					if res.path != "" {
						_ = os.Remove(res.path)
					}
					releaseSlot()
					stopAndDrain()
					if errors.Is(err, context.Canceled) || job.isCancelled() {
						break
					}
					job.mu.Lock()
					job.phase = "completed"
					job.mu.Unlock()
					return s.progress(job, model.StreamingImportCompleted), err
				}
			}

			s.mu.Lock()
			stored, memoryIdentity := s.identities[key(job.sourceID, res.track.RemoteTrackID)]
			s.mu.Unlock()
			lookupCtx := context.WithoutCancel(jobCtx)
			existingID, hasExisting := s.lookupImportedSongID(lookupCtx, job.sourceID, res.track.RemoteTrackID)

			if !hasExisting {
				if duplicate, dupOK := s.songWithHash(lookupCtx, res.sha256); dupOK {
					_ = os.Remove(res.path)
					releaseSlot()
					pendingBatch = append(pendingBatch, pendingCommitTrack{
						track:        res.track,
						sha256:       res.sha256,
						existingID:   duplicate,
						artworkData:  res.artworkData,
						lyricsRaw:    res.lyricsRaw,
						detailsReady: true,
					})
				} else {
					pendingBatch = append(pendingBatch, pendingCommitTrack{
						track:        res.track,
						path:         res.path,
						sha256:       res.sha256,
						artworkData:  res.artworkData,
						lyricsRaw:    res.lyricsRaw,
						holdsSlot:    true,
						detailsReady: true,
					})
				}
			} else {
				existingSHA := identitySHA256(existingID, stored, memoryIdentity)
				if existingSHA == res.sha256 {
					_ = os.Remove(res.path)
					releaseSlot()
					pendingBatch = append(pendingBatch, pendingCommitTrack{
						track:        res.track,
						sha256:       res.sha256,
						existingID:   existingID,
						artworkData:  res.artworkData,
						lyricsRaw:    res.lyricsRaw,
						detailsReady: true,
					})
				} else if overwrite == nil {
					stopAndDrain()
					if err := flushBatch(context.WithoutCancel(jobCtx)); err != nil {
						_ = os.Remove(res.path)
						releaseSlot()
						job.mu.Lock()
						job.phase = "completed"
						job.mu.Unlock()
						return s.progress(job, model.StreamingImportCompleted), err
					}
					incoming := decisionMeta(res.track, res.path)
					prompt := model.ImportConflictPrompt{
						SourceID:      job.sourceID,
						RemoteTrackID: res.track.RemoteTrackID,
						Library:       s.libraryDecisionMeta(lookupCtx, existingID, incoming),
						Incoming:      incoming,
					}
					job.mu.Lock()
					for j := nextIdx + 1; j < len(job.items); j++ {
						if !terminalState(job.states[job.items[j].RemoteTrackID].Kind) {
							job.states[job.items[j].RemoteTrackID] = stateKind("queued")
						}
					}
					job.paused = &pausedImport{
						index:        nextIdx,
						track:        res.track,
						path:         res.path,
						sha256:       res.sha256,
						existing:     streamIdentity{SongID: existingID, SHA256: existingSHA},
						prompt:       prompt,
						artworkData:  res.artworkData,
						lyricsRaw:    res.lyricsRaw,
						detailsReady: true,
					}
					job.phase = "awaiting_decision"
					job.mu.Unlock()
					releaseSlot()
					return s.progress(job, model.StreamingImportAwaitingDecision), nil
				} else if !*overwrite {
					_ = os.Remove(res.path)
					releaseSlot()
					pendingBatch = append(pendingBatch, pendingCommitTrack{
						track:        res.track,
						sha256:       res.sha256,
						existingID:   existingID,
						artworkData:  res.artworkData,
						lyricsRaw:    res.lyricsRaw,
						detailsReady: true,
					})
				} else {
					if err := flushBatch(jobCtx); err != nil {
						_ = os.Remove(res.path)
						releaseSlot()
						stopAndDrain()
						job.mu.Lock()
						job.phase = "completed"
						job.mu.Unlock()
						return s.progress(job, model.StreamingImportCompleted), err
					}
					songID, replaceErr := s.replaceExistingSong(jobCtx, job, res.track, streamIdentity{SongID: existingID, SHA256: existingSHA}, res.path, res.sha256)
					_ = os.Remove(res.path)
					releaseSlot()
					if replaceErr != nil {
						stopAndDrain()
						s.failTrack(job, res.track, model.StreamingImportFailureImportFailed)
						job.mu.Lock()
						job.phase = "completed"
						job.mu.Unlock()
						return s.progress(job, model.StreamingImportCompleted), replaceErr
					}
					s.finishCommittedBatch(jobCtx, job, []committedBatchTrack{{
						track:        res.track,
						songID:       songID,
						sha256:       res.sha256,
						artworkData:  res.artworkData,
						lyricsRaw:    res.lyricsRaw,
						detailsReady: true,
					}})
				}
			}

			overwrite = nil
			nextIdx++

			if job.isCancelled() {
				stopAndDrain()
				_ = flushBatch(context.WithoutCancel(jobCtx))
				break
			}
			if len(pendingBatch) >= importCommitBatchSize {
				if err := flushBatch(jobCtx); err != nil {
					stopAndDrain()
					if errors.Is(err, context.Canceled) || job.isCancelled() {
						break
					}
					job.mu.Lock()
					job.phase = "completed"
					job.mu.Unlock()
					return s.progress(job, model.StreamingImportCompleted), err
				}
			}
		}

		stopAndDrain()
		if len(pendingBatch) > 0 {
			flushCtx := jobCtx
			if job.isCancelled() {
				flushCtx = context.WithoutCancel(jobCtx)
			}
			if err := flushBatch(flushCtx); err != nil && !errors.Is(err, context.Canceled) && !job.isCancelled() {
				job.mu.Lock()
				job.phase = "completed"
				job.mu.Unlock()
				return s.progress(job, model.StreamingImportCompleted), err
			}
		}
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
	cancelDownloads := make([]context.CancelFunc, 0, len(job.cancelDownloads))
	for _, cancel := range job.cancelDownloads {
		if cancel != nil {
			cancelDownloads = append(cancelDownloads, cancel)
		}
	}
	job.cancelDownloads = nil
	if job.paused != nil {
		_ = os.Remove(job.paused.path)
		job.paused = nil
	}
	job.mu.Unlock()
	for _, cancel := range cancelDownloads {
		cancel()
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
	index := paused.index
	if index < 0 || index >= len(job.items) || job.items[index].RemoteTrackID != paused.track.RemoteTrackID {
		index = 0
		for i, item := range job.items {
			if item.RemoteTrackID == paused.track.RemoteTrackID {
				index = i
				break
			}
		}
	}
	cont, err := s.processDownloadedImportWithDetails(ctx, job, paused.track, paused.path, paused.sha256, paused.artworkData, paused.lyricsRaw, paused.detailsReady, &overwrite)
	if err != nil {
		return s.progress(job, model.StreamingImportCompleted), err
	}
	if !cont {
		return s.progress(job, model.StreamingImportAwaitingDecision), nil
	}
	return s.runJob(ctx, job, index+1, nil)
}
