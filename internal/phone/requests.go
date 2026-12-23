package phone

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/songsearch"
)

const (
	maxRequests      = 20
	failedRequestTTL = 15 * time.Second
	separationPoll   = 500 * time.Millisecond
)

const (
	requestWaiting           = "waiting"
	requestDownloading       = "downloading"
	requestWaitingSeparation = "waitingSeparation"
	requestSeparating        = "separating"
	requestFailed            = "failed"
)

var errRequestsFull = errors.New("too many songs are being prepared")

// requestPlayer is what preparing a request needs from the app.
type requestPlayer interface {
	Song(context.Context, string) (*model.Song, error)
	QueueSnapshot(context.Context) ([]model.QueueItem, error)
	RequestSong(context.Context, string, string, bool) error
}

type requestImporter interface {
	ImportTracks(ctx context.Context, sourceID string, trackIDs []string) (model.StreamingImportProgress, error)
	ResolveImportConflict(ctx context.Context, sourceID, jobID string, overwrite bool) (model.StreamingImportProgress, error)
}

type requestSeparator interface {
	Status(context.Context, string) (model.SeparationStatus, error)
	Separate(context.Context, string) (model.SeparationStatus, error)
}

// requestState is one request as phones see it.
type requestState struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	Singer   string `json:"singer,omitempty"`
	Cover    string `json:"cover,omitempty"`
	SongID   string `json:"songId,omitempty"`
	SourceID string `json:"sourceId,omitempty"`
	TrackID  string `json:"trackId,omitempty"`
	Status   string `json:"status"`
	Percent  uint8  `json:"percent,omitempty"`
}

type phoneRequest struct {
	requestState
	playNext bool
	cancel   context.CancelFunc // ends the active download
	failedAt time.Time
}

// is reports whether the request still prepares the song or stream entry id.
func (r *phoneRequest) is(id string) bool {
	return r.Status != requestFailed && (r.SongID == id || r.SourceID != "" && model.StreamingQueueID(r.SourceID, r.TrackID) == id)
}

// requestQueue holds phone requests until their songs can join the playback
// queue. It downloads one song and separates one song at a time, in order.
//
// mu is never held while calling out: the desktop's queue and import hooks wait
// for the UI thread.
type requestQueue struct {
	player    requestPlayer
	importer  requestImporter
	separator requestSeparator
	separate  func() bool // whether songs are separated before they queue
	poll      time.Duration
	now       func() time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu         sync.Mutex
	items      []*phoneRequest
	importing  bool
	separating bool
}

func newRequestQueue(player requestPlayer, importer requestImporter, separator requestSeparator, separate func() bool) *requestQueue {
	ctx, cancel := context.WithCancel(context.Background())
	return &requestQueue{player: player, importer: importer, separator: separator, separate: separate, poll: separationPoll, now: time.Now, ctx: ctx, cancel: cancel}
}

// close stops the workers. It does not wait for them: it runs on the UI thread,
// which their hooks may be waiting for.
func (q *requestQueue) close() { q.cancel() }

func (q *requestQueue) list() []requestState {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expireLocked()
	out := make([]requestState, len(q.items))
	for i, r := range q.items {
		out[i] = r.requestState
	}
	return out
}

// addLibrary queues a library song, or holds it until it is separated. held
// reports that the song is not in the queue yet.
func (q *requestQueue) addLibrary(ctx context.Context, song model.Song, singer, cover string, playNext bool) (held bool, err error) {
	if q.preparing(song.Hash) {
		return true, nil
	}
	if !q.holds(ctx, song) {
		return false, q.player.RequestSong(ctx, song.Hash, singer, playNext)
	}
	return true, q.add(song.Hash, &phoneRequest{playNext: playNext, requestState: requestState{
		Title: songsearch.DisplayTitle(song), Artist: songsearch.DisplayArtist(song), Singer: singer, Cover: cover,
		SongID: song.Hash, Status: requestWaitingSeparation,
	}})
}

