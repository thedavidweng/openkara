package audio

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	mygoaudio "github.com/egoist/mygo/audio"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

type QueueCoordinator struct {
	mu                sync.Mutex
	items             []model.QueueItem
	history           []string
	rotation          model.RotationState
	nextID            uint64
	rotationLibraryID string
	onChange          func(QueueUpdate)

	// publishTail keeps asynchronous queue callbacks in mutation order.
	publishTail chan struct{}
}

func NewQueueCoordinator() *QueueCoordinator {
	return &QueueCoordinator{rotation: model.RotationState{Mode: model.RotationRoundRobin}}
}

func (q *QueueCoordinator) SetOnChange(callback func(QueueUpdate)) {
	lockDo(&q.mu, func() { q.onChange = callback })
}

func cloneRotation(rotation model.RotationState) model.RotationState {
	rotation.SingerNames = slices.Clone(rotation.SingerNames)
	return rotation
}

func (q *QueueCoordinator) snapshotLocked() ([]model.QueueItem, []string) {
	return slices.Clone(q.items), slices.Clone(q.history)
}

func (q *QueueCoordinator) publishLocked() {
	if q.onChange == nil {
		return
	}
	items, history := q.snapshotLocked()
	update := QueueUpdate{Queue: items, History: history, Rotation: cloneRotation(q.rotation), RotationLibraryID: q.rotationLibraryID}
	onChange := q.onChange
	previous := q.publishTail
	done := make(chan struct{})
	q.publishTail = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		onChange(update)
	}()
}

func (q *QueueCoordinator) prepareItemLocked(item model.QueueItem, useRotation bool) model.QueueItem {
	q.nextID++
	if item.ID == "" {
		item.ID = fmt.Sprintf("queue-%d", q.nextID)
	}
	if useRotation && item.Singer == nil && q.rotation.Active && len(q.rotation.SingerNames) > 0 {
		singer := q.rotation.SingerNames[min(max(q.rotation.CurrentIndex, 0), len(q.rotation.SingerNames)-1)]
		item.Singer = &singer
		if q.rotation.Mode == model.RotationRoundRobin {
			q.rotation.CurrentIndex = (q.rotation.CurrentIndex + 1) % len(q.rotation.SingerNames)
		}
	}
	return item
}

func (q *QueueCoordinator) removeSongLocked(songID string) {
	if index := slices.IndexFunc(q.items, func(item model.QueueItem) bool { return item.SongID == songID }); index >= 0 {
		q.items = slices.Delete(q.items, index, index+1)
	}
}

func (q *QueueCoordinator) insert(item model.QueueItem, front, rotation bool) model.QueueItem {
	q.mu.Lock()
	if front {
		q.removeSongLocked(item.SongID)
	}
	item = q.prepareItemLocked(item, rotation)
	if front {
		q.items = append([]model.QueueItem{item}, q.items...)
	} else {
		q.items = append(q.items, item)
	}
	q.publishLocked()
	q.mu.Unlock()
	return item
}

func (q *QueueCoordinator) Add(item model.QueueItem) model.QueueItem {
	return q.insert(item, false, true)
}
func (q *QueueCoordinator) PlayNext(item model.QueueItem) model.QueueItem {
	return q.insert(item, true, true)
}
func (q *QueueCoordinator) pushFront(item model.QueueItem) model.QueueItem {
	return q.insert(item, true, false)
}

func (q *QueueCoordinator) Remove(entryID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	index := slices.IndexFunc(q.items, func(item model.QueueItem) bool { return item.ID == entryID })
	if index < 0 {
		return false
	}
	q.items = slices.Delete(q.items, index, index+1)
	q.publishLocked()
	return true
}

func (q *QueueCoordinator) Reorder(entryID string, newIndex int) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	oldIndex := slices.IndexFunc(q.items, func(item model.QueueItem) bool { return item.ID == entryID })
	if oldIndex < 0 || newIndex < 0 || newIndex >= len(q.items) {
		return false
	}
	item := q.items[oldIndex]
	q.items = slices.Delete(q.items, oldIndex, oldIndex+1)
	q.items = slices.Insert(q.items, min(newIndex, len(q.items)), item)
	q.publishLocked()
	return true
}

