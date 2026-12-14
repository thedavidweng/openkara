package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	// Let the four-second ring finish filling, then consume enough PCM to make
	// the producer fetch again after the stall is armed.
	waitForCondition(t, time.Second, "initial ring fill", func() bool {
		decoder.mu.Lock()
		defer decoder.mu.Unlock()
		return decoder.count+512 >= decoder.ringFrames
	})
	large := make([]float32, 2500)
	if n, err := decoder.Read(large); err != nil || n != len(large) {
		t.Fatalf("drain read n=%d err=%v", n, err)
	}
	underlying.stallArmed.Store(true)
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

type latencyReadSeekCloser struct {
	reader *bytes.Reader
	first  atomic.Bool
	delay  time.Duration
}

func (r *latencyReadSeekCloser) Read(p []byte) (int, error) {
	if r.first.CompareAndSwap(true, false) {
		time.Sleep(r.delay)
	}
	return r.reader.Read(p)
}
func (r *latencyReadSeekCloser) Seek(offset int64, whence int) (int64, error) {
	return r.reader.Seek(offset, whence)
}
func (r *latencyReadSeekCloser) Close() error { return nil }

func TestDecodeStemTracksDecodesFourStemsInParallel(t *testing.T) {
	wav := wavBytesForTest(t, PCM{SampleRate: 8000, Channels: 2, Samples: make([]float32, 1600)})
	open := func(context.Context, string) (io.ReadSeekCloser, error) {
		reader := &latencyReadSeekCloser{reader: bytes.NewReader(wav), delay: 80 * time.Millisecond}
		reader.first.Store(true)
		return reader, nil
	}
	vocals, drums, bass, other := "vocals.wav", "drums.wav", "bass.wav", "other.wav"
	started := time.Now()
	tracks, mode, err := decodeStemTracks(context.Background(), open, model.StemPaths{Vocals: &vocals, Drums: &drums, Bass: &bass, Other: &other})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	defer closeStemTracks(tracks)
	if mode != model.StemModeFour || len(tracks) != 4 {
		t.Fatalf("mode=%s tracks=%d", mode, len(tracks))
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("four 80ms stems decoded in %v; serial would take at least 320ms", elapsed)
	}
	if elapsed < 60*time.Millisecond {
		t.Fatalf("test did not exercise the injected latency: %v", elapsed)
	}
}

func TestDecodeSongOpensOriginalAndStemsInParallel(t *testing.T) {
	wav := wavBytesForTest(t, PCM{SampleRate: 8000, Channels: 2, Samples: make([]float32, 1600)})
	newLatencyReader := func() io.ReadSeekCloser {
		reader := &latencyReadSeekCloser{reader: bytes.NewReader(wav), delay: 80 * time.Millisecond}
		reader.first.Store(true)
		return reader
	}
	path := "remote-song"
	resolver := songResolverFunc(func(context.Context, string) (model.Song, error) {
		return model.Song{Hash: "remote-song", FilePath: &path, AudioSourceKind: model.AudioSourceOriginalRemote, DurationMS: 100}, nil
	})
	remote := remoteRangeResolverFunc(func(context.Context, string) (io.ReadSeekCloser, int64, error) {
		return newLatencyReader(), int64(len(wav)), nil
	})
	vocals, accomp := "vocals.wav", "accompaniment.wav"
	stems := model.StemPaths{Vocals: &vocals, Accomp: &accomp}
	stemResolver := StemResolverFunc(func(context.Context, string) (model.StemPaths, bool, error) {
		return stems, true, nil
	})
	engine := NewEngine(resolver, WithRemoteRangeResolver(remote), WithStemResolver(stemResolver), WithStemOpener(func(context.Context, string) (io.ReadSeekCloser, error) {
		return newLatencyReader(), nil
	}))
	started := time.Now()
	media, err := engine.decodeSong(context.Background(), "remote-song")
	elapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	defer media.Close()
	if media.stemMode == nil || *media.stemMode != model.StemModeTwo {
		t.Fatalf("stems were not attached: %+v", media.stemMode)
	}
	if elapsed >= 200*time.Millisecond {
		t.Fatalf("original plus two 80ms stems decoded in %v; serial would take at least 240ms", elapsed)
	}
	if elapsed < 60*time.Millisecond {
		t.Fatalf("test did not exercise the injected latency: %v", elapsed)
	}
}
