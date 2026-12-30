package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mygovorbis "github.com/egoist/mygo/audio/vorbis"
	gxaudio "github.com/faide/goxiph/audio"
	gxvorbis "github.com/faide/goxiph/vorbis"
	"github.com/faide/goxiph/vorbiscomment"
	"github.com/thedavidweng/openkara/internal/model"
)

const testSilenceMP3FrameHex = "fffb40c40000000000000000000000000000000000496e666f0000000f000000280000110a00101016161d1d1d23232929292f2f3535353b3b41414148484e4e4e54545a5a5a60606666666c6c72727279797f7f7f85858b8b8b91919797979d9da3a3a3aaaab0b0b0b6b6bcbcbcc2c2c8c8c8ceced5d5d5dbdbe1e1e1e7e7edededf3f3f9f9f9ffff000000004c61766336332e323400000000000000000000000024057c000000000000110a157c3d910000000000"

func repeatedMP3ForTest(t *testing.T, frames int, withID3 bool) []byte {
	t.Helper()
	frame, err := hex.DecodeString(testSilenceMP3FrameHex)
	if err != nil || len(frame) != 182 {
		t.Fatalf("bad embedded MP3 frame: %v len=%d", err, len(frame))
	}
	// The embedded frame carries a Lava Info header for a much shorter file.
	// Clear its flags so these CBR tests use the exact frame-size seek path.
	frame[28] = 0
	stream := bytes.Repeat(frame, frames)
	if !withID3 {
		return stream
	}
	out := make([]byte, 0, len(stream)+10)
	out = append(out, 'I', 'D', '3', 4, 0, 0, 0, 0, 0, 0)
	return append(out, stream...)
}

type countingSlowReadSeeker struct {
	reader *bytes.Reader
	delay  time.Duration

	mu      sync.Mutex
	reads   int
	seekPos []int64
}

func newCountingSlowReadSeeker(data []byte, delay time.Duration) *countingSlowReadSeeker {
	return &countingSlowReadSeeker{reader: bytes.NewReader(data), delay: delay}
}

func (r *countingSlowReadSeeker) Read(p []byte) (int, error) {
	r.mu.Lock()
	r.reads++
	r.mu.Unlock()
	if r.delay > 0 {
		time.Sleep(r.delay)
	}
	return r.reader.Read(p)
}

func (r *countingSlowReadSeeker) Seek(offset int64, whence int) (int64, error) {
	pos, err := r.reader.Seek(offset, whence)
	r.mu.Lock()
	r.seekPos = append(r.seekPos, pos)
	r.mu.Unlock()
	return pos, err
}

func (r *countingSlowReadSeeker) readCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reads
}

func (r *countingSlowReadSeeker) sawSeekInRange(start, end int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, pos := range r.seekPos {
		if pos >= start && pos <= end {
			return true
		}
	}
	return false
}