func (q *QueueCoordinator) SetOrder(entryIDs []string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(entryIDs) != len(q.items) {
		return false
	}
	rank := make(map[string]int, len(entryIDs))
	for index, id := range entryIDs {
		if id == "" {
			return false
		}
		if _, duplicate := rank[id]; duplicate {
			return false
		}
		rank[id] = index
	}
	for _, item := range q.items {
		if _, ok := rank[item.ID]; !ok {
			return false
		}
	}
	ordered := slices.Clone(q.items)
	sort.SliceStable(ordered, func(i, j int) bool { return rank[ordered[i].ID] < rank[ordered[j].ID] })
	q.items = ordered
	q.publishLocked()
	return true
}

func (q *QueueCoordinator) Clear() { lockDo(&q.mu, func() { q.items = nil; q.publishLocked() }) }

func (q *QueueCoordinator) Snapshot() ([]model.QueueItem, []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.snapshotLocked()
}

func (q *QueueCoordinator) Peek() *model.QueueItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return nil
	}
	item := q.items[0]
	return &item
}

func (q *QueueCoordinator) popLocked() *model.QueueItem {
	if len(q.items) == 0 {
		return nil
	}
	item := q.items[0]
	q.items = q.items[1:]
	q.publishLocked()
	return &item
}

func (q *QueueCoordinator) Pop() *model.QueueItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.popLocked()
}

func (q *QueueCoordinator) PopIfEntry(entryID string) *model.QueueItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 || q.items[0].ID != entryID {
		return nil
	}
	return q.popLocked()
}

func (q *QueueCoordinator) PushHistory(songID string) {
	lockDo(&q.mu, func() {
		q.history = slices.DeleteFunc(q.history, func(id string) bool { return id == songID })
		q.history = append(q.history, songID)
		if len(q.history) > 500 {
			q.history = q.history[len(q.history)-500:]
		}
		q.publishLocked()
	})
}

func (q *QueueCoordinator) PeekHistory() *string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.history) == 0 {
		return nil
	}
	last := q.history[len(q.history)-1]
	return &last
}

func (q *QueueCoordinator) PopHistory() *string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.history) == 0 {
		return nil
	}
	last := q.history[len(q.history)-1]
	q.history = q.history[:len(q.history)-1]
	q.publishLocked()
	return &last
}

func (q *QueueCoordinator) AssignSinger(entryID string, singer *string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	index := slices.IndexFunc(q.items, func(item model.QueueItem) bool { return item.ID == entryID })
	if index < 0 {
		return false
	}
	q.items[index].Singer = singer
	q.publishLocked()
	return true
}

func (q *QueueCoordinator) Rotation() model.RotationState {
	return locked(&q.mu, func() model.RotationState { return cloneRotation(q.rotation) })
}

func (q *QueueCoordinator) SetRotationState(state model.RotationState) {
	q.setRotationState(state, nil)
}

// SetLibraryRotationState replaces both the state and its owner so queued
// updates retain the originating library even when delivery is deferred.
func (q *QueueCoordinator) SetLibraryRotationState(libraryID string, state model.RotationState) {
	q.setRotationState(state, &libraryID)
}

func (q *QueueCoordinator) setRotationState(state model.RotationState, libraryID *string) {
	lockDo(&q.mu, func() {
		if libraryID != nil {
			q.rotationLibraryID = *libraryID
		}
		state.SingerNames = slices.Clone(state.SingerNames)
		if len(state.SingerNames) == 0 {
			state.CurrentIndex = 0
		} else {
			state.CurrentIndex = min(max(state.CurrentIndex, 0), len(state.SingerNames)-1)
		}
		if state.Mode == "" {
			state.Mode = model.RotationRoundRobin
		}
		q.rotation = state
		q.publishLocked()
	})
}

