package audio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sync"
	"sync/atomic"

	mygoaudio "github.com/egoist/mygo/audio"
	"github.com/thedavidweng/openkara/internal/model"
)

// StemResolver finds complete cached stem artifacts for a song.
type StemResolver interface {
	ResolveStems(ctx context.Context, songID string) (stems model.StemPaths, ok bool, err error)
}

type StemResolverFunc func(ctx context.Context, songID string) (model.StemPaths, bool, error)

func (f StemResolverFunc) ResolveStems(ctx context.Context, songID string) (model.StemPaths, bool, error) {
	return f(ctx, songID)
}

func WithStemResolver(resolver StemResolver) EngineOption {
	return func(engine *Engine) { engine.stemResolver = resolver }
}

// StemOpener opens a stem path from a StemResolver. Without one, stems are
// local files.
type StemOpener func(ctx context.Context, path string) (io.ReadSeekCloser, error)

func WithStemOpener(open StemOpener) EngineOption {
	return func(engine *Engine) { engine.stemOpener, engine.parallelStemOpen = open, false }
}

// WithParallelStemOpener installs a thread-safe stem opener and opens stems concurrently.
func WithParallelStemOpener(open StemOpener) EngineOption {
	return func(engine *Engine) { engine.stemOpener, engine.parallelStemOpen = open, true }
}

func openLocalStem(_ context.Context, path string) (io.ReadSeekCloser, error) { return os.Open(path) }

func closeStemTrack(track StemTrack) {
	// Close the storage handle first: for a remote playback context this cancels
	// any network read the stream producer is currently blocked in.
	if track.Closer != nil {
		_ = track.Closer.Close()
	}
	if closer, ok := track.Stream.(interface{ Close() error }); ok {
		_ = closer.Close()
	}
}

func closeStemTracks(tracks []StemTrack) {
	// Close storage handles as a group before waiting for stream producers. The
	// playback cancel closer for separated stems releases their shared context
	// only after every handle has been closed.
	for _, track := range tracks {
		if track.Closer != nil {
			_ = track.Closer.Close()
		}
	}
	for _, track := range tracks {
		if closer, ok := track.Stream.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
	}
}

func stemTrackFromDecoder(role StemRole, decoder mygoaudio.Decoder, closer io.Closer) (PCM, StemTrack, error) {
	pcm := PCM{SampleRate: decoder.SampleRate(), Channels: decoder.Channels(), DeclaredFrames: decoder.Len()}
	if decoder.Len() > 0 {
		if err := pcm.Validate(); err != nil {
			return PCM{}, StemTrack{}, err
		}
		return pcm, StemTrack{Role: role, PCM: pcm, Stream: decoder, Closer: closer, Volume: 1}, nil
	}
	decoded, err := decodeMyGoDecoder(decoder)
	if err != nil {
		return PCM{}, StemTrack{}, err
	}
	pcm = decoded.Stereo()
	return pcm, StemTrack{Role: role, PCM: pcm, Volume: 1}, nil
}

func decodeStemFile(path string, role StemRole) (StemTrack, error) {
	return decodeStem(context.Background(), openLocalStem, path, role)
}

type setupContextReadSeekCloser struct {
	ctx      context.Context
	file     io.ReadSeekCloser
	detached atomic.Bool
}

func (r *setupContextReadSeekCloser) setupErr() error {
	if !r.detached.Load() && r.ctx != nil {
		return r.ctx.Err()
	}
	return nil
}

func (r *setupContextReadSeekCloser) Read(p []byte) (int, error) {
	if err := r.setupErr(); err != nil {
		return 0, err
	}
	return r.file.Read(p)
}

func (r *setupContextReadSeekCloser) Seek(offset int64, whence int) (int64, error) {
	if err := r.setupErr(); err != nil {
		return 0, err
	}
	return r.file.Seek(offset, whence)
}