// addImport downloads an online track into the library before queueing it.
func (q *requestQueue) addImport(track model.StreamingTrack, singer, cover string, playNext bool) error {
	return q.add(model.StreamingQueueID(track.SourceID, track.RemoteTrackID), &phoneRequest{playNext: playNext, requestState: requestState{
		Title: track.Title, Artist: track.Artist, Singer: singer, Cover: cover,
		SourceID: track.SourceID, TrackID: track.RemoteTrackID, Status: requestWaiting,
	}})
}

func (q *requestQueue) add(key string, r *phoneRequest) error {
	id, err := randomToken()
	if err != nil {
		return err
	}
	r.ID = id
	q.mu.Lock()
	defer q.mu.Unlock()
	q.expireLocked()
	if q.findLocked(key) != nil {
		return nil
	}
	if len(q.items) >= maxRequests {
		return errRequestsFull
	}
	q.items = append(q.items, r)
	q.pumpLocked()
	return nil
}

// dismiss drops a request and cancels its download. A separation keeps running.
func (q *requestQueue) dismiss(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.items = slices.DeleteFunc(q.items, func(r *phoneRequest) bool {
		if r.ID != id {
			return false
		}
		if r.cancel != nil {
			r.cancel()
		}
		return true
	})
}

// release queues every song held for separation.
func (q *requestQueue) release() {
	q.mu.Lock()
	var held []*phoneRequest
	for _, r := range q.items {
		if r.Status == requestWaitingSeparation || r.Status == requestSeparating {
			held = append(held, r)
		}
	}
	q.mu.Unlock()
	for _, r := range held {
		q.queue(r)
	}
}

func (q *requestQueue) importProgress(ev model.StreamingImportEvent) {
	if ev.State.Kind != "downloading" || ev.State.Percent == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, r := range q.items {
		if r.Status == requestDownloading && r.SourceID == ev.SourceID && r.TrackID == ev.RemoteTrackID {
			r.Percent = *ev.State.Percent
		}
	}
}

func (q *requestQueue) preparing(key string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.findLocked(key) != nil
}

func (q *requestQueue) findLocked(key string) *phoneRequest {
	if i := slices.IndexFunc(q.items, func(r *phoneRequest) bool { return r.is(key) }); i >= 0 {
		return q.items[i]
	}
	return nil
}

func (q *requestQueue) removeLocked(r *phoneRequest) bool {
	i := slices.Index(q.items, r)
	if i >= 0 {
		q.items = slices.Delete(q.items, i, i+1)
	}
	return i >= 0
}

func (q *requestQueue) expireLocked() {
	q.items = slices.DeleteFunc(q.items, func(r *phoneRequest) bool {
		return r.Status == requestFailed && q.now().Sub(r.failedAt) >= failedRequestTTL
	})
}

func (q *requestQueue) failLocked(r *phoneRequest, err error) {
	log.Printf("openkara: phone request for %q failed: %v", r.Title, err)
	r.Status, r.Percent, r.failedAt = requestFailed, 0, q.now()
}

// holds reports whether a song has to be separated before it queues. A song
// already in the queue does not wait.
func (q *requestQueue) holds(ctx context.Context, song model.Song) bool {
	if !q.separate() || !song.IsSeparable() || q.queued(ctx, song.Hash) {
		return false
	}
	status, err := q.separator.Status(ctx, song.Hash)
	return err != nil || status.State != model.SeparationCompleted
}

func (q *requestQueue) queued(ctx context.Context, songID string) bool {
	items, err := q.player.QueueSnapshot(ctx)
	return err == nil && slices.ContainsFunc(items, func(item model.QueueItem) bool { return item.SongID == songID })
}

// queue moves a prepared request into the playback queue, unless it is gone.
func (q *requestQueue) queue(r *phoneRequest) {
	q.mu.Lock()
	present := q.removeLocked(r)
	q.mu.Unlock()
	if !present || q.ctx.Err() != nil {
		return
	}
	if err := q.player.RequestSong(q.ctx, r.SongID, r.Singer, r.playNext); err != nil {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.failLocked(r, err)
		q.items = append(q.items, r)
	}
}

