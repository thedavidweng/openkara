package audio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thedavidweng/openkara/internal/model"
)

func (e *Engine) resolveSong(ctx context.Context, songID string) (model.Song, error) {
	if e.resolver == nil {
		return model.Song{}, errors.New("audio: no song resolver configured")
	}
	return e.resolver.ResolveSong(ctx, songID)
}

func (e *Engine) openSongReader(ctx context.Context, song model.Song) (io.ReadSeeker, io.Closer, error) {
	if song.IsRemote() && e.remoteRangeResolver != nil {
		reader, _, err := e.remoteRangeResolver.OpenRangeReader(ctx, song.Hash)
		return reader, reader, err
	}
	if song.FilePath == nil || *song.FilePath == "" {
		return nil, nil, fmt.Errorf("song %s has no audio path", song.Hash)
	}
	path := *song.FilePath
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		reader, err := NewHTTPRangeReader(ctx, path, HTTPRangeOptions{Client: http.DefaultClient})
		return reader, nil, err
	}
	file, err := os.Open(path)
	return file, file, err
}

func (e *Engine) decodeOriginalTrack(ctx, playbackCtx context.Context, song model.Song, songID string) (PCM, StemTrack, bool, error) {
	reader, closer, err := e.openSongReader(playbackCtx, song)
	if err != nil {
		return PCM{}, StemTrack{}, false, err
	}
	owned := true
	defer func() {
		if owned && closer != nil {
			_ = closer.Close()
		}
	}()
	isZip := song.IsMediaGZip()
	if isZip {
		if reader, err = extractMediaGZipAudio(reader); err != nil {
			return PCM{}, StemTrack{}, false, fmt.Errorf("decode song %s: %w", songID, err)
		}
	}
	select {
	case <-ctx.Done():
		return PCM{}, StemTrack{}, false, ctx.Err()
	default:
	}
	remote := isRemoteReader(reader)
	hintDurationMS := uint64(0)
	if song.DurationMS > 0 {
		hintDurationMS = uint64(song.DurationMS)
	}
	decoder, _, err := openAudioDecoder(reader, remote, hintDurationMS)
	if err != nil {
		return PCM{}, StemTrack{}, false, fmt.Errorf("decode song %s: %w", songID, err)
	}
	trackCloser := io.Closer(nil)
	if decoder.Len() > 0 && !isZip {
		trackCloser = closer
		owned = closer == nil
	}
	pcm, originalTrack, err := stemTrackFromDecoder(StemRoleOriginal, decoder, trackCloser)
	if err != nil {
		if closer != nil {
			_ = closer.Close()
			owned = false
		}
		if streamCloser, closeOK := decoder.(interface{ Close() error }); closeOK {
			_ = streamCloser.Close()
		}
		return PCM{}, StemTrack{}, false, fmt.Errorf("decode song %s: %w", songID, err)
	}
	return pcm, originalTrack, remote, nil
}