func (r *setupContextReadSeekCloser) Close() error { return r.file.Close() }
func (r *setupContextReadSeekCloser) detach()      { r.detached.Store(true) }

func decodeOpenedStem(ctx context.Context, file io.ReadSeekCloser, role StemRole) (StemTrack, error) {
	remote := isRemoteReader(file)
	setup := &setupContextReadSeekCloser{ctx: ctx, file: file}
	decoder, _, err := openAudioDecoder(setup, remote, 0)
	if err != nil {
		_ = file.Close()
		return StemTrack{}, err
	}
	if remote && decoder.Len() > 0 {
		decoder = newBufferedDecoder(decoder)
	}
	_, track, err := stemTrackFromDecoder(role, decoder, file)
	if err == nil {
		setup.detach()
	}
	if err != nil || track.Stream == nil {
		_ = file.Close()
		if closer, ok := decoder.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
	}
	return track, err
}

func decodeStem(ctx context.Context, open StemOpener, path string, role StemRole) (StemTrack, error) {
	file, err := open(ctx, path)
	if err != nil {
		return StemTrack{}, err
	}
	return decodeOpenedStem(ctx, file, role)
}

func decodeStemTracks(ctx context.Context, open StemOpener, stems model.StemPaths, parallelOpener ...bool) ([]StemTrack, model.StemMode, error) {
	if open == nil {
		open = openLocalStem
	}
	type ref struct {
		path *string
		role StemRole
	}
	refs := []ref{}
	mode := model.StemModeTwo
	if stems.Vocals != nil && stems.Accomp != nil && stems.Drums == nil && stems.Bass == nil && stems.Other == nil {
		refs = []ref{{stems.Vocals, StemRoleVocals}, {stems.Accomp, StemRoleAccompaniment}}
	} else if stems.Vocals != nil && stems.Drums != nil && stems.Bass != nil && stems.Other != nil {
		mode = model.StemModeFour
		refs = []ref{{stems.Vocals, StemRoleVocals}, {stems.Drums, StemRoleDrums}, {stems.Bass, StemRoleBass}, {stems.Other, StemRoleOther}}
	} else {
		return nil, "", errors.New("audio: stems must be either vocals+accompaniment or vocals+drums+bass+other")
	}

	// StemOpener is not required to be thread-safe (and tests use capturing
	// openers), so by default invoke it in manifest order. Each worker starts
	// decoder setup as soon as its own open returns; a thread-safe parallel
	// opener also overlaps the open calls themselves.
	type result struct {
		track StemTrack
		err   error
	}
	decodeCtx, cancel := context.WithCancel(ctx)
	results := make([]result, len(refs))
	var openMu sync.Mutex
	openCond := sync.NewCond(&openMu)
	nextOpen := 0
	cancelDecode := func() {
		cancel()
		openMu.Lock()
		openCond.Broadcast()
		openMu.Unlock()
	}
	parallel := len(parallelOpener) != 0 && parallelOpener[0]
	var wg sync.WaitGroup
	for i := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			openMu.Lock()
			for !parallel && i != nextOpen && decodeCtx.Err() == nil {
				openCond.Wait()
			}
			if err := decodeCtx.Err(); err != nil {
				openMu.Unlock()
				results[i] = result{err: err}
				return
			}
			var file io.ReadSeekCloser
			var err error
			if parallel {
				openMu.Unlock()
				file, err = open(decodeCtx, *refs[i].path)
			} else {
				file, err = open(ctx, *refs[i].path)
				nextOpen++
				openCond.Broadcast()
				openMu.Unlock()
			}
			var track StemTrack
			if err == nil {
				track, err = decodeOpenedStem(decodeCtx, file, refs[i].role)
			}
			results[i] = result{track: track, err: err}
			if err != nil {
				cancelDecode()
			}
		}()
	}
	wg.Wait()
	cancelDecode()
	tracks := make([]StemTrack, len(refs))
	failed := false
	var firstErr error
	for i, result := range results {
		tracks[i] = result.track
		if result.err != nil && !failed {
			failed, firstErr = true, result.err
		}
	}
	if failed {
		closeStemTracks(tracks)
		return nil, "", firstErr
	}
	return tracks, mode, nil
}

