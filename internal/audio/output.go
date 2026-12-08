package audio

import (
	"io"
	"sync"
	"time"

	mygoaudio "github.com/egoist/mygo/audio"
)

// PlayerHandle is the small output-device seam used by the engine. Production
// players are MyGo players; tests use HeadlessPlayer and never touch hardware.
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

// unknownLengthDecoder hides a dynamic DSP length from MyGo. Tempo changes
// alter how many output frames the mixer will emit after the player has been
// constructed; EOF is still reported by Read, while a static Len would clamp
// Position incorrectly for slowed audio.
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
func (p mygoPlayerHandle) Duration() time.Duration     { return p.player.Duration() }

// HeadlessPlayer is a deterministic output sink for tests. Pump simulates the
// operating system pulling frames from the decoder; no audio device is opened.
type HeadlessPlayer struct {
	mu             sync.Mutex
	decoder        mygoaudio.Decoder
	playing        bool
	closed         bool
	volume         float64
	written        []float32
	positionFrames int64
	endHooks       map[uint64]func()
	nextHook       uint64
}

func NewHeadlessPlayerFactory() (PlayerFactory, func() []*HeadlessPlayer) {
	var mu sync.Mutex
	players := make([]*HeadlessPlayer, 0)
	factory := func(decoder mygoaudio.Decoder) PlayerHandle {
		player := &HeadlessPlayer{decoder: decoder, volume: 1, endHooks: make(map[uint64]func())}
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

func (p *HeadlessPlayer) Play() {
	p.mu.Lock()
	p.playing = true
	p.mu.Unlock()
}
func (p *HeadlessPlayer) Pause() {
	p.mu.Lock()
	p.playing = false
	p.mu.Unlock()
}
func (p *HeadlessPlayer) Stop() {
	p.mu.Lock()
	p.playing = false
	_ = p.decoder.SetPosition(0)
	p.positionFrames = 0
	p.mu.Unlock()
}
func (p *HeadlessPlayer) Seek(position time.Duration) {
	p.mu.Lock()
	frames := int64(0)
	if rate := p.decoder.SampleRate(); rate > 0 {
		frames = position.Milliseconds() * int64(rate) / 1000
	}
	_ = p.decoder.SetPosition(frames)
	p.positionFrames = frames
	p.mu.Unlock()
}
func (p *HeadlessPlayer) Position() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.decoder.SampleRate() <= 0 {
		return 0
	}
	return time.Duration(p.positionFrames) * time.Second / time.Duration(p.decoder.SampleRate())
}
func (p *HeadlessPlayer) Close() {
	p.mu.Lock()
	p.playing = false
	p.closed = true
	p.mu.Unlock()
}
func (p *HeadlessPlayer) SetVolume(volume float64) {
	p.mu.Lock()
	p.volume = volume
	p.mu.Unlock()
}
func (p *HeadlessPlayer) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.playing
}
func (p *HeadlessPlayer) OnEnd(fn func()) func() {
	p.mu.Lock()
	p.nextHook++
	id := p.nextHook
	p.endHooks[id] = fn
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		delete(p.endHooks, id)
		p.mu.Unlock()
	}
}

func (p *HeadlessPlayer) Written() []float32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]float32(nil), p.written...)
}

// Pump reads frameCount stereo frames if the player is playing. It returns the
// number of samples written and whether EOF was reached.
func (p *HeadlessPlayer) Pump(frameCount int) (int, bool) {
	p.mu.Lock()
	if p.closed || !p.playing || frameCount <= 0 {
		p.mu.Unlock()
		return 0, false
	}
	decoder := p.decoder
	p.mu.Unlock()

	buf := make([]float32, frameCount*decoder.Channels())
	n, err := decoder.Read(buf)
	eof := err == io.EOF
	p.mu.Lock()
	p.written = append(p.written, buf[:n]...)
	p.positionFrames += int64(n / decoder.Channels())
	hooks := make([]func(), 0, len(p.endHooks))
	if eof {
		p.playing = false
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
