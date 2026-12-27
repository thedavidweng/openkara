package audio

import "math"

const (
	wsolaHop            = 1024
	wsolaSearch         = 512
	wsolaInputCapacity  = 4096
	wsolaOutputCapacity = 4096
)

const (
	MinPitchSemitones int8    = -6
	MaxPitchSemitones int8    = 6
	MinTempoRate      float32 = 0.5
	MaxTempoRate      float32 = 1.5
	TempoStep         float32 = 0.05
)

func ClampTempo(rate float32) float32 {
	if math.IsNaN(float64(rate)) {
		return 1
	}
	return min(max(rate, MinTempoRate), MaxTempoRate)
}

func ClampSemitones(semitones int8) int8 {
	return min(max(semitones, MinPitchSemitones), MaxPitchSemitones)
}

type SourceInputKind int

const (
	SourceInputFrame SourceInputKind = iota
	SourceInputStarved
	SourceInputEnd
)

type StereoSource func() (SourceInputKind, [2]float32)

// PitchTempoProcessor is stereo WSOLA time-scale processing followed by cubic pitch resampling.
type PitchTempoProcessor struct {
	input        [wsolaInputCapacity][2]float32
	inputMono    [wsolaInputCapacity]float32
	searchMono   [wsolaSearch*2 + wsolaHop]float32
	intermediate [wsolaOutputCapacity][2]float32
	tail         [wsolaHop][2]float32
	tailMono     [wsolaHop]float32
	fade         [wsolaHop]float32
	consumed     uint64
	origin       int
	ideal        float64
	written      int
	read         float64
	presented    float64
	started      bool
	ended        bool

	cachedSemitones int8
	cachedPitch     float64
	cachedPitchOK   bool
}

func NewPitchTempoProcessor() *PitchTempoProcessor {
	p := &PitchTempoProcessor{}
	for i := range p.fade {
		p.fade[i] = float32(0.5 - 0.5*math.Cos(math.Pi*float64(i)/wsolaHop))
	}
	return p
}

func (p *PitchTempoProcessor) Reset() {
	fade, semitones, pitch, pitchOK := p.fade, p.cachedSemitones, p.cachedPitch, p.cachedPitchOK
	*p = PitchTempoProcessor{}
	p.fade = fade
	p.cachedSemitones, p.cachedPitch, p.cachedPitchOK = semitones, pitch, pitchOK
}

func (p *PitchTempoProcessor) Presented() uint64 { return uint64(p.presented) }
func (p *PitchTempoProcessor) Active() bool      { return p.started }
func (p *PitchTempoProcessor) Finished() bool {
	return p.ended && float64(p.consumed)-p.presented < 1e-7
}
func clampCubicSample(value float32) float32 { return min(max(value, -1), 1) }

// readInterleaved renders device-rate stereo frames in one batch.
func (p *PitchTempoProcessor) readInterleaved(semitones int8, tempoRate float32, sourcePerDeviceFrame float64, source StereoSource, out []float32) int {
	tempo := float64(ClampTempo(tempoRate))
	semitones = ClampSemitones(semitones)
	if !p.cachedPitchOK || p.cachedSemitones != semitones {
		p.cachedSemitones, p.cachedPitch, p.cachedPitchOK = semitones, math.Pow(2, float64(semitones)/12), true
	}
	frames := len(out) / 2
	produced := 0
	if !p.started && semitones == 0 && tempo == 1 && sourcePerDeviceFrame == 1 {
		for produced < frames {
			kind, frame := source()
			if kind != SourceInputFrame {
				if kind == SourceInputEnd {
					p.ended = true
				}
				break
			}
			p.consumed++
			p.presented = float64(p.consumed)
			p.origin = int(p.consumed)
			p.ideal = float64(p.consumed)
			out[produced*2], out[produced*2+1] = frame[0], frame[1]
			produced++
		}
		return produced
	}
	step := p.cachedPitch * sourcePerDeviceFrame
	grainSpeed := tempo / p.cachedPitch
	presentedStep := tempo * sourcePerDeviceFrame
	for produced < frames {
		for p.written <= int(p.read)+2 {
			if !p.grain(grainSpeed, source) {
				return produced
			}
		}
		if p.Finished() {
			break
		}
		index := int(p.read)
		fraction := float32(p.read - float64(index))
		a := p.intermediate[(index-1+wsolaOutputCapacity)&(wsolaOutputCapacity-1)]
		b := p.intermediate[index&(wsolaOutputCapacity-1)]
		c := p.intermediate[(index+1)&(wsolaOutputCapacity-1)]
		d := p.intermediate[(index+2)&(wsolaOutputCapacity-1)]
		left := b[0] + 0.5*fraction*((c[0]-a[0])+fraction*(2*a[0]-5*b[0]+4*c[0]-d[0]+fraction*(3*(b[0]-c[0])+(d[0]-a[0]))))
		right := b[1] + 0.5*fraction*((c[1]-a[1])+fraction*(2*a[1]-5*b[1]+4*c[1]-d[1]+fraction*(3*(b[1]-c[1])+(d[1]-a[1]))))
		out[produced*2], out[produced*2+1] = clampCubicSample(left), clampCubicSample(right)
		produced++
		p.read += step
		p.presented += presentedStep
		if consumed := float64(p.consumed); p.presented > consumed {
			p.presented = consumed
		}
	}
	return produced
}