func (e *Engine) decodeSong(ctx context.Context, songID string) (*loadedMedia, error) {
	song, err := e.resolveSong(ctx, songID)
	if err != nil {
		return nil, err
	}
	// Cached stem metadata is a fast local lookup. Resolve it before touching
	// the original so stem media can be opened in parallel with it.
	var stemPaths model.StemPaths
	stemsAvailable := false
	if e.stemResolver != nil {
		if stems, ok, resolveErr := e.stemResolver.ResolveStems(ctx, songID); resolveErr == nil && ok {
			stemPaths, stemsAvailable = stems, true
		}
	}
	// Remote readers can remain installed in the player after this command
	// returns. Give them a playback-lifetime context that still follows request
	// cancellation throughout decoder setup, then detach it only once the media
	// is ready; loadedMedia.Close releases it.
	playbackCtx, playbackCancel := context.WithCancel(context.Background())
	stopWatching := context.AfterFunc(ctx, playbackCancel)
	playbackReady := false
	defer func() {
		if !playbackReady {
			stopWatching()
			playbackCancel()
		}
	}()

	type stemDecodeResult struct {
		tracks []StemTrack
		mode   model.StemMode
		err    error
	}
	var stemResults chan stemDecodeResult
	stemCancel := context.CancelFunc(nil)
	if stemsAvailable {
		stemCtx, cancel := context.WithCancel(ctx)
		stemCancel = cancel
		stemResults = make(chan stemDecodeResult, 1)
		go func() {
			tracks, mode, err := decodePlaybackStemTracks(stemCtx, e.stemOpener, stemPaths, e.parallelStemOpen)
			stemResults <- stemDecodeResult{tracks: tracks, mode: mode, err: err}
		}()
	}
	finishStems := func(cancelFirst bool) stemDecodeResult {
		if stemResults == nil {
			return stemDecodeResult{}
		}
		if cancelFirst {
			stemCancel()
		}
		result := <-stemResults
		stemCancel()
		return result
	}

	decodeOriginal := func() (*loadedMedia, bool, error) {
		pcm, originalTrack, remote, err := e.decodeOriginalTrack(ctx, playbackCtx, song, songID)
		if err != nil {
			return nil, false, err
		}
		return &loadedMedia{song: song, original: pcm, originalTrack: originalTrack, stemTracks: []StemTrack{originalTrack}}, remote, nil
	}

	if song.IsRemote() && stemsAvailable && song.DurationMS > 0 {
		stemResult := finishStems(false)
		stemResults = nil
		if stemResult.err == nil {
			if aligned, alignErr := alignStemTracksToDuration(stemResult.tracks, song.DurationMS); alignErr == nil {
				mode := stemResult.mode
				original := PCM{SampleRate: aligned[0].PCM.SampleRate, Channels: 2, DeclaredFrames: int64(aligned[0].PCM.Frames())}
				media := &loadedMedia{song: song, original: original, originalTrack: StemTrack{}, stemTracks: aligned, stemMode: &mode}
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
				media.cleanup = playbackCancel
				media.playbackCtx = playbackCtx
				playbackReady = true
				return media, nil
			}
		}
	}

	media, originalRemote, err := decodeOriginal()
	stemResult := finishStems(err != nil)
	if err != nil {
		closeStemTracks(stemResult.tracks)
		return nil, err
	}
	if stemsAvailable && stemResult.err == nil {
		if aligned, alignErr := alignStemTracksToOriginal(stemResult.tracks, media.original); alignErr == nil {
			media.stemTracks, media.stemMode = aligned, &stemResult.mode
		}
	}
	// Only start an async PCM lookahead producer for originalTrack when the
	// original track is actually the active playback stream; when cached stems
	// are active, avoid wasting remote bandwidth buffering the unused original.
	if media.stemMode == nil && originalRemote && media.originalTrack.Stream != nil {
		media.originalTrack.Stream = newBufferedDecoder(media.originalTrack.Stream)
		media.stemTracks = []StemTrack{media.originalTrack}
	}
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
	media.cleanup = playbackCancel
	media.playbackCtx = playbackCtx
	playbackReady = true
	return media, nil
}

func (e *Engine) decodePlaybackSong(ctx context.Context, songID string) (*loadedMedia, error) {
	if sourceID, remoteTrackID, ok := model.ParseStreamingQueueID(songID); ok {
		if e.streamingPreviewResolver == nil {
			return nil, errors.New("audio: no streaming preview resolver configured")
		}
		preview, err := e.streamingPreviewResolver.Preview(ctx, sourceID, remoteTrackID)
		if err != nil {
			return nil, err
		}
		return e.mediaForPreview(ctx, preview)
	}
	return e.decodeSong(ctx, songID)
}

// LoadStems resolves the current song's cached separated stems and attaches
// them without restarting playback. It is the backend equivalent of the Tauri
// load_stems command after a separation job finishes.
func (e *Engine) LoadStems(ctx context.Context) (model.PlaybackSnapshot, error) {
	if err := queueContextReady(ctx); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	if locked(&e.mu, func() bool { return e.videoActiveLocked() }) {
		return e.Snapshot(ctx)
	}
	e.mu.Lock()
	songID := ""
	if e.songID != nil {
		songID = *e.songID
	}
	resolver := e.stemResolver
	e.mu.Unlock()
	if songID == "" {
		return model.PlaybackSnapshot{}, ErrNoTrack
	}
	if resolver == nil {
		return model.PlaybackSnapshot{}, errors.New("audio: no stem resolver configured")
	}
	stems, ok, err := resolver.ResolveStems(ctx, songID)
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	if !ok {
		return model.PlaybackSnapshot{}, errors.New("audio: no cached stems for the loaded song")
	}
	return e.AttachStems(ctx, songID, stems)
}