// pumpLocked starts the workers that have something to do.
func (q *requestQueue) pumpLocked() {
	if q.ctx.Err() != nil {
		return
	}
	if !q.importing && q.nextLocked(requestWaiting) != nil {
		q.importing = true
		q.wg.Go(q.runImports)
	}
	if !q.separating && q.nextLocked(requestWaitingSeparation) != nil {
		q.separating = true
		q.wg.Go(q.runSeparations)
	}
}

func (q *requestQueue) nextLocked(status string) *phoneRequest {
	if i := slices.IndexFunc(q.items, func(r *phoneRequest) bool { return r.Status == status }); i >= 0 {
		return q.items[i]
	}
	return nil
}

func (q *requestQueue) runImports() {
	for {
		q.mu.Lock()
		r := q.nextLocked(requestWaiting)
		if r == nil || q.ctx.Err() != nil {
			q.importing = false
			q.mu.Unlock()
			return
		}
		ctx, cancel := context.WithCancel(q.ctx)
		r.Status, r.cancel = requestDownloading, cancel
		q.mu.Unlock()
		songID, err := q.importTrack(ctx, r.SourceID, r.TrackID)
		cancel()
		q.imported(r, songID, err)
	}
}

// importTrack returns the library song of a track. A conflict is always
// answered with keep: a phone never overwrites a library file.
func (q *requestQueue) importTrack(ctx context.Context, sourceID, trackID string) (string, error) {
	progress, err := q.importer.ImportTracks(ctx, sourceID, []string{trackID})
	// Answered even after a dismissal, or the job would stay paused.
	if err == nil && progress.Status == model.StreamingImportAwaitingDecision {
		progress, err = q.importer.ResolveImportConflict(ctx, sourceID, progress.JobID, false)
	}
	if err != nil {
		return "", err
	}
	if len(progress.ImportedSongIDs) == 0 {
		return "", errors.New("the track was not imported")
	}
	return progress.ImportedSongIDs[0], nil
}

// imported moves a downloaded request on. A dismissed request goes no further.
func (q *requestQueue) imported(r *phoneRequest, songID string, err error) {
	var song *model.Song
	if err == nil {
		song, err = q.player.Song(q.ctx, songID)
		if err == nil && song == nil {
			err = errors.New("the imported song is not in the library")
		}
	}
	hold := err == nil && q.holds(q.ctx, *song)

	q.mu.Lock()
	ready := false
	switch {
	case q.ctx.Err() != nil || !slices.Contains(q.items, r):
	case err != nil:
		q.failLocked(r, err)
	case q.findLocked(songID) != nil:
		// The library song was requested while this track downloaded.
		q.removeLocked(r)
	default:
		r.SongID, r.Percent = songID, 0
		if hold {
			r.Status = requestWaitingSeparation
			q.pumpLocked()
		} else {
			ready = true
		}
	}
	q.mu.Unlock()
	if ready {
		q.queue(r)
	}
}

func (q *requestQueue) runSeparations() {
	for {
		q.mu.Lock()
		r := q.nextLocked(requestWaitingSeparation)
		if r == nil || q.ctx.Err() != nil {
			q.separating = false
			q.mu.Unlock()
			return
		}
		r.Status = requestSeparating
		q.mu.Unlock()
		q.separateSong(r)
		q.queue(r)
	}
}

// separateSong waits for the song's separation, joining one already running.
// It waits even when the request is dismissed, so only one runs at a time. A
// song that cannot be separated still queues: singing over the original beats
// losing the request.
func (q *requestQueue) separateSong(r *phoneRequest) {
	status, err := q.separator.Separate(q.ctx, r.SongID)
	for err == nil && status.State == model.SeparationRunning {
		q.mu.Lock()
		r.Percent = status.Percent
		q.mu.Unlock()
		select {
		case <-q.ctx.Done():
			return
		case <-time.After(q.poll):
		}
		status, err = q.separator.Status(q.ctx, r.SongID)
	}
	if err == nil && status.Error != nil {
		err = status.Error
	}
	if err != nil {
		log.Printf("openkara: could not separate requested song %q: %v", r.Title, err)
	}
}