func (p *PitchTempoProcessor) sample(index int) [2]float32 {
	if index < 0 || uint64(index) >= p.consumed {
		return [2]float32{}
	}
	return p.input[index&(wsolaInputCapacity-1)]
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
			index := int(p.consumed) & (wsolaInputCapacity - 1)
			p.input[index] = frame
			p.inputMono[index] = frame[0] + frame[1]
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
	if start >= 0 && start+2*wsolaHop <= int(p.consumed) {
		ringStart := start & (wsolaInputCapacity - 1)
		if ringStart+2*wsolaHop <= wsolaInputCapacity {
			input := p.input[ringStart : ringStart+2*wsolaHop]
			for i := 0; i < wsolaHop; i++ {
				next, tailEnd := input[i], input[wsolaHop+i]
				frame := next
				if p.started {
					tail := p.tail[i]
					dry := 1 - p.fade[i]
					frame = [2]float32{tail[0]*dry + next[0]*p.fade[i], tail[1]*dry + next[1]*p.fade[i]}
				}
				p.intermediate[(p.written+i)&(wsolaOutputCapacity-1)] = frame
				p.tail[i] = tailEnd
				p.tailMono[i] = tailEnd[0] + tailEnd[1]
			}
		} else {
			for i := 0; i < wsolaHop; i++ {
				next := p.input[(ringStart+i)&(wsolaInputCapacity-1)]
				tailEnd := p.input[(ringStart+wsolaHop+i)&(wsolaInputCapacity-1)]
				frame := next
				if p.started {
					tail := p.tail[i]
					dry := 1 - p.fade[i]
					frame = [2]float32{tail[0]*dry + next[0]*p.fade[i], tail[1]*dry + next[1]*p.fade[i]}
				}
				p.intermediate[(p.written+i)&(wsolaOutputCapacity-1)] = frame
				p.tail[i] = tailEnd
				p.tailMono[i] = tailEnd[0] + tailEnd[1]
			}
		}
	} else {
		for i := 0; i < wsolaHop; i++ {
			next, tailEnd := p.sample(start+i), p.sample(start+wsolaHop+i)
			frame := next
			if p.started {
				tail := p.tail[i]
				dry := 1 - p.fade[i]
				frame = [2]float32{tail[0]*dry + next[0]*p.fade[i], tail[1]*dry + next[1]*p.fade[i]}
			}
			p.intermediate[(p.written+i)&(wsolaOutputCapacity-1)] = frame
			p.tail[i] = tailEnd
			p.tailMono[i] = tailEnd[0] + tailEnd[1]
		}
	}
	p.written += wsolaHop
	p.ideal += float64(wsolaHop) * speed
	p.started = true
	return true
}

func (p *PitchTempoProcessor) loadSearchWindow(low, high int) {
	consumed := int(p.consumed)
	for i := 0; i < high-low+wsolaHop; i++ {
		index := low + i
		mono := float32(0)
		if index >= 0 && index < consumed {
			mono = p.inputMono[index&(wsolaInputCapacity-1)]
		}
		p.searchMono[i] = mono
	}
}

func (p *PitchTempoProcessor) overlapScore(start, low int) float32 {
	window := p.searchMono[start-low : start-low+wsolaHop]
	_ = window[wsolaHop-8]
	_ = p.tailMono[wsolaHop-8]
	var d0, d1, d2, d3 float32
	var e0, e1, e2, e3 float32
	for i := 0; i < wsolaHop/8; i += 4 {
		at := i * 8
		m0, m1, m2, m3 := window[at], window[at+8], window[at+16], window[at+24]
		d0 += p.tailMono[i*8] * m0
		d1 += p.tailMono[(i+1)*8] * m1
		d2 += p.tailMono[(i+2)*8] * m2
		d3 += p.tailMono[(i+3)*8] * m3
		e0 += m0 * m0
		e1 += m1 * m1
		e2 += m2 * m2
		e3 += m3 * m3
	}
	dot := d0 + d1 + d2 + d3
	score := dot * dot / (e0 + e1 + e2 + e3 + 1e-12)
	if dot < 0 {
		return -score
	}
	return score
}

func overlapBetter(score, bestScore float32, start, best, nominal int) bool {
	if score != bestScore {
		return score > bestScore
	}
	distance, bestDistance := nominal-start, nominal-best
	if distance < 0 {
		distance = -distance
	}
	if bestDistance < 0 {
		bestDistance = -bestDistance
	}
	return distance < bestDistance
}

// bestOverlap uses a coarse-to-fine mono WSOLA correlation search.
func (p *PitchTempoProcessor) bestOverlap(low, high, nominal int) int {
	if low > high {
		return nominal
	}
	best := low
	bestScore := float32(-1e30)
	p.loadSearchWindow(low, high)
	for start := low; start <= high; start += 4 {
		if score := p.overlapScore(start, low); overlapBetter(score, bestScore, start, best, nominal) {
			bestScore, best = score, start
		}
	}
	for start := max(low, best-3); start <= min(high, best+3); start++ {
		if start != best {
			if score := p.overlapScore(start, low); overlapBetter(score, bestScore, start, best, nominal) {
				bestScore, best = score, start
			}
		}
	}
	return best
}
