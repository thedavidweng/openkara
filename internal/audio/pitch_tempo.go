package audio

import "math"

const (
	wsolaHop            = 512
	wsolaSearch         = 256
	wsolaInputCapacity  = 8192
	wsolaOutputCapacity = 2048
)

func ClampTempo(rate float32) float32 {
	if math.IsNaN(float64(rate)) {
		return 1
	}
	return min(max(rate, 0.5), 2.0)
}

func ClampSemitones(semitones int8) int8 {
	return min(max(semitones, -12), 12)
}

type SourceInputKind int

const (
	SourceInputFrame SourceInputKind = iota
	SourceInputStarved
	SourceInputEnd
)

type StereoSource func() (SourceInputKind, [2]float32)

// PitchTempoProcessor is a stereo WSOLA time-scale processor followed by a
// cubic interpolation pitch resampler. Tempo and key are independent: WSOLA
// advances at tempo/pitch, then the pitch step restores the requested key.
type PitchTempoProcessor struct {
	input        [wsolaInputCapacity][2]float32
	intermediate [wsolaOutputCapacity][2]float32
	tail         [wsolaHop][2]float32
	fade         [wsolaHop]float32
	consumed     uint64
	origin       int
	ideal        float64
	written      int
	read         float64
	presented    float64
	started      bool
	ended        bool
	released     bool
}

func NewPitchTempoProcessor() *PitchTempoProcessor {
	p := &PitchTempoProcessor{}
	for i := range p.fade {
		p.fade[i] = float32(0.5 - 0.5*math.Cos(math.Pi*float64(i)/wsolaHop))
	}
	return p
}

func (p *PitchTempoProcessor) Reset() {
	p.input = [wsolaInputCapacity][2]float32{}
	p.intermediate = [wsolaOutputCapacity][2]float32{}
	p.tail = [wsolaHop][2]float32{}
	p.consumed = 0
	p.origin = 0
	p.ideal = 0
	p.written = 0
	p.read = 0
	p.presented = 0
	p.started = false
	p.ended = false
	p.released = false
}

func (p *PitchTempoProcessor) Consumed() uint64  { return p.consumed }
func (p *PitchTempoProcessor) Presented() uint64 { return uint64(p.presented) }
func (p *PitchTempoProcessor) Active() bool      { return p.started }
func (p *PitchTempoProcessor) Released() bool    { return p.released }
func (p *PitchTempoProcessor) Finished() bool {
	return p.ended && float64(p.consumed)-p.presented < 1e-7
}

func (p *PitchTempoProcessor) Release() {
	p.released = true
	p.ended = true
}

// Next returns one device-rate stereo frame. bool false means either input is
// temporarily starved or the stream is finished; Finished distinguishes them.
func (p *PitchTempoProcessor) Next(semitones int8, tempoRate float32, sourcePerDeviceFrame float64, source StereoSource) ([2]float32, bool) {
	tempo := float64(ClampTempo(tempoRate))
	pitch := math.Pow(2, float64(ClampSemitones(semitones))/12)
	if !p.started && semitones == 0 && tempo == 1 && sourcePerDeviceFrame == 1 {
		kind, frame := source()
		switch kind {
		case SourceInputFrame:
			p.consumed++
			p.presented = float64(p.consumed)
			p.origin = int(p.consumed)
			p.ideal = float64(p.consumed)
			return frame, true
		case SourceInputStarved:
			return [2]float32{}, false
		case SourceInputEnd:
			p.ended = true
			return [2]float32{}, false
		}
	}
	step := pitch * sourcePerDeviceFrame
	for p.written <= int(p.read)+2 {
		if !p.grain(tempo/pitch, source) {
			return [2]float32{}, false
		}
	}
	if p.Finished() {
		return [2]float32{}, false
	}
	index := int(p.read)
	fraction := float32(p.read - float64(index))
	a := p.intermediate[(index-1+wsolaOutputCapacity)%wsolaOutputCapacity]
	b := p.intermediate[index%wsolaOutputCapacity]
	c := p.intermediate[(index+1)%wsolaOutputCapacity]
	d := p.intermediate[(index+2)%wsolaOutputCapacity]
	var frame [2]float32
	for ch := 0; ch < 2; ch++ {
		value := float64(b[ch]) + 0.5*float64(fraction)*(float64(c[ch]-a[ch])+float64(fraction)*(2*float64(a[ch])-5*float64(b[ch])+4*float64(c[ch])-float64(d[ch])+float64(fraction)*(3*float64(b[ch]-c[ch])+float64(d[ch]-a[ch]))))
		frame[ch] = float32(min(max(value, -1), 1))
	}
	p.read += step
	p.presented = math.Min(p.presented+tempo*sourcePerDeviceFrame, float64(p.consumed))
	return frame, true
}