func (q *QueueCoordinator) SetRotationSingers(singers []string) {
	q.mu.Lock()
	q.rotation.SingerNames = slices.Clone(singers)
	if len(singers) == 0 {
		q.rotation.CurrentIndex = 0
	} else {
		q.rotation.CurrentIndex %= len(singers)
	}
	q.publishLocked()
	q.mu.Unlock()
}

func (q *QueueCoordinator) SetRotationMode(mode model.RotationMode) {
	lockDo(&q.mu, func() { q.rotation.Mode = mode })
}
func (q *QueueCoordinator) SetRotationActive(active bool) {
	lockDo(&q.mu, func() { q.rotation.Active = active })
}
func (q *QueueCoordinator) AdvanceRotation() {
	q.mu.Lock()
	if len(q.rotation.SingerNames) > 0 {
		q.rotation.CurrentIndex = (q.rotation.CurrentIndex + 1) % len(q.rotation.SingerNames)
	}
	q.publishLocked()
	q.mu.Unlock()
}

func queueContextReady(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

func queueSinger(singer string) *string {
	if singer == "" {
		return nil
	}
	return &singer
}

func (e *Engine) queueSnapshot() []model.QueueItem {
	items, _ := e.QueueCoordinator.Snapshot()
	return items
}

func (e *Engine) queueItems(ctx context.Context, songIDs []string, singer string) ([]model.QueueItem, error) {
	items := make([]model.QueueItem, 0, len(songIDs))
	for _, songID := range songIDs {
		items = append(items, model.QueueItem{SongID: songID})
	}
	return e.prepareQueueItems(ctx, items, singer)
}

func (e *Engine) Enqueue(ctx context.Context, songIDs []string, singer string) ([]model.QueueItem, error) {
	items, err := e.queueItems(ctx, songIDs, singer)
	if err != nil {
		return nil, err
	}
	queued := map[string]bool{}
	for _, item := range e.queueSnapshot() {
		queued[item.SongID] = true
	}
	for _, item := range items {
		if _, _, stream := model.ParseStreamingQueueID(item.SongID); !stream {
			if queued[item.SongID] {
				continue
			}
			queued[item.SongID] = true
		}
		e.QueueCoordinator.Add(item)
	}
	return e.queueSnapshot(), nil
}

func (e *Engine) PlayNext(ctx context.Context, songIDs []string, singer string) ([]model.QueueItem, error) {
	items, err := e.queueItems(ctx, songIDs, singer)
	if err != nil {
		return nil, err
	}
	for i := len(items) - 1; i >= 0; i-- {
		e.QueueCoordinator.PlayNext(items[i])
	}
	return e.queueSnapshot(), nil
}

func (e *Engine) prepareQueueItem(ctx context.Context, item model.QueueItem, singer string) (model.QueueItem, error) {
	if item.SongID == "" {
		return model.QueueItem{}, errors.New("audio: queue song id is empty")
	}
	if item.Singer == nil {
		item.Singer = queueSinger(singer)
	}
	if _, _, stream := model.ParseStreamingQueueID(item.SongID); stream || model.IsYouTubeQueueID(item.SongID) {
		return item, nil
	}
	song, err := e.resolveSong(ctx, item.SongID)
	if err != nil {
		return model.QueueItem{}, err
	}
	item.Title, item.Artist = song.Title, song.Artist
	return item, nil
}

func (e *Engine) prepareQueueItems(ctx context.Context, queueItems []model.QueueItem, singer string) ([]model.QueueItem, error) {
	if err := queueContextReady(ctx); err != nil {
		return nil, err
	}
	items := make([]model.QueueItem, 0, len(queueItems))
	for _, item := range queueItems {
		prepared, err := e.prepareQueueItem(ctx, item, singer)
		if err != nil {
			return nil, err
		}
		items = append(items, prepared)
	}
	return items, nil
}

func (e *Engine) EnqueueItems(ctx context.Context, queueItems []model.QueueItem, singer string) ([]model.QueueItem, error) {
	items, err := e.prepareQueueItems(ctx, queueItems, singer)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		e.QueueCoordinator.Add(item)
	}
	return e.queueSnapshot(), nil
}

