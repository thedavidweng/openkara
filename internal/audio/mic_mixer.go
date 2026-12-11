package audio

const (
	micDriftWindowMS = 250
	micCatchUpRate   = 1.03
	micMarginBumpMS  = 4
	micMarginRelaxMS = 8000
)

// micMixer is the output-side DSP. It is owned by one render thread; every
// buffer it uses is allocated in newMicMixer.
type micMixer struct {
	popFilter    *micPopFilter
	reverb       *micReverb
	outputRate   int
	position     float64
	previous     float32
	current      float32
	primed       bool
	active       bool
	windowFrames uint64
	windowMin    int
	catchingUp   bool
	marginMS     uint32
	stableFrames uint64
}

func newMicMixer(outputRate int) *micMixer {
	return &micMixer{popFilter: newMicPopFilter(outputRate), reverb: newMicReverb(outputRate), outputRate: outputRate, position: 1, windowMin: int(^uint(0) >> 1)}
}

func (m *micMixer) mixInto(bus *micBus, output []float32, channels int) {
	if bus.resetRequested.Swap(false) {
		bus.ring.clear()
		m.restart()
	}
	inputRate := int(bus.inputRate.Load())
	if !bus.enabled.Load() || inputRate == 0 || channels == 0 || m.outputRate == 0 {
		if m.active {
			m.restart()
			m.active = false
		}
		return
	}
	m.active = true

	ring := bus.ring
	latency := bus.latency()
	frames := len(output) / channels
	m.adaptMargin(latency, frames)
	needed := int((uint64(frames)*uint64(inputRate) + uint64(m.outputRate) - 1) / uint64(m.outputRate))
	target := needed + micFramesFor(inputRate, m.marginMS)
	m.boundLatency(ring, target, max(micFramesFor(inputRate, latency.MaxMS), target))
	m.trackDrift(ring.available(), target, frames)
	step := float64(inputRate) / float64(m.outputRate)
	if m.catchingUp {
		step *= micCatchUpRate
	}
	gain := bus.gain()
	wetAmount := bus.reverb()
	popFiltered := bus.popFilter.Load()
	peak := float32(0)

	for frame := range frames {
		dry := float32(0)
		if m.primed {
			if sample, ok := m.nextSample(ring, step); ok {
				dry = sample
			} else {
				m.primed = false
				m.onDropout(latency)
			}
		}
		peak = max(peak, abs32(dry))
		filtered := m.popFilter.process(dry)
		voice := dry
		if popFiltered {
			voice = filtered
		}
		voice *= gain
		sample := voice + m.reverb.process(voice)*wetAmount
		if sample == 0 {
			continue
		}
		for ch := range channels {
			index := frame*channels + ch
			output[index] = SoftLimit(output[index] + sample)
		}
	}
	if peak > 0 {
		bus.recordLevel(min(peak, 1))
	}
}

func (m *micMixer) adaptMargin(latency micLatency, frames int) {
	if m.marginMS == 0 {
		m.marginMS = latency.TargetMS
		m.stableFrames = 0
	}
	if !m.primed {
		return
	}
	m.stableFrames += uint64(frames)
	if m.stableFrames*1000 >= uint64(m.outputRate)*micMarginRelaxMS {
		m.stableFrames = 0
		m.marginMS = max(latency.TargetMS, m.marginMS-1)
	}
}

func (m *micMixer) onDropout(latency micLatency) {
	m.stableFrames = 0
	m.marginMS = min(latency.MaxMS/2, m.marginMS+micMarginBumpMS)
}

func (m *micMixer) boundLatency(ring *micRing, target, maximum int) {
	available := ring.available()
	if !m.primed && available >= target {
		m.primed = true
	}
	if available > maximum {
		ring.skip(available - target)
	}
}

func (m *micMixer) trackDrift(available, target, frames int) {
	if !m.primed {
		m.windowFrames = 0
		m.windowMin = int(^uint(0) >> 1)
		m.catchingUp = false
		return
	}
	m.windowMin = min(m.windowMin, available)
	if m.catchingUp && available <= target {
		m.catchingUp = false
	}
	m.windowFrames += uint64(frames)
	if m.windowFrames*1000 >= uint64(m.outputRate)*micDriftWindowMS {
		if m.windowMin > target {
			m.catchingUp = true
		}
		m.windowFrames = 0
		m.windowMin = int(^uint(0) >> 1)
	}
}

func (m *micMixer) nextSample(ring *micRing, step float64) (float32, bool) {
	for m.position >= 1 {
		next, ok := ring.pop()
		if !ok {
			return 0, false
		}
		m.previous = m.current
		m.current = next
		m.position--
	}
	sample := m.previous + (m.current-m.previous)*float32(m.position)
	m.position += step
	return sample, true
}

func (m *micMixer) restart() {
	m.popFilter.reset()
	m.reverb.reset()
	m.position = 1
	m.previous, m.current = 0, 0
	m.primed = false
	m.windowFrames = 0
	m.windowMin = int(^uint(0) >> 1)
	m.catchingUp = false
	m.marginMS = 0
	m.stableFrames = 0
}

func micFramesFor(rate int, ms uint32) int { return rate * int(ms) / 1000 }