func (e *Engine) AttachStems(ctx context.Context, songID string, stems model.StemPaths) (model.PlaybackSnapshot, error) {
	if err := queueContextReady(ctx); err != nil {
		return model.PlaybackSnapshot{}, err
	}
	e.mu.Lock()
	loaded := e.media != nil && e.songID != nil && *e.songID == songID
	var original PCM
	if loaded {
		original = e.media.original
	}
	e.mu.Unlock()
	if !loaded {
		return model.PlaybackSnapshot{}, errors.New("audio: stems do not belong to the loaded song")
	}
	tracks, mode, err := decodePlaybackStemTracks(ctx, e.stemOpener, stems, e.parallelStemOpen)
	if err == nil {
		tracks, err = alignStemTracksToOriginal(tracks, original)
	}
	if err != nil {
		return model.PlaybackSnapshot{}, err
	}
	attachOK := false
	defer func() {
		if !attachOK {
			closeStemTracks(tracks)
		}
	}()
	return e.mutateSnapshot(func() error {
		if e.media == nil || e.songID == nil || *e.songID != songID {
			return errors.New("audio: stems do not belong to the loaded song")
		}
		if e.mixer == nil {
			return ErrNoTrack
		}
		positionMS := e.positionMSLocked(nil)
		frame := int64(positionMS) * int64(e.mixer.SampleRate()) / 1000
		if err := e.mixer.SetStemTracksAtFrame(tracks, frame); err != nil {
			return err
		}
		if e.player != nil {
			e.player.Seek(time.Duration(positionMS) * time.Millisecond)
		}
		e.mixer.SetStemLevels(e.levels)
		e.resetClockLocked(positionMS)
		if e.media.stemMode != nil {
			closeStemTracks(e.media.stemTracks)
		}
		e.media.stemTracks, e.media.stemMode = tracks, &mode
		attachOK = true
		return nil
	})
}

func stemTrackIsEmpty(track StemTrack) bool {
	return track.Stream == nil && len(track.PCM.Samples) == 0
}

func (e *Engine) decodeLazyOriginal(ctx context.Context, media *loadedMedia) (PCM, StemTrack, context.CancelFunc, error) {
	parent := media.playbackCtx
	if parent == nil {
		parent = context.Background()
	}
	lazyCtx, lazyCancel := context.WithCancel(parent)
	stopWatching := context.AfterFunc(ctx, lazyCancel)
	keep := false
	defer func() {
		if !keep {
			stopWatching()
			lazyCancel()
		}
	}()
	pcm, track, remote, err := e.decodeOriginalTrack(ctx, lazyCtx, media.song, media.song.Hash)
	if err != nil {
		return PCM{}, StemTrack{}, nil, err
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			closeStemTrack(track)
		}
	}()
	if err := ctx.Err(); err != nil {
		return PCM{}, StemTrack{}, nil, err
	}
	if !stopWatching() || lazyCtx.Err() != nil {
		if err := ctx.Err(); err != nil {
			return PCM{}, StemTrack{}, nil, err
		}
		return PCM{}, StemTrack{}, nil, context.Canceled
	}
	if remote && track.Stream != nil {
		track.Stream = newBufferedDecoder(track.Stream)
	}
	closeOnError = false
	keep = true
	return pcm, track, lazyCancel, nil
}

// DisableStems switches playback back to the original mix.
func (e *Engine) DisableStems(ctx context.Context) (model.PlaybackSnapshot, error) {
	return e.DetachStems(ctx)
}