func (e *Engine) PlayNextItems(ctx context.Context, queueItems []model.QueueItem, singer string) ([]model.QueueItem, error) {
	items, err := e.prepareQueueItems(ctx, queueItems, singer)
	if err != nil {
		return nil, err
	}
	for i := len(items) - 1; i >= 0; i-- {
		e.QueueCoordinator.PlayNext(items[i])
	}
	return e.queueSnapshot(), nil
}

func queueOp(ctx context.Context, ok bool, err error) error {
	if ctxErr := queueContextReady(ctx); ctxErr != nil {
		return ctxErr
	}
	if !ok {
		return err
	}
	return nil
}

func (e *Engine) SetQueueOrder(ctx context.Context, entryIDs []string) error {
	return queueOp(ctx, e.QueueCoordinator.SetOrder(entryIDs), errors.New("audio: queue order does not match the current entries"))
}
func (e *Engine) streamingMediaClient(sourceID string) (*http.Client, error) {
	if e.streamingMediaClientProvider != nil {
		return e.streamingMediaClientProvider.MediaClient(sourceID)
	}
	e.defaultStreamingMediaOnce.Do(func() {
		e.defaultStreamingMediaClient = newDefaultStreamingMediaClient()
	})
	return e.defaultStreamingMediaClient, nil
}

func (e *Engine) validatedPreviewHeaders(sourceID, rawURL string, headers map[string]string) (http.Header, error) {
	if e.streamingMediaClientProvider != nil {
		if validator, ok := e.streamingMediaClientProvider.(streamingMediaRequestValidator); ok {
			if err := validator.ValidateMediaRequest(sourceID, rawURL, headers); err != nil {
				return nil, err
			}
		} else if err := validateMediaHeaders(headers); err != nil {
			return nil, err
		}
	} else if err := validateDefaultMediaRequest(rawURL, headers); err != nil {
		return nil, err
	}
	return e.previewHeaders(headers), nil
}

func (e *Engine) previewHeaders(headers map[string]string) http.Header {
	out := http.Header{}
	for key, value := range headers {
		out.Set(key, value)
	}
	return out
}

func (e *Engine) refreshStreamingPreview(ctx context.Context, sourceID, remoteTrackID string) (HTTPRangeRefresh, error) {
	if e.streamingPreviewResolver == nil {
		return HTTPRangeRefresh{}, errors.New("audio: no streaming preview resolver configured")
	}
	preview, err := e.streamingPreviewResolver.Preview(ctx, sourceID, remoteTrackID)
	if err != nil {
		return HTTPRangeRefresh{}, err
	}
	if preview.StreamURL == "" {
		return HTTPRangeRefresh{}, errors.New("audio: streaming preview has no stream URL")
	}
	if preview.ExpiresAtMs > 0 && time.Now().UnixMilli() >= preview.ExpiresAtMs {
		return HTTPRangeRefresh{}, errors.New("audio: streaming preview URL has expired")
	}
	headers, err := e.validatedPreviewHeaders(sourceID, preview.StreamURL, preview.Headers)
	if err != nil {
		return HTTPRangeRefresh{}, err
	}
	return HTTPRangeRefresh{URL: preview.StreamURL, Headers: headers}, nil
}

func (e *Engine) publishStreamSkipped(songID, title string, cause error) {
	if cause == nil {
		cause = errors.New("stream unavailable")
	}
	if hook := e.currentHooks().Error; hook != nil {
		hook(model.PlaybackErrorEvent{SongID: songID, Title: title, Error: &model.CommandError{Code: model.ErrStreamUnavailable, Message: cause.Error(), Retryable: true, Fallback: model.FallbackKeepCurrentState}})
	}
}