const stemTimelineToleranceMS = 75

func stemTrackRate(track StemTrack) int     { return track.PCM.SampleRate }
func stemTrackFrames(track StemTrack) int64 { return int64(track.PCM.Frames()) }
func validateOneStemTrack(track StemTrack) error {
	if stemTrackFrames(track) < 0 {
		return errors.New("audio: stem frame count must be known")
	}
	return track.PCM.Validate()
}

func stemTrackToMemory(track StemTrack) (StemTrack, error) {
	if track.Stream == nil {
		return track, nil
	}
	pcm, err := decodeMyGoDecoder(track.Stream)
	closeStemTrack(track)
	if err != nil {
		return StemTrack{}, err
	}
	track.Stream, track.Closer = nil, nil
	track.PCM = pcm.Stereo()
	return track, nil
}

func alignStemTrack(track StemTrack, targetRate int, targetFrames int64, tolerance float64) (StemTrack, error) {
	if track.Stream != nil && stemTrackRate(track) != targetRate {
		var err error
		if track, err = stemTrackToMemory(track); err != nil {
			return track, fmt.Errorf("decode %s stem for resampling: %w", track.Role, err)
		}
	}
	if track.Stream == nil {
		track = normalizeStemTrack(track)
		pcm := track.PCM
		if pcm.SampleRate != targetRate {
			samples, err := ResampleSinc(pcm.Samples, pcm.Channels, pcm.SampleRate, targetRate)
			if err != nil {
				return track, fmt.Errorf("resample %s stem: %w", track.Role, err)
			}
			pcm = PCM{SampleRate: targetRate, Channels: pcm.Channels, Samples: samples}
		}
		frames := int64(pcm.Frames())
		if math.Abs(float64(frames-targetFrames)) > tolerance {
			return track, fmt.Errorf("stem timeline mismatch: %s frames %d != original frames %d", track.Role, frames, targetFrames)
		}
		if frames < targetFrames {
			pcm.Samples = append(pcm.Samples, make([]float32, int(targetFrames-frames)*pcm.Channels)...)
		} else if frames > targetFrames {
			pcm.Samples = pcm.Samples[:int(targetFrames)*pcm.Channels]
		}
		track.PCM = pcm
		return track, nil
	}
	frames := stemTrackFrames(track)
	if math.Abs(float64(frames-targetFrames)) > tolerance {
		return track, fmt.Errorf("stem timeline mismatch: %s frames %d != original frames %d", track.Role, frames, targetFrames)
	}
	track.PCM.DeclaredFrames = targetFrames
	return track, nil
}

func alignStemTracksToOriginal(tracks []StemTrack, original PCM) ([]StemTrack, error) {
	if len(tracks) == 0 {
		return nil, errors.New("audio: at least one stem track is required")
	}
	if err := original.Validate(); err != nil {
		return nil, err
	}
	failed := true
	defer func() {
		if failed {
			closeStemTracks(tracks)
		}
	}()
	duration := uint64(0)
	if rate := stemTrackRate(tracks[0]); rate > 0 {
		duration = uint64(stemTrackFrames(tracks[0])) * 1000 / uint64(rate)
	}
	if duration > original.DurationMS()+stemTimelineToleranceMS || duration+stemTimelineToleranceMS < original.DurationMS() {
		return nil, fmt.Errorf("stem timeline mismatch: stems duration %dms != original duration %dms", duration, original.DurationMS())
	}
	targetRate := original.SampleRate
	targetFrames := int64(original.Frames())
	tolerance := float64(max(2, targetRate*stemTimelineToleranceMS/1000))
	aligned := make([]StemTrack, len(tracks))
	for i, track := range tracks {
		if err := validateOneStemTrack(track); err != nil {
			return nil, err
		}
		var err error
		if aligned[i], err = alignStemTrack(track, targetRate, targetFrames, tolerance); err != nil {
			return nil, err
		}
	}
	failed = false
	return aligned, nil
}