func TestFastMP3OpensWithoutScanningAndSeeksCBR(t *testing.T) {
	const mpegFrames = 12000
	data := repeatedMP3ForTest(t, mpegFrames, true)
	reader := newCountingSlowReadSeeker(data, time.Millisecond)
	started := time.Now()
	decoder, format, err := openAudioDecoder(reader, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if format != "mp3" {
		t.Fatalf("format=%q", format)
	}
	initialReads := reader.readCount()
	if initialReads > 2 {
		t.Fatalf("fast open used %d reads; want at most 2", initialReads)
	}
	if elapsed := time.Since(started); elapsed > 150*time.Millisecond {
		t.Fatalf("fast open took %v with 1ms reads", elapsed)
	}
	if decoder.SampleRate() != 44100 || decoder.Channels() != 2 {
		t.Fatalf("bad stream format: rate=%d channels=%d", decoder.SampleRate(), decoder.Channels())
	}
	if decoder.Len() < int64(mpegFrames-100)*1152 {
		t.Fatalf("length not estimated from stream size: %d", decoder.Len())
	}
	buf := make([]float32, 4096)
	n, err := decoder.Read(buf)
	if err != nil || n == 0 {
		t.Fatalf("decode PCM n=%d err=%v", n, err)
	}

	targetFrame := int64(1152 * 5000)
	if err := decoder.SetPosition(targetFrame); err != nil {
		t.Fatal(err)
	}
	// Three compressed 182-byte frames of preroll before MPEG frame 5000, plus
	// the zero-length ID3v2 header.
	wantScanPosition := int64(10 + (5000-3)*182)
	if !reader.sawSeekInRange(wantScanPosition-182, wantScanPosition) {
		t.Fatalf("accurate CBR preroll scan near position %d was not used", wantScanPosition)
	}
	n, err = decoder.Read(buf)
	if err != nil || n == 0 {
		t.Fatalf("decode after seek n=%d err=%v", n, err)
	}
}

func TestFastMP3UsesXingFramesAndTOC(t *testing.T) {
	const mpegFrames = 12000
	frame, err := hex.DecodeString(testSilenceMP3FrameHex)
	if err != nil {
		t.Fatal(err)
	}
	// Update the mono MPEG-1 Info header embedded at byte 21: flags are at 25,
	// frame count at 29, byte count at 33, and the 100-byte TOC at 37.
	streamBytes := len(frame) * mpegFrames
	binary.BigEndian.PutUint32(frame[29:33], mpegFrames)
	binary.BigEndian.PutUint32(frame[33:37], uint32(streamBytes))
	for i := 0; i < 100; i++ {
		frame[37+i] = byte(i * 256 / 100)
	}
	reader := newCountingSlowReadSeeker(bytes.Repeat(frame, mpegFrames), 0)
	decoder, format, err := openAudioDecoder(reader, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if format != "mp3" {
		t.Fatalf("format=%q", format)
	}
	if want := int64(mpegFrames * 1152); decoder.Len() != want {
		t.Fatalf("Xing length=%d want %d", decoder.Len(), want)
	}
	if reader.readCount() > 2 {
		t.Fatalf("Xing open used %d reads", reader.readCount())
	}
	if err := decoder.SetPosition(int64(1152 * 6000)); err != nil {
		t.Fatal(err)
	}
	buf := make([]float32, 2048)
	if n, err := decoder.Read(buf); err != nil || n == 0 {
		t.Fatalf("decode after Xing seek n=%d err=%v", n, err)
	}
}

type controlledStreamingDecoder struct {
	frames   int64
	channels int

	mu       sync.Mutex
	position int64

	stallArmed atomic.Bool
	stalled    chan struct{}
	release    chan struct{}
	seekCalls  atomic.Int64
	closeCalls atomic.Int64
	seeks      chan int64
}

func newControlledStreamingDecoder(frames int64, channels int) *controlledStreamingDecoder {
	return &controlledStreamingDecoder{
		frames:   frames,
		channels: channels,
		stalled:  make(chan struct{}),
		release:  make(chan struct{}),
		seeks:    make(chan int64, 8),
	}
}

func (d *controlledStreamingDecoder) SampleRate() int { return 1000 }
func (d *controlledStreamingDecoder) Channels() int   { return d.channels }
func (d *controlledStreamingDecoder) Len() int64      { return d.frames }

func (d *controlledStreamingDecoder) Read(dst []float32) (int, error) {
	if d.stallArmed.CompareAndSwap(true, false) {
		close(d.stalled)
		<-d.release
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.position >= d.frames {
		return 0, io.EOF
	}
	frames := min(len(dst)/d.channels, int(d.frames-d.position))
	for frame := 0; frame < frames; frame++ {
		value := float32((d.position+int64(frame))%997) / 997
		for channel := 0; channel < d.channels; channel++ {
			dst[frame*d.channels+channel] = value
		}
	}
	d.position += int64(frames)
	return frames * d.channels, nil
}

func (d *controlledStreamingDecoder) SetPosition(frame int64) error {
	d.seekCalls.Add(1)
	d.mu.Lock()
	d.position = frame
	d.mu.Unlock()
	d.seeks <- frame
	return nil
}

func (d *controlledStreamingDecoder) Close() error {
	d.closeCalls.Add(1)
	return nil
}

func controlledValue(frame int64) float32 { return float32(frame%997) / 997 }

func waitForCondition(t *testing.T, timeout time.Duration, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestBufferedDecoderAbsorbsNetworkStall(t *testing.T) {
	underlying := newControlledStreamingDecoder(20000, 1)
	decoder := newBufferedDecoder(underlying)
	defer decoder.Close()
	buf := make([]float32, 512)
	if n, err := decoder.Read(buf); err != nil || n != len(buf) {
		t.Fatalf("warm read n=%d err=%v", n, err)
	}
	// Let the four-second ring finish filling and arm the stall, then consume
	// enough PCM to make the producer fetch again.
	waitForCondition(t, time.Second, "initial ring fill", func() bool {
		decoder.mu.Lock()
		defer decoder.mu.Unlock()
		return decoder.count+512 >= decoder.ringFrames
	})
	underlying.stallArmed.Store(true)
	large := make([]float32, 2500)
	if n, err := decoder.Read(large); err != nil || n != len(large) {
		t.Fatalf("drain read n=%d err=%v", n, err)
	}
	select {
	case <-underlying.stalled:
	case <-time.After(time.Second):
		t.Fatal("producer did not enter the injected network stall")
	}
	stallStarted := time.Now()
	time.AfterFunc(300*time.Millisecond, func() { close(underlying.release) })
	readStarted := time.Now()
	n, err := decoder.Read(buf)
	latency := time.Since(readStarted)
	if err != nil || n != len(buf) {
		t.Fatalf("stalled read n=%d err=%v", n, err)
	}
	if latency > 30*time.Millisecond {
		t.Fatalf("buffered read waited %v during network stall", latency)
	}
	if time.Since(stallStarted) >= 300*time.Millisecond {
		t.Fatal("test did not exercise the read while the 300ms stall was active")
	}
	select {
	case <-underlying.release:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for the 300ms stall release")
	}
}

func TestBufferedDecoderSeeksAndClosesCleanly(t *testing.T) {
	underlying := newControlledStreamingDecoder(20000, 1)
	decoder := newBufferedDecoder(underlying)
	buf := make([]float32, 512)
	if n, err := decoder.Read(buf); err != nil || n != len(buf) {
		t.Fatalf("warm read n=%d err=%v", n, err)
	}
	waitForCondition(t, time.Second, "ring fill", func() bool {
		decoder.mu.Lock()
		defer decoder.mu.Unlock()
		return decoder.writeFrame >= 2048
	})

	started := time.Now()
	if err := decoder.SetPosition(1000); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Millisecond {
		t.Fatalf("in-ring seek took %v", elapsed)
	}
	if calls := underlying.seekCalls.Load(); calls != 0 {
		t.Fatalf("in-ring seek hit underlying decoder %d times", calls)
	}
	if n, err := decoder.Read(buf[:1]); err != nil || n != 1 || buf[0] != controlledValue(1000) {
		t.Fatalf("in-ring seek sample n=%d err=%v value=%v", n, err, buf[0])
	}

	if err := decoder.SetPosition(10000); err != nil {
		t.Fatal(err)
	}
	select {
	case frame := <-underlying.seeks:
		if frame != 10000 {
			t.Fatalf("underlying seek frame=%d", frame)
		}
	case <-time.After(time.Second):
		t.Fatal("out-of-ring seek did not reach underlying decoder")
	}
	waitForCondition(t, time.Second, "post-seek PCM", func() bool {
		n, err := decoder.Read(buf[:1])
		return err == nil && n == 1 && buf[0] == controlledValue(10000)
	})

	if err := decoder.Close(); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if underlying.closeCalls.Load() != 1 {
		t.Fatalf("underlying close calls=%d", underlying.closeCalls.Load())
	}
	if _, err := decoder.Read(buf); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("read after close err=%v", err)
	}
}

type immediatelyFailingDecoder struct{ err error }

func (d immediatelyFailingDecoder) SampleRate() int             { return 1000 }
func (d immediatelyFailingDecoder) Channels() int               { return 1 }
func (d immediatelyFailingDecoder) Len() int64                  { return 1000 }
func (d immediatelyFailingDecoder) Read([]float32) (int, error) { return 0, d.err }
func (d immediatelyFailingDecoder) SetPosition(int64) error     { return nil }

func TestBufferedDecoderPropagatesProducerReadError(t *testing.T) {
	want := errors.New("injected remote read failure")
	decoder := newBufferedDecoder(immediatelyFailingDecoder{err: want})
	defer decoder.Close()
	buf := make([]float32, 64)
	deadline := time.Now().Add(time.Second)
	for {
		_, err := decoder.Read(buf)
		if errors.Is(err, want) {
			return
		}
		if err != nil {
			t.Fatalf("unexpected error %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("producer read error was not propagated")
		}
	}
}

type barrierReadSeekCloser struct {
	reader   *bytes.Reader
	first    atomic.Bool
	started  *atomic.Int32
	timedOut *atomic.Bool
	release  chan struct{}
	once     *sync.Once
}

func (r *barrierReadSeekCloser) Read(p []byte) (int, error) {
	if r.first.CompareAndSwap(true, false) {
		if r.started.Add(1) == 4 {
			r.once.Do(func() { close(r.release) })
		}
		select {
		case <-r.release:
		case <-time.After(2 * time.Second):
			r.timedOut.Store(true)
			return 0, errors.New("stems were not decoded in parallel")
		}
	}
	return r.reader.Read(p)
}
func (r *barrierReadSeekCloser) Seek(offset int64, whence int) (int64, error) {
	return r.reader.Seek(offset, whence)
}
func (r *barrierReadSeekCloser) Close() error { return nil }

func TestDecodeStemTracksDecodesFourStemsInParallel(t *testing.T) {
	wav := wavBytesForTest(t, PCM{SampleRate: 8000, Channels: 2, Samples: make([]float32, 1600)})
	var started atomic.Int32
	var timedOut atomic.Bool
	release := make(chan struct{})
	var once sync.Once
	open := func(context.Context, string) (io.ReadSeekCloser, error) {
		reader := &barrierReadSeekCloser{reader: bytes.NewReader(wav), started: &started, timedOut: &timedOut, release: release, once: &once}
		reader.first.Store(true)
		return reader, nil
	}
	vocals, drums, bass, other := "vocals.wav", "drums.wav", "bass.wav", "other.wav"
	tracks, mode, err := decodeStemTracks(context.Background(), open, model.StemPaths{Vocals: &vocals, Drums: &drums, Bass: &bass, Other: &other})
	if err != nil {
		t.Fatal(err)
	}
	defer closeStemTracks(tracks)
	if mode != model.StemModeFour || len(tracks) != 4 {
		t.Fatalf("mode=%s tracks=%d", mode, len(tracks))
	}
	if started.Load() != 4 {
		t.Fatalf("parallel stem reads started=%d", started.Load())
	}
	if timedOut.Load() {
		t.Fatal("stems were not decoded in parallel")
	}
}

func TestDecodeSongRemoteSeparatedDefersOriginalUntilDetach(t *testing.T) {
	wav := wavBytesForTest(t, PCM{SampleRate: 8000, Channels: 2, Samples: make([]float32, 1600)})
	path := "remote-song"
	resolver := songResolverFunc(func(context.Context, string) (model.Song, error) {
		return model.Song{Hash: "remote-song", FilePath: &path, AudioSourceKind: model.AudioSourceOriginalRemote, DurationMS: 100}, nil
	})
	var originalOpens atomic.Int64
	remote := remoteRangeResolverFunc(func(context.Context, string) (io.ReadSeekCloser, int64, error) {
		originalOpens.Add(1)
		return nopSeekCloser{bytes.NewReader(wav)}, int64(len(wav)), nil
	})
	vocals, accomp := "stems/remote-song/vocals.wav", "stems/remote-song/accompaniment.wav"
	stems := model.StemPaths{Vocals: &vocals, Accomp: &accomp}
	stemResolver := StemResolverFunc(func(context.Context, string) (model.StemPaths, bool, error) {
		return stems, true, nil
	})
	var stemOpens atomic.Int64
	factory, _ := NewHeadlessPlayerFactory()
	engine := NewEngine(resolver, WithPlayerFactory(factory), WithRemoteRangeResolver(remote), WithStemResolver(stemResolver), WithParallelStemOpener(func(context.Context, string) (io.ReadSeekCloser, error) {
		stemOpens.Add(1)
		return nopSeekCloser{bytes.NewReader(wav)}, nil
	}))
	defer engine.Close()
	if _, err := engine.Load(context.Background(), "remote-song", 0, false); err != nil {
		t.Fatal(err)
	}
	if got := originalOpens.Load(); got != 0 {
		t.Fatalf("remote original opened %d times before stems were disabled", got)
	}
	if got := stemOpens.Load(); got != 2 {
		t.Fatalf("stem opens=%d, want 2", got)
	}
	engine.mu.Lock()
	lazy := stemTrackIsEmpty(engine.media.originalTrack)
	hasStems := engine.media.stemMode != nil
	engine.mu.Unlock()
	if !lazy || !hasStems {
		t.Fatalf("original was not lazy or stems missing: lazy=%v stems=%v", lazy, hasStems)
	}
	if _, err := engine.DisableStems(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := originalOpens.Load(); got != 1 {
		t.Fatalf("remote original opens after detach=%d, want 1", got)
	}
	engine.mu.Lock()
	installed := engine.media.originalTrack.Stream != nil || len(engine.media.originalTrack.PCM.Samples) != 0
	engine.mu.Unlock()
	if !installed {
		t.Fatal("lazy original was not installed after detach")
	}
}

func TestParallelStemOpenerOpensConcurrently(t *testing.T) {
	wav := wavBytesForTest(t, PCM{SampleRate: 8000, Channels: 2, Samples: make([]float32, 1600)})
	var opens atomic.Int64
	open := func(context.Context, string) (io.ReadSeekCloser, error) {
		opens.Add(1)
		time.Sleep(60 * time.Millisecond)
		return nopSeekCloser{bytes.NewReader(wav)}, nil
	}
	path := "remote-song"
	resolver := songResolverFunc(func(context.Context, string) (model.Song, error) {
		return model.Song{Hash: "remote-song", FilePath: &path, AudioSourceKind: model.AudioSourceOriginalRemote, DurationMS: 100}, nil
	})
	vocals, drums, bass, other := "vocals.wav", "drums.wav", "bass.wav", "other.wav"
	stemResolver := StemResolverFunc(func(context.Context, string) (model.StemPaths, bool, error) {
		return model.StemPaths{Vocals: &vocals, Drums: &drums, Bass: &bass, Other: &other}, true, nil
	})
	remote := remoteRangeResolverFunc(func(context.Context, string) (io.ReadSeekCloser, int64, error) {
		return nil, 0, errors.New("original must not open for a separated remote song")
	})
	engine := NewEngine(resolver, WithRemoteRangeResolver(remote), WithStemResolver(stemResolver), WithParallelStemOpener(open))
	defer engine.Close()
	started := time.Now()
	media, err := engine.decodeSong(context.Background(), "remote-song")
	elapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	defer media.Close()
	if media.stemMode == nil || *media.stemMode != model.StemModeFour || len(media.stemTracks) != 4 {
		t.Fatalf("mode=%v tracks=%d", media.stemMode, len(media.stemTracks))
	}
	if got := opens.Load(); got != 4 {
		t.Fatalf("stem opens=%d, want 4", got)
	}
	if elapsed >= 150*time.Millisecond {
		t.Fatalf("four 60ms stem opens took %v; serial would take at least 240ms", elapsed)
	}
	if elapsed < 50*time.Millisecond {
		t.Fatalf("test did not exercise opener latency: %v", elapsed)
	}
}

type backgroundWaveformResolver struct {
	data            []byte
	regularOpens    atomic.Int64
	backgroundOpens atomic.Int64
}

func (r *backgroundWaveformResolver) open() io.ReadSeekCloser {
	return nopSeekCloser{bytes.NewReader(r.data)}
}

func (r *backgroundWaveformResolver) OpenRangeReader(context.Context, string) (io.ReadSeekCloser, int64, error) {
	r.regularOpens.Add(1)
	return r.open(), int64(len(r.data)), nil
}

func (r *backgroundWaveformResolver) OpenBackgroundRangeReader(context.Context, string) (io.ReadSeekCloser, int64, error) {
	r.backgroundOpens.Add(1)
	return r.open(), int64(len(r.data)), nil
}

func TestWaveformUsesBackgroundRangeReaderForRemoteSongs(t *testing.T) {
	wav := wavBytesForTest(t, PCM{SampleRate: 8000, Channels: 2, Samples: make([]float32, 1600)})
	path := "remote-song"
	resolver := songResolverFunc(func(context.Context, string) (model.Song, error) {
		return model.Song{Hash: "remote-song", FilePath: &path, AudioSourceKind: model.AudioSourceOriginalRemote, DurationMS: 100}, nil
	})
	remote := &backgroundWaveformResolver{data: wav}
	engine := NewEngine(resolver, WithRemoteRangeResolver(remote))
	defer engine.Close()
	if _, err := engine.Waveform(context.Background(), "remote-song", 24); err != nil {
		t.Fatal(err)
	}
	if got := remote.backgroundOpens.Load(); got != 1 {
		t.Fatalf("background opens=%d, want 1", got)
	}
	if got := remote.regularOpens.Load(); got != 0 {
		t.Fatalf("waveform used the playback-priority reader %d times", got)
	}
}

type warmMediaCall struct {
	songID    string
	stemPaths []string
	bytes     uint64
}

type recordingRemoteWarmer struct {
	mu    sync.Mutex
	calls []warmMediaCall
}

func (r *recordingRemoteWarmer) OpenRangeReader(context.Context, string) (io.ReadSeekCloser, int64, error) {
	return nil, 0, errors.New("playback reader should not be used by prefetch")
}

func (r *recordingRemoteWarmer) WarmMedia(_ context.Context, songID string, stemPaths []string, bytes uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, warmMediaCall{songID: songID, stemPaths: append([]string(nil), stemPaths...), bytes: bytes})
}

func (r *recordingRemoteWarmer) recorded() []warmMediaCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]warmMediaCall(nil), r.calls...)
}

func TestPrefetchSongDebouncesSelectionsAndCloseDrains(t *testing.T) {
	pathA, pathB := "remote-a", "remote-b"
	resolver := MapSongResolver{
		"remote-a": {Hash: "remote-a", FilePath: &pathA, AudioSourceKind: model.AudioSourceOriginalRemote, DurationMS: 100},
		"remote-b": {Hash: "remote-b", FilePath: &pathB, AudioSourceKind: model.AudioSourceOriginalRemote, DurationMS: 100},
	}
	remote := &recordingRemoteWarmer{}
	engine := NewEngine(resolver, WithRemoteRangeResolver(remote))
	engine.PrefetchSong("remote-a")
	engine.PrefetchSong("remote-b")
	engine.PrefetchSong("remote-b")
	waitForCondition(t, 500*time.Millisecond, "prefetch warm", func() bool {
		return len(remote.recorded()) == 1
	})
	calls := remote.recorded()
	if calls[0].songID != "remote-b" {
		t.Fatalf("warmed song %q, want only remote-b", calls[0].songID)
	}
	if calls[0].bytes != 256<<10 {
		t.Fatalf("warm bytes=%d", calls[0].bytes)
	}
	engine.Close()
	if len(remote.recorded()) != 1 {
		t.Fatalf("Close triggered extra prefetch calls: %+v", remote.recorded())
	}
}

type blockingRemoteWarmer struct {
	started   chan struct{}
	cancelled chan struct{}
}

func (r *blockingRemoteWarmer) OpenRangeReader(context.Context, string) (io.ReadSeekCloser, int64, error) {
	return nil, 0, errors.New("playback reader should not be used by prefetch")
}

func (r *blockingRemoteWarmer) WarmMedia(ctx context.Context, _ string, _ []string, _ uint64) {
	close(r.started)
	<-ctx.Done()
	close(r.cancelled)
}

func TestPrefetchSongCloseCancelsAndDrainsInFlightWarm(t *testing.T) {
	path := "remote-song"
	resolver := MapSongResolver{"remote-song": {Hash: "remote-song", FilePath: &path, AudioSourceKind: model.AudioSourceOriginalRemote, DurationMS: 100}}
	remote := &blockingRemoteWarmer{started: make(chan struct{}), cancelled: make(chan struct{})}
	engine := NewEngine(resolver, WithRemoteRangeResolver(remote))
	engine.PrefetchSong("remote-song")
	select {
	case <-remote.started:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("prefetch did not start")
	}
	engine.Close()
	select {
	case <-remote.cancelled:
	default:
		t.Fatal("Close returned without cancelling and draining the in-flight prefetch")
	}
}

func TestParallelStemOpenerKeepsPlaybackContextAliveAfterSetup(t *testing.T) {
	wav := wavBytesForTest(t, PCM{SampleRate: 8000, Channels: 2, Samples: make([]float32, 32000)})
	open := func(ctx context.Context, _ string) (io.ReadSeekCloser, error) {
		return contextCheckingSeekCloser{ctx: ctx, Reader: bytes.NewReader(wav)}, nil
	}
	vocals, accomp := "stems/h/vocals.wav", "stems/h/accompaniment.wav"
	reqCtx, reqCancel := context.WithCancel(context.Background())
	tracks, mode, err := decodePlaybackStemTracks(reqCtx, open, model.StemPaths{Vocals: &vocals, Accomp: &accomp}, true)
	if err != nil || mode != model.StemModeTwo || len(tracks) != 2 {
		t.Fatalf("decodePlaybackStemTracks(parallel): %v %s %d", err, mode, len(tracks))
	}
	defer closeStemTracks(tracks)
	reqCancel()

	buf := make([]float32, 2048)
	for i, track := range tracks {
		if err := track.Stream.SetPosition(8000); err != nil {
			t.Fatalf("stem %d seek after setup: %v", i, err)
		}
		n, err := track.Stream.Read(buf)
		if err != nil || n == 0 {
			t.Fatalf("stem %d read after setup: n=%d err=%v", i, n, err)
		}
	}
}

type blockTrackingReadSeeker struct {
	data   []byte
	pos    int64
	blocks map[int64]bool
}

func (r *blockTrackingReadSeeker) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = r.pos + offset
	case io.SeekEnd:
		next = int64(len(r.data)) + offset
	}
	if next < 0 {
		return 0, errors.New("negative seek")
	}
	r.pos = next
	return next, nil
}