func (e *Engine) handleStreamPlaybackFailure(songID, reason string) {
	e.mu.Lock()
	current := e.songID != nil && *e.songID == songID
	transitioning := e.transitioning
	title := ""
	if current && e.media != nil && e.media.song.Title != nil {
		title = *e.media.song.Title
	}
	e.mu.Unlock()
	if !current || transitioning {
		return
	}
	e.publishStreamSkipped(songID, title, errors.New("remote playback failed: "+reason))
	_ = e.advanceTrack(context.Background(), true, false)
}

func streamingPreviewExpired(preview model.StreamingPreview) bool {
	return preview.ExpiresAtMs > 0 && time.Now().UnixMilli() >= preview.ExpiresAtMs
}

func (e *Engine) decodeStreamingPreview(ctx context.Context, preview model.StreamingPreview, allowRefresh bool) (*loadedMedia, error) {
	if preview.StreamURL == "" {
		return nil, errors.New("audio: streaming preview has no stream URL")
	}
	if streamingPreviewExpired(preview) {
		return nil, errors.New("audio: streaming preview URL has expired")
	}
	client, err := e.streamingMediaClient(preview.SourceID)
	if err != nil {
		return nil, err
	}
	headers, err := e.validatedPreviewHeaders(preview.SourceID, preview.StreamURL, preview.Headers)
	if err != nil {
		return nil, err
	}
	songID := model.StreamingQueueID(preview.SourceID, preview.RemoteTrackID)
	options := HTTPRangeOptions{Client: client, Headers: headers}
	if allowRefresh && e.streamingPreviewResolver != nil {
		sourceID, remoteTrackID := preview.SourceID, preview.RemoteTrackID
		options.RefreshURL = func(ctx context.Context) (HTTPRangeRefresh, error) {
			return e.refreshStreamingPreview(ctx, sourceID, remoteTrackID)
		}
	}
	options.OnReconnecting = func(attempt, maxAttempts int, reason string) {
		if attempt > 1 {
			reason = "retry after transient failure"
		}
		if hook := e.currentHooks().RemotePlaybackReconnect; hook != nil {
			event := model.RemotePlaybackReconnectEvent{SongID: songID, RequestID: e.playbackRequestID(), Attempt: uint32(attempt), MaxAttempts: uint32(maxAttempts), Reason: reason}
			go hook(event)
		}
	}
	options.OnFailed = func(reason string) {
		if hook := e.currentHooks().RemotePlaybackFailed; hook != nil {
			event := model.RemotePlaybackFailedEvent{SongID: songID, RequestID: e.playbackRequestID(), Reason: reason}
			go hook(event)
		}
		go e.handleStreamPlaybackFailure(songID, reason)
	}
	reader, err := NewHTTPRangeReader(ctx, preview.StreamURL, options)
	if err != nil {
		return nil, err
	}
	decoder, _, err := mygoaudio.NewDecoder(reader)
	if err != nil {
		return nil, fmt.Errorf("decode streaming preview: %w", err)
	}
	pcm, originalTrack, err := stemTrackFromDecoder(StemRoleOriginal, decoder, nil)
	if err != nil {
		return nil, fmt.Errorf("decode streaming preview: %w", err)
	}
	title, artist, album := preview.Title, preview.Artist, preview.Album
	song := model.Song{Hash: songID, FilePath: &preview.StreamURL, Title: &title, Artist: &artist, Album: &album, DurationMS: preview.DurationMs}
	return &loadedMedia{song: song, original: pcm, originalTrack: originalTrack, stemTracks: []StemTrack{originalTrack}}, nil
}

