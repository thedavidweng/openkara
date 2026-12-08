package audio

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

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

func (e *Engine) Enqueue(ctx context.Context, songIDs []string, singer string) ([]model.QueueItem, error) {
	if err := queueContextReady(ctx); err != nil {
		return nil, err
	}
	for _, songID := range songIDs {
		if songID == "" {
			return nil, errors.New("audio: queue song id is empty")
		}
	}
	for _, songID := range songIDs {
		e.QueueCoordinator.Add(model.QueueItem{SongID: songID, Singer: queueSinger(singer)})
	}
	return e.queueSnapshot(), nil
}

func (e *Engine) PlayNext(ctx context.Context, songIDs []string, singer string) ([]model.QueueItem, error) {
	if err := queueContextReady(ctx); err != nil {
		return nil, err
	}
	for _, songID := range songIDs {
		if songID == "" {
			return nil, errors.New("audio: queue song id is empty")
		}
	}
	for i := len(songIDs) - 1; i >= 0; i-- {
		e.QueueCoordinator.PlayNext(model.QueueItem{SongID: songIDs[i], Singer: queueSinger(singer)})
	}
	return e.queueSnapshot(), nil
}

func (e *Engine) RemoveFromQueue(ctx context.Context, entryID string) error {
	if err := queueContextReady(ctx); err != nil {
		return err
	}
	if !e.QueueCoordinator.Remove(entryID) {
		return fmt.Errorf("audio: queue entry %q not found", entryID)
	}
	return nil
}

func (e *Engine) ReorderQueue(ctx context.Context, entryID string, toIndex int) error {
	if err := queueContextReady(ctx); err != nil {
		return err
	}
	if !e.QueueCoordinator.Reorder(entryID, toIndex) {
		return fmt.Errorf("audio: cannot move queue entry %q to %d", entryID, toIndex)
	}
	return nil
}

func (e *Engine) SetQueueOrder(ctx context.Context, entryIDs []string) error {
	if err := queueContextReady(ctx); err != nil {
		return err
	}
	if !e.QueueCoordinator.SetOrder(entryIDs) {
		return errors.New("audio: queue order does not match the current entries")
	}
	return nil
}

func (e *Engine) ClearQueue(ctx context.Context) error {
	if err := queueContextReady(ctx); err != nil {
		return err
	}
	e.QueueCoordinator.Clear()
	return nil
}

func (e *Engine) AssignSinger(ctx context.Context, entryID string, singer string) error {
	if err := queueContextReady(ctx); err != nil {
		return err
	}
	if !e.QueueCoordinator.AssignSinger(entryID, queueSinger(singer)) {
		return fmt.Errorf("audio: queue entry %q not found", entryID)
	}
	return nil
}

func (e *Engine) PlayStream(ctx context.Context, preview model.StreamingPreview) error {
	if preview.StreamURL == "" {
		return errors.New("audio: streaming preview has no stream URL")
	}
	if preview.ExpiresAtMs > 0 && time.Now().UnixMilli() >= preview.ExpiresAtMs {
		return errors.New("audio: streaming preview URL has expired")
	}
	headers := http.Header{}
	for key, value := range preview.Headers {
		headers.Set(key, value)
	}
	reader, err := NewHTTPRangeReader(ctx, preview.StreamURL, HTTPRangeOptions{Client: http.DefaultClient, Headers: headers})
	if err != nil {
		return err
	}
	pcm, _, err := DecodeReadSeeker(reader)
	if err != nil {
		return fmt.Errorf("decode streaming preview: %w", err)
	}
	pcm = pcm.Stereo()
	songID := preview.LibrarySongID
	if songID == "" {
		songID = "stream:" + preview.SourceID + ":" + preview.RemoteTrackID
	}
	title, artist, album := preview.Title, preview.Artist, preview.Album
	song := model.Song{Hash: songID, FilePath: &preview.StreamURL, Title: &title, Artist: &artist, Album: &album, DurationMS: preview.DurationMs}
	media := &loadedMedia{song: song, original: pcm, stemTracks: []StemTrack{{Role: StemRoleOriginal, Label: "Original", PCM: pcm, Volume: 1}}}
	e.mu.Lock()
	snapshot, err := e.installMediaLocked(media, 0, true, false)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	e.publishState(snapshot)
	return nil
}