func (p *PitchTempoProcessor) sample(index int) [2]float32 {
	if index < 0 || uint64(index) >= p.consumed {
		return [2]float32{}
	}
	return p.input[index%wsolaInputCapacity]
}

func (p *PitchTempoProcessor) grain(speed float64, source StereoSource) bool {
	nominal := int(p.ideal)
	low := max(nominal-wsolaSearch, p.origin)
	high := nominal
	if p.started {
		high = nominal + wsolaSearch
	}
	needed := high + 2*wsolaHop
	for int(p.consumed) < needed && !p.ended {
		kind, frame := source()
		switch kind {
		case SourceInputFrame:
			p.input[int(p.consumed)%wsolaInputCapacity] = frame
			p.consumed++
		case SourceInputStarved:
			return false
		case SourceInputEnd:
			p.ended = true
		}
	}
	if p.Finished() {
		return false
	}
	start := nominal
	if p.started {
		start = p.bestOverlap(low, high, nominal)
	}
	for i := 0; i < wsolaHop; i++ {
		next := p.sample(start + i)
		var frame [2]float32
		if p.started {
			for ch := 0; ch < 2; ch++ {
				frame[ch] = p.tail[i][ch]*(1-p.fade[i]) + next[ch]*p.fade[i]
			}
		} else {
			frame = next
		}
		p.intermediate[(p.written+i)%wsolaOutputCapacity] = frame
		p.tail[i] = p.sample(start + wsolaHop + i)
	}
	p.written += wsolaHop
	p.ideal += float64(wsolaHop) * speed
	p.started = true
	return true
}

func (p *PitchTempoProcessor) bestOverlap(low, high, nominal int) int {
	best := nominal
	bestScore := math.Inf(-1)
	for start := low; start <= high; start++ {
		var dot, energy float64
		energy = 1e-12
		for i := 0; i < wsolaHop; i += 8 {
			frame := p.sample(start + i)
			for ch := 0; ch < 2; ch++ {
				dot += float64(p.tail[i][ch]) * float64(frame[ch])
				energy += float64(frame[ch]) * float64(frame[ch])
			}
		}
		distance := nominal - start
		if distance < 0 {
			distance = -distance
		}
		score := dot/math.Sqrt(energy) - float64(distance)*1e-9
		if score > bestScore {
			bestScore = score
			best = start
		}
	}
	return best
}

// ProcessStereoPitchTempo is an offline convenience wrapper around the same
// streaming processor, useful for tests and pre-rendered media.
func ProcessStereoPitchTempo(samples []float32, semitones int8, tempo float32) []float32 {
	if len(samples)%2 != 0 {
		samples = samples[:len(samples)-1]
	}
	frames := len(samples) / 2
	position := 0
	source := func() (SourceInputKind, [2]float32) {
		if position >= frames {
			return SourceInputEnd, [2]float32{}
		}
		frame := [2]float32{samples[position*2], samples[position*2+1]}
		position++
		return SourceInputFrame, frame
	}
	processor := NewPitchTempoProcessor()
	maxOutput := frames*4 + 4*wsolaHop + 16
	out := make([]float32, 0, maxOutput*2)
	for len(out)/2 < maxOutput {
		frame, ok := processor.Next(semitones, tempo, 1, source)
		if !ok {
			if processor.Finished() {
				break
			}
			break
		}
		out = append(out, frame[0], frame[1])
	}
	return out
}