func (e *Engine) decodeNativeStreamingPreview(ctx context.Context, preview model.StreamingPreview, _ bool) (*loadedMedia, error) {
	if preview.Native == nil {
		return nil, errors.New("audio: streaming preview has no native media descriptor")
	}
	if e.nativeMediaOpener == nil {
		return nil, errors.New("audio: no native media opener configured")
	}
	baseCtx := e.closeCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	playbackCtx, playbackCancel := context.WithCancel(baseCtx)
	stopWatching := context.AfterFunc(ctx, playbackCancel)
	ready := false
	defer func() {
		if !ready {
			stopWatching()
			playbackCancel()
		}
	}()
	accountID := preview.AccountID
	if preview.Native.AccountID != nil && *preview.Native.AccountID != "" {
		accountID = *preview.Native.AccountID
	}
	obj, err := e.nativeMediaOpener.OpenNativeMedia(playbackCtx, nativemedia.OpenRequest{
		SourceID:  preview.SourceID,
		Backend:   preview.Native.Backend,
		Ref:       preview.Native.Ref,
		AccountID: accountID,
		Purpose:   "preview",
		Quality:   preview.Native.Quality,
	})
	if err != nil {
		var refusal *nativemedia.RefusalError
		if errors.As(err, &refusal) {
			return nil, refusal
		}
		return nil, fmt.Errorf("open native streaming preview: %w", err)
	}
	hintDurationMS := uint64(0)
	if preview.DurationMs > 0 {
		hintDurationMS = uint64(preview.DurationMs)
	} else if obj.Meta().DurationMS > 0 {
		hintDurationMS = obj.Meta().DurationMS
	}
	decoder, _, err := openAudioDecoder(obj, true, hintDurationMS)
	if err != nil {
		_ = obj.Close()
		return nil, fmt.Errorf("decode native streaming preview: %w", err)
	}
	pcm, originalTrack, err := stemTrackFromDecoder(StemRoleOriginal, decoder, obj)
	if err != nil {
		_ = obj.Close()
		return nil, fmt.Errorf("decode native streaming preview: %w", err)
	}
	songID := model.StreamingQueueID(preview.SourceID, preview.RemoteTrackID)
	title, artist, album := preview.Title, preview.Artist, preview.Album
	durationMS := preview.DurationMs
	if durationMS == 0 && hintDurationMS > 0 {
		durationMS = int64(hintDurationMS)
	}
	song := model.Song{Hash: songID, Title: &title, Artist: &artist, Album: &album, DurationMS: durationMS}
	media := &loadedMedia{song: song, original: pcm, originalTrack: originalTrack, stemTracks: []StemTrack{originalTrack}, playbackCtx: playbackCtx, cleanup: playbackCancel}
	if err := ctx.Err(); err != nil {
		media.Close()
		return nil, err
	}
	if !stopWatching() || playbackCtx.Err() != nil {
		media.Close()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, context.Canceled
	}
	ready = true
	return media, nil
}

func (e *Engine) mediaForPreview(ctx context.Context, preview model.StreamingPreview) (*loadedMedia, error) {
	if preview.LibrarySongID != "" {
		return e.decodeSong(ctx, preview.LibrarySongID)
	}
	refreshed := false
	if streamingPreviewExpired(preview) && e.streamingPreviewResolver != nil {
		fresh, err := e.streamingPreviewResolver.Preview(ctx, preview.SourceID, preview.RemoteTrackID)
		if err != nil {
			return nil, err
		}
		preview = fresh
		refreshed = true
	}
	decode := e.decodeStreamingPreview
	switch {
	case preview.Multitrack != nil:
		decode = e.decodeMultitrackPreview
	case preview.Native != nil:
		decode = e.decodeNativeStreamingPreview
	}
	media, err := decode(ctx, preview, !refreshed)
	if err != nil {
		return nil, err
	}
	media.key = preview.Key
	if preview.ArtworkURL != "" {
		media.artworkURL = &preview.ArtworkURL
	}
	return media, nil
}

func (e *Engine) PlayStream(ctx context.Context, preview model.StreamingPreview) error {
	media, err := e.mediaForPreview(ctx, preview)
	if err != nil {
		return err
	}
	e.mu.Lock()
	snapshot, err := e.installMediaLocked(media, 0, true, false)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	e.publishState(snapshot)
	e.kickPreload()
	return nil
}