func (r *blockTrackingReadSeeker) Read(p []byte) (int, error) {
	if r.pos >= int64(len(r.data)) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	for b := r.pos / (256 * 1024); b <= (r.pos+int64(n)-1)/(256*1024); b++ {
		r.blocks[b] = true
	}
	r.pos += int64(n)
	return n, nil
}

func TestFastOggVorbisSeekMatchesStockAndSkipsMiddle(t *testing.T) {
	const rate = 44100
	const frames = rate * 18 // 18s broadband signal at quality 9 -> >700 KiB Ogg Vorbis
	left := make([]float32, frames)
	right := make([]float32, frames)
	state := uint64(0x9e3779b97f4a7c15)
	nextNoise := func() float32 {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		return (float32(state&0xffff)/32768.0 - 1.0) * 0.4
	}
	for i := 0; i < frames; i++ {
		phase := float64(i) / rate
		left[i] = float32(0.4*math.Sin(2*math.Pi*440*phase)) + nextNoise()
		right[i] = float32(0.4*math.Sin(2*math.Pi*660*phase)) + nextNoise()
	}
	enc, err := gxvorbis.NewEncoder(gxaudio.Format{SampleRate: rate, Channels: 2}, vorbiscomment.Tags{}, gxvorbis.EncoderOptions{Quality: 9})
	if err != nil {
		t.Fatal(err)
	}
	var oggBuf bytes.Buffer
	if err := enc.Encode(&oggBuf, [][]float32{left, right}, 1); err != nil {
		t.Fatal(err)
	}
	data := oggBuf.Bytes()
	if len(data) <= 512*1024 {
		t.Fatalf("encoded test ogg too small (%d bytes) to trigger fast seek", len(data))
	}

	tracker := &blockTrackingReadSeeker{data: data, blocks: map[int64]bool{}}
	fastDec, format, err := openAudioDecoder(tracker, true, 0)
	if err != nil || format != "vorbis" {
		t.Fatalf("openAudioDecoder(ogg): format=%q err=%v", format, err)
	}
	if _, ok := fastDec.(*fastOggVorbisDecoder); !ok {
		t.Fatalf("expected *fastOggVorbisDecoder, got %T", fastDec)
	}
	stockDec, err := mygovorbis.NewDecoder(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}

	// Reset block tracker after open, then seek to 75% and verify O(log N) sparse read + exact PCM match.
	tracker.blocks = map[int64]bool{}
	target := fastDec.Len() * 3 / 4
	if err := fastDec.SetPosition(target); err != nil {
		t.Fatalf("fast seek to %d: %v", target, err)
	}
	if err := stockDec.SetPosition(target); err != nil {
		t.Fatalf("stock seek to %d: %v", target, err)
	}
	// Middle block 1 (256..512 KiB) must be skipped when jumping straight to 75%.
	if tracker.blocks[1] && len(data) > 768*1024 {
		t.Fatalf("fast ogg seek touched early middle block 1; blocks=%v", tracker.blocks)
	}

	fastSamples := make([]float32, 4096)
	stockSamples := make([]float32, 4096)
	fn, ferr := fastDec.Read(fastSamples)
	sn, serr := stockDec.Read(stockSamples)
	if ferr != nil || serr != nil || fn != sn || fn == 0 {
		t.Fatalf("read after 75%% seek: fast=(%d,%v) stock=(%d,%v)", fn, ferr, sn, serr)
	}
	for i := 0; i < fn; i++ {
		if math.Abs(float64(fastSamples[i]-stockSamples[i])) > 1e-4 {
			t.Fatalf("sample %d mismatch after seek: fast=%v stock=%v", i, fastSamples[i], stockSamples[i])
		}
	}

	// Verify seeking back to 0 works cleanly after an oggSeekWindow seek.
	if err := fastDec.SetPosition(0); err != nil {
		t.Fatalf("fast seek back to 0: %v", err)
	}
	if err := stockDec.SetPosition(0); err != nil {
		t.Fatalf("stock seek back to 0: %v", err)
	}
	fn, ferr = fastDec.Read(fastSamples)
	sn, serr = stockDec.Read(stockSamples)
	if ferr != nil || serr != nil || fn != sn || fn == 0 {
		t.Fatalf("read after seek-to-0: fast=(%d,%v) stock=(%d,%v)", fn, ferr, sn, serr)
	}
	for i := 0; i < fn; i++ {
		if math.Abs(float64(fastSamples[i]-stockSamples[i])) > 1e-4 {
			t.Fatalf("sample %d mismatch after seek-to-0: fast=%v stock=%v", i, fastSamples[i], stockSamples[i])
		}
	}
}