func (e *Engine) DetachStems(ctx context.Context) (model.PlaybackSnapshot, error) {
	e.mu.Lock()
	media := e.media
	generation := e.generation
	lazyOriginal := media != nil && stemTrackIsEmpty(media.originalTrack)
	e.mu.Unlock()

	var pcm PCM
	var lazyTrack StemTrack
	var lazyCancel context.CancelFunc
	if lazyOriginal {
		var err error
		pcm, lazyTrack, lazyCancel, err = e.decodeLazyOriginal(ctx, media)
		if err != nil {
			return model.PlaybackSnapshot{}, err
		}
		installed := false
		defer func() {
			if !installed {
				lazyCancel()
				closeStemTrack(lazyTrack)
			}
		}()
		return e.mutateSnapshot(func() error {
			if e.media == nil {
				return ErrNoTrack
			}
			if e.media != media || e.generation != generation {
				return errors.New("audio: playback changed while loading original")
			}
			if stemTrackIsEmpty(e.media.originalTrack) {
				e.media.original, e.media.originalTrack = pcm, lazyTrack
				previousCleanup := e.media.cleanup
				e.media.cleanup = func() {
					lazyCancel()
					if previousCleanup != nil {
						previousCleanup()
					}
				}
				installed = true
			}
			originalTracks := []StemTrack{e.media.originalTrack}
			positionMS := e.positionMSLocked(nil)
			if e.mixer != nil {
				frame := int64(positionMS) * int64(e.mixer.SampleRate()) / 1000
				if err := e.mixer.SetStemTracksAtFrame(originalTracks, frame); err != nil {
					return err
				}
				if e.player != nil {
					e.player.Seek(time.Duration(positionMS) * time.Millisecond)
				}
				e.mixer.SetStemLevels(e.levels)
			}
			oldTracks, hadStems := e.media.stemTracks, e.media.stemMode != nil
			e.media.stemTracks, e.media.stemMode = originalTracks, nil
			if hadStems {
				closeStemTracks(oldTracks)
			}
			e.resetClockLocked(positionMS)
			return nil
		})
	}

	return e.mutateSnapshot(func() error {
		if e.media == nil {
			return ErrNoTrack
		}
		originalTracks := []StemTrack{e.media.originalTrack}
		positionMS := e.positionMSLocked(nil)
		if e.mixer != nil {
			frame := int64(positionMS) * int64(e.mixer.SampleRate()) / 1000
			if err := e.mixer.SetStemTracksAtFrame(originalTracks, frame); err != nil {
				return err
			}
			if e.player != nil {
				e.player.Seek(time.Duration(positionMS) * time.Millisecond)
			}
			e.mixer.SetStemLevels(e.levels)
		}
		oldTracks, hadStems := e.media.stemTracks, e.media.stemMode != nil
		e.media.stemTracks, e.media.stemMode = originalTracks, nil
		if hadStems {
			closeStemTracks(oldTracks)
		}
		e.resetClockLocked(positionMS)
		return nil
	})
}

// PrefetchSong debounces selection-driven remote warmup. It is best-effort and
// never blocks the UI thread.
func (e *Engine) PrefetchSong(songID string) {
	if songID == "" || model.IsYouTubeQueueID(songID) {
		return
	}
	if _, _, streaming := model.ParseStreamingQueueID(songID); streaming {
		return
	}
	e.mu.Lock()
	if e.closeCtx.Err() != nil ||
		(e.songID != nil && *e.songID == songID) ||
		(e.media != nil && e.media.song.Hash == songID) ||
		(e.prepared != nil && e.prepared.requestSong == songID) {
		e.mu.Unlock()
		return
	}
	if e.prefetchTimer != nil {
		e.prefetchTimer.Stop()
		e.prefetchTimer = nil
	}
	if e.prefetchCancel != nil {
		e.prefetchCancel()
		e.prefetchCancel = nil
	}
	e.prefetchSeq++
	seq := e.prefetchSeq
	e.prefetchTimer = time.AfterFunc(120*time.Millisecond, func() { e.startPrefetch(seq, songID) })
	e.mu.Unlock()
}

func (e *Engine) startPrefetch(seq uint64, songID string) {
	e.mu.Lock()
	if seq != e.prefetchSeq || e.closeCtx.Err() != nil {
		e.mu.Unlock()
		return
	}
	e.prefetchTimer = nil
	ctx, cancel := context.WithCancel(e.closeCtx)
	done := make(chan struct{})
	previousDone := e.prefetchDone
	e.prefetchCancel, e.prefetchDone = cancel, done
	e.mu.Unlock()

	go func() {
		defer close(done)
		if previousDone != nil {
			<-previousDone
		}
		if ctx.Err() == nil {
			e.runPrefetch(ctx, songID)
		}
		e.mu.Lock()
		if e.prefetchDone == done {
			e.prefetchCancel, e.prefetchDone = nil, nil
		}
		e.mu.Unlock()
	}()
}

func appendStemPath(paths []string, path *string) []string {
	if path != nil && *path != "" {
		return append(paths, *path)
	}
	return paths
}

func warmReaderHead(reader io.Reader) {
	if warmer, ok := reader.(interface{ WarmAhead(uint64) }); ok {
		warmer.WarmAhead(256 << 10)
	}
	_, _ = io.ReadFull(reader, make([]byte, 64<<10))
}

