package audio

import (
	"io"
	"math"
	"sync"
	"sync/atomic"
	"time"

	mygoaudio "github.com/egoist/mygo/audio"
)

// PlayerHandle is the small output-device seam used by the engine.
type PlayerHandle interface {
	Play()
	Pause()
	Stop()
	Seek(position time.Duration)
	Position() time.Duration
	Close()
	SetVolume(volume float64)
	OnEnd(func()) func()
	Playing() bool
}

type PlayerFactory func(decoder mygoaudio.Decoder) PlayerHandle

type mygoPlayerHandle struct{ player *mygoaudio.Player }

// unknownLengthDecoder hides a dynamic DSP length from MyGo; EOF still ends playback.
type unknownLengthDecoder struct{ mygoaudio.Decoder }

func (unknownLengthDecoder) Len() int64 { return -1 }

func MyGoPlayerFactory(decoder mygoaudio.Decoder) PlayerHandle {
	return mygoPlayerHandle{player: mygoaudio.NewPlayer(unknownLengthDecoder{decoder})}
}

func (p mygoPlayerHandle) Play()                       { p.player.Play() }
func (p mygoPlayerHandle) Pause()                      { p.player.Pause() }
func (p mygoPlayerHandle) Stop()                       { p.player.Stop() }
func (p mygoPlayerHandle) Seek(position time.Duration) { p.player.Seek(position) }
func (p mygoPlayerHandle) Close()                      { p.player.Close() }
func (p mygoPlayerHandle) SetVolume(volume float64)    { p.player.SetVolume(volume) }
func (p mygoPlayerHandle) OnEnd(fn func()) func()      { return p.player.OnEnd(fn) }
func (p mygoPlayerHandle) Playing() bool               { return p.player.Playing() }
func (p mygoPlayerHandle) Position() time.Duration     { return p.player.Position() }

// HeadlessPlayer is a deterministic output sink for tests; Pump simulates the
// operating system pulling frames without opening an audio device.
type HeadlessPlayer struct {
	decoder        mygoaudio.Decoder
	playing        atomic.Bool
	closed         atomic.Bool
	volume         atomic.Uint64
	positionFrames atomic.Int64
	mu             sync.Mutex
	written        []float32
	endHooks       map[uint64]func()
	nextHook       uint64
}

func NewHeadlessPlayerFactory() (PlayerFactory, func() []*HeadlessPlayer) {
	var mu sync.Mutex
	players := make([]*HeadlessPlayer, 0)
	factory := func(decoder mygoaudio.Decoder) PlayerHandle {
		player := &HeadlessPlayer{decoder: decoder, endHooks: make(map[uint64]func())}
		player.volume.Store(math.Float64bits(1))
		mu.Lock()
		players = append(players, player)
		mu.Unlock()
		return player
	}
	return factory, func() []*HeadlessPlayer {
		mu.Lock()
		defer mu.Unlock()
		return append([]*HeadlessPlayer(nil), players...)
	}
}

func (p *HeadlessPlayer) Play()                    { p.playing.Store(true) }
func (p *HeadlessPlayer) Pause()                   { p.playing.Store(false) }
func (p *HeadlessPlayer) Close()                   { p.playing.Store(false); p.closed.Store(true) }
func (p *HeadlessPlayer) SetVolume(volume float64) { p.volume.Store(math.Float64bits(volume)) }
func (p *HeadlessPlayer) Playing() bool            { return p.playing.Load() }

func (p *HeadlessPlayer) Stop() {
	p.playing.Store(false)
	_ = p.decoder.SetPosition(0)
	p.positionFrames.Store(0)
}

func (p *HeadlessPlayer) Seek(position time.Duration) {
	frames := int64(0)
	if rate := p.decoder.SampleRate(); rate > 0 {
		frames = position.Milliseconds() * int64(rate) / 1000
	}
	_ = p.decoder.SetPosition(frames)
	p.positionFrames.Store(frames)
}

func (p *HeadlessPlayer) Position() time.Duration {
	if rate := p.decoder.SampleRate(); rate > 0 {
		return time.Duration(p.positionFrames.Load()) * time.Second / time.Duration(rate)
	}
	return 0
}

func (p *HeadlessPlayer) OnEnd(fn func()) func() {
	p.mu.Lock()
	p.nextHook++
	id := p.nextHook
	p.endHooks[id] = fn
	p.mu.Unlock()
	return func() { p.mu.Lock(); delete(p.endHooks, id); p.mu.Unlock() }
}

func (p *HeadlessPlayer) Written() []float32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]float32(nil), p.written...)
}

// Pump reads frameCount stereo frames if playing, returning samples and EOF.
func (p *HeadlessPlayer) Pump(frameCount int) (int, bool) {
	if p.closed.Load() || !p.playing.Load() || frameCount <= 0 {
		return 0, false
	}
	buf := make([]float32, frameCount*p.decoder.Channels())
	n, err := p.decoder.Read(buf)
	eof := err == io.EOF
	p.mu.Lock()
	p.written = append(p.written, buf[:n]...)
	p.positionFrames.Add(int64(n / p.decoder.Channels()))
	hooks := make([]func(), 0, len(p.endHooks))
	if eof {
		p.playing.Store(false)
		for _, hook := range p.endHooks {
			hooks = append(hooks, hook)
		}
	}
	p.mu.Unlock()
	for _, hook := range hooks {
		go hook()
	}
	return n, eof
}