// alignStemTracksToDuration validates separated stems against the duration in
// library metadata when the original media has not been opened yet.
func alignStemTracksToDuration(tracks []StemTrack, durationMS int64) ([]StemTrack, error) {
	if len(tracks) == 0 {
		return nil, errors.New("audio: at least one stem track is required")
	}
	if durationMS <= 0 {
		return nil, errors.New("audio: song duration must be positive")
	}
	failed := true
	defer func() {
		if failed {
			closeStemTracks(tracks)
		}
	}()
	for _, track := range tracks {
		if err := validateOneStemTrack(track); err != nil {
			return nil, err
		}
	}
	targetRate := stemTrackRate(tracks[0])
	targetFrames := stemTrackFrames(tracks[0])
	if targetRate <= 0 {
		return nil, errors.New("audio: stem sample rate must be positive")
	}
	duration := uint64(targetFrames) * 1000 / uint64(targetRate)
	wantDuration := uint64(durationMS)
	if duration > wantDuration+stemTimelineToleranceMS || duration+stemTimelineToleranceMS < wantDuration {
		return nil, fmt.Errorf("stem timeline mismatch: stems duration %dms != song duration %dms", duration, wantDuration)
	}
	tolerance := float64(max(2, targetRate*stemTimelineToleranceMS/1000))
	aligned := make([]StemTrack, len(tracks))
	for i, track := range tracks {
		var err error
		if aligned[i], err = alignStemTrack(track, targetRate, targetFrames, tolerance); err != nil {
			return nil, err
		}
	}
	failed = false
	return aligned, nil
}

type playbackCancelGroup struct {
	mu        sync.Mutex
	remaining int
	cancel    context.CancelFunc
}

func (g *playbackCancelGroup) closeOne() {
	g.mu.Lock()
	g.remaining--
	remaining := g.remaining
	g.mu.Unlock()
	if remaining == 0 {
		g.cancel()
	}
}

type playbackCancelCloser struct {
	closer io.Closer
	group  *playbackCancelGroup
	once   sync.Once
}

func (c *playbackCancelCloser) Close() error {
	var err error
	if c.closer != nil {
		err = c.closer.Close()
	}
	c.once.Do(func() { c.group.closeOne() })
	return err
}

// decodePlaybackStemTracks decodes stems with a context that follows request
// cancellation during setup, then survives the request for as long as the
// decoded tracks are installed. Closing the full track set releases that context.
func decodePlaybackStemTracks(ctx context.Context, open StemOpener, stems model.StemPaths, parallelOpener ...bool) ([]StemTrack, model.StemMode, error) {
	playbackCtx, cancel := context.WithCancel(context.Background())
	stopWatching := context.AfterFunc(ctx, cancel)
	tracks, mode, err := decodeStemTracks(playbackCtx, open, stems, parallelOpener...)
	if err != nil {
		stopWatching()
		cancel()
		return nil, "", err
	}
	if ctx.Err() != nil {
		stopWatching()
		cancel()
		closeStemTracks(tracks)
		return nil, "", ctx.Err()
	}
	if !stopWatching() || playbackCtx.Err() != nil {
		cancel()
		closeStemTracks(tracks)
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		return nil, "", context.Canceled
	}
	if len(tracks) == 0 {
		cancel()
		return tracks, mode, nil
	}
	// Tracks can be converted to memory while they are aligned. Cancel the
	// playback context only after every original track handle has been closed,
	// regardless of the order those conversions happen in.
	group := &playbackCancelGroup{remaining: len(tracks), cancel: cancel}
	for i := range tracks {
		tracks[i].Closer = &playbackCancelCloser{closer: tracks[i].Closer, group: group}
	}
	return tracks, mode, nil
}