func (e *Engine) warmStemHead(ctx context.Context, path string) {
	if path == "" || filepath.IsAbs(path) {
		return
	}
	open := e.stemOpener
	if open == nil {
		open = openLocalStem
	}
	warmCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	reader, err := open(warmCtx, path)
	if err != nil {
		return
	}
	defer reader.Close()
	warmReaderHead(reader)
}

func (e *Engine) warmOriginalHead(ctx context.Context, song model.Song) {
	if e.remoteRangeResolver == nil {
		return
	}
	warmCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var reader io.ReadSeekCloser
	var err error
	if background, ok := e.remoteRangeResolver.(backgroundRangeResolver); ok {
		reader, _, err = background.OpenBackgroundRangeReader(warmCtx, song.Hash)
	} else {
		reader, _, err = e.remoteRangeResolver.OpenRangeReader(warmCtx, song.Hash)
	}
	if err != nil {
		return
	}
	defer reader.Close()
	warmReaderHead(reader)
}

func (e *Engine) runPrefetch(ctx context.Context, songID string) {
	song, err := e.resolveSong(ctx, songID)
	if err != nil || !song.IsRemote() {
		return
	}
	stemPaths := []string{}
	if e.stemResolver != nil {
		if stems, ok, resolveErr := e.stemResolver.ResolveStems(ctx, songID); resolveErr == nil && ok {
			stemPaths = appendStemPath(stemPaths, stems.Vocals)
			stemPaths = appendStemPath(stemPaths, stems.Accomp)
			stemPaths = appendStemPath(stemPaths, stems.Drums)
			stemPaths = appendStemPath(stemPaths, stems.Bass)
			stemPaths = appendStemPath(stemPaths, stems.Other)
		}
	}
	if warmer, ok := e.remoteRangeResolver.(remoteSongWarmer); ok {
		warmer.WarmMedia(ctx, songID, stemPaths, 256<<10)
		return
	}
	if len(stemPaths) != 0 {
		for _, path := range stemPaths {
			e.warmStemHead(ctx, path)
		}
		return
	}
	e.warmOriginalHead(ctx, song)
}

func (e *Engine) invalidatePreloadLocked() {
	e.preloadToken++
	if e.preloadCancel != nil {
		e.preloadCancel()
		e.preloadCancel = nil
	}
	e.preloadPendingEntry = ""
	e.preloadDone = nil
	e.preloadFailure.entryID, e.preloadFailure.err = "", nil
	if e.prepared != nil {
		e.prepared.media.Close()
		e.prepared = nil
	}
}

// kickPreload keeps the queue head decoded before the crossfade window.
func (e *Engine) kickPreload() {
	e.mu.Lock()
	if e.closeCtx.Err() != nil {
		e.mu.Unlock()
		return
	}
	next := e.QueueCoordinator.Peek()
	if next == nil || model.IsYouTubeQueueID(next.SongID) {
		e.invalidatePreloadLocked()
		e.mu.Unlock()
		return
	}
	if e.prepared != nil && e.prepared.queueEntryID == next.ID {
		e.mu.Unlock()
		return
	}
	if e.preloadPendingEntry == next.ID || e.preloadFailure.entryID == next.ID {
		e.mu.Unlock()
		return
	}
	e.invalidatePreloadLocked()
	entryID, songID := next.ID, next.SongID
	e.preloadToken++
	token := e.preloadToken
	ctx, cancel := context.WithCancel(e.closeCtx)
	done := make(chan struct{})
	e.preloadCancel, e.preloadPendingEntry, e.preloadDone = cancel, entryID, done
	e.mu.Unlock()

	go func() {
		defer close(done)
		media, err := e.decodePlaybackSong(ctx, songID)
		keep := false
		e.mu.Lock()
		if token == e.preloadToken && e.preloadPendingEntry == entryID {
			e.preloadPendingEntry, e.preloadCancel, e.preloadDone = "", nil, nil
			if err != nil {
				// Only a dead stream is skipped; a library song retries when played.
				if _, _, stream := model.ParseStreamingQueueID(songID); stream {
					e.preloadFailure.entryID, e.preloadFailure.err = entryID, err
				}
			} else {
				head := e.QueueCoordinator.Peek()
				if head != nil && head.ID == entryID {
					if e.prepared != nil {
						e.prepared.media.Close()
					}
					e.prepared = &preparedMedia{media: media, requestSong: songID, queueEntryID: entryID}
					keep = true
				}
			}
		}
		e.mu.Unlock()
		if !keep && media != nil {
			media.Close()
		}
	}()
}
