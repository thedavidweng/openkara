package audio

import (
	"errors"
	"fmt"
	"io"
	"math"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

type StemRole string

const (
	StemRoleOriginal      StemRole = "original"
	StemRoleVocals        StemRole = "vocals"
	StemRoleAccompaniment StemRole = "accompaniment"
	StemRoleDrums         StemRole = "drums"
	StemRoleBass          StemRole = "bass"
	StemRoleOther         StemRole = "other"
)

// StemTrack is the single representation used for original, two-stem and
// four-stem playback. Original playback is simply a one-track stem set.
type StemTrack struct {
	Role   StemRole
	Label  string
	PCM    PCM
	Volume float32
	Muted  bool
}

func normalizeStemTrack(track StemTrack) StemTrack {
	track.PCM = track.PCM.Stereo()
	return track
}

func validateStemTracks(tracks []StemTrack) error {
	if len(tracks) == 0 {
		return errors.New("audio: at least one stem track is required")
	}
	reference := normalizeStemTrack(tracks[0]).PCM
	if err := reference.Validate(); err != nil {
		return err
	}
	for i, track := range tracks[1:] {
		pcm := normalizeStemTrack(track).PCM
		if err := pcm.Validate(); err != nil {
			return err
		}
		if err := validateSameTimeline(reference, pcm, string(tracks[0].Role), string(track.Role)); err != nil {
			return fmt.Errorf("track %d: %w", i+1, err)
		}
	}
	return nil
}

type Metering struct {
	Peaks model.PeakLevels
	RMS   [2]float32
}

type meterConfig struct {
	callback func(Metering)
}

type mixerStem struct {
	track       StemTrack
	currentGain float32
}

// Mixer is a seekable multi-stem decoder. It implements mygo/audio.Decoder;
// all concurrency is contained here, so the output callback, control plane and
// tests may interact with it simultaneously.
type Mixer struct {
	mu sync.Mutex

	stems       []mixerStem
	sampleRate  int
	frames      int64
	sourceFrame int64
	baseFrame   int64
	processor   *PitchTempoProcessor

	pitchSemitones int8
	tempoRate      float32
	masterTarget   float32
	masterCurrent  float32
	muted          bool

	eq        *ParametricEQ
	eqEnabled bool

	seekFadeTotal     int
	seekFadeRemaining int

	peakRing       [][2]float32
	peakWriteIndex int
	meterFrames    int
	meterSums      [2]float64
	meterPeaks     [2]float32
	meterCallback  func(Metering)
	pcmTap         func(sampleRate uint32, channels uint16, samples []float32)
}

func NewMixer(tracks []StemTrack) (*Mixer, error) {
	if err := validateStemTracks(tracks); err != nil {
		return nil, err
	}
	mixer := &Mixer{
		processor:     NewPitchTempoProcessor(),
		tempoRate:     1,
		masterTarget:  1,
		masterCurrent: 1,
		peakRing:      make([][2]float32, 128),
	}
	mixer.SetStemTracks(tracks)
	mixer.eq = NewOpenKaraEQ(float32(mixer.sampleRate), 2)
	return mixer, nil
}

func MustMixer(tracks []StemTrack) *Mixer {
	mixer, err := NewMixer(tracks)
	if err != nil {
		panic(err)
	}
	return mixer
}

func (m *Mixer) SampleRate() int { return m.sampleRate }
func (m *Mixer) Channels() int   { return 2 }

func (m *Mixer) Len() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.frames <= 0 {
		return -1
	}
	return int64(math.Ceil(float64(m.frames) / float64(ClampTempo(m.tempoRate))))
}

func (m *Mixer) Frames() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.frames
}

func (m *Mixer) SetStemTracks(tracks []StemTrack) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setStemTracksLocked(tracks, 0)
}

// SetStemTracksAtFrame atomically replaces the stem set while keeping the
// output callback out of frame zero. Tracks must already share the mixer's
// source timeline; the engine aligns decoded stems before calling this.
func (m *Mixer) SetStemTracksAtFrame(tracks []StemTrack, frame int64) error {
	if err := validateStemTracks(tracks); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if frame < 0 {
		frame = 0
	}
	if frames := int64(normalizeStemTrack(tracks[0]).PCM.Frames()); frame > frames {
		frame = frames
	}
	m.setStemTracksLocked(tracks, frame)
	return nil
}

func (m *Mixer) setStemTracksLocked(tracks []StemTrack, preservePosition int64) {
	m.stems = make([]mixerStem, len(tracks))
	for i, track := range tracks {
		track = normalizeStemTrack(track)
		m.stems[i] = mixerStem{track: track, currentGain: stemEffectiveGain(track)}
	}
	reference := m.stems[0].track.PCM
	m.sampleRate = reference.SampleRate
	m.frames = int64(reference.Frames())
	m.sourceFrame = preservePosition
	m.baseFrame = preservePosition
	m.processor.Reset()
	m.seekFadeTotal = max(1, m.sampleRate*8/1000)
	m.seekFadeRemaining = 0
}

func clampUnitVolume(volume float32) float32 {
	if math.IsNaN(float64(volume)) || volume < 0 {
		return 0
	}
	if volume > 1 {
		return 1
	}
	return volume
}

func stemEffectiveGain(track StemTrack) float32 {
	if track.Muted {
		return 0
	}
	return clampUnitVolume(track.Volume)
}

func (m *Mixer) SetStemLevels(levels model.StemLevels) {
	m.mu.Lock()
	for i := range m.stems {
		volume := float32(1)
		switch m.stems[i].track.Role {
		case StemRoleVocals:
			volume = levels.Vocals
		case StemRoleAccompaniment:
			volume = levels.Accompaniment
		case StemRoleDrums:
			volume = levels.Drums
		case StemRoleBass:
			volume = levels.Bass
		case StemRoleOther:
			volume = levels.Other
		}
		m.stems[i].track.Volume = clampUnitVolume(volume)
	}
	m.masterTarget = clampUnitVolume(levels.Master)
	m.mu.Unlock()
}

func (m *Mixer) StemLevels() model.StemLevels {
	m.mu.Lock()
	defer m.mu.Unlock()
	levels := model.DefaultStemLevels()
	levels.Master = m.masterTarget
	for _, stem := range m.stems {
		switch stem.track.Role {
		case StemRoleVocals:
			levels.Vocals = stem.track.Volume
		case StemRoleAccompaniment:
			levels.Accompaniment = stem.track.Volume
		case StemRoleDrums:
			levels.Drums = stem.track.Volume
		case StemRoleBass:
			levels.Bass = stem.track.Volume
		case StemRoleOther:
			levels.Other = stem.track.Volume
		}
	}
	return levels
}

func (m *Mixer) SetMuted(muted bool) {
	m.mu.Lock()
	m.muted = muted
	m.mu.Unlock()
}

func (m *Mixer) Muted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.muted
}

func (m *Mixer) SetPitchSemitones(semitones int8) {
	m.mu.Lock()
	m.pitchSemitones = ClampSemitones(semitones)
	m.restartProcessorAtCurrentPositionLocked()
	m.mu.Unlock()
}

func (m *Mixer) SetTempoRate(rate float32) {
	m.mu.Lock()
	m.tempoRate = ClampTempo(rate)
	m.restartProcessorAtCurrentPositionLocked()
	m.mu.Unlock()
}

func (m *Mixer) restartProcessorAtCurrentPositionLocked() {
	position := m.sourcePositionFrameLocked()
	m.sourceFrame = position
	m.baseFrame = position
	m.processor.Reset()
	m.seekFadeRemaining = m.seekFadeTotal
}

func (m *Mixer) SetEQEnabled(enabled bool) {
	m.mu.Lock()
	m.eqEnabled = enabled
	if m.eq != nil {
		m.eq.SetEnabled(enabled)
	}
	m.mu.Unlock()
}

func (m *Mixer) SetEQGains(gains [5]float32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.eq == nil {
		m.eq = NewOpenKaraEQ(float32(m.sampleRate), 2)
	}
	return m.eq.SetGains(gains[:])
}

func (m *Mixer) SetMeterCallback(callback func(Metering)) {
	m.mu.Lock()
	m.meterCallback = callback
	m.mu.Unlock()
}

func (m *Mixer) SetPCMTap(callback func(sampleRate uint32, channels uint16, samples []float32)) {
	m.mu.Lock()
	m.pcmTap = callback
	m.mu.Unlock()
}

func (m *Mixer) SetPosition(frame int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if frame < 0 {
		frame = 0
	}
	if m.frames > 0 && frame > m.frames {
		frame = m.frames
	}
	m.sourceFrame = frame
	m.baseFrame = frame
	m.processor.Reset()
	m.seekFadeRemaining = m.seekFadeTotal
	return nil
}

func (m *Mixer) SourcePositionFrame() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sourcePositionFrameLocked()
}

func (m *Mixer) sourcePositionFrameLocked() int64 {
	position := m.baseFrame + int64(m.processor.Presented())
	if position > m.frames {
		return m.frames
	}
	return position
}

func (m *Mixer) SourcePositionMS() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sampleRate <= 0 {
		return 0
	}
	return uint64(m.sourcePositionFrameLocked()) * 1000 / uint64(m.sampleRate)
}

func (m *Mixer) PeakLevels() model.PeakLevels {
	m.mu.Lock()
	defer m.mu.Unlock()
	peaks := make([][2]float32, len(m.peakRing))
	copy(peaks, m.peakRing)
	return model.PeakLevels{WriteIndex: m.peakWriteIndex, Peaks: peaks}
}

func (m *Mixer) readSourceFrameLocked() (SourceInputKind, [2]float32) {
	if m.sourceFrame >= m.frames {
		return SourceInputEnd, [2]float32{}
	}
	frameIndex := int(m.sourceFrame)
	var out [2]float32
	rampStep := float32(1)
	if m.sampleRate > 0 {
		rampStep = 1 / (float32(m.sampleRate) * 0.050)
	}
	for i := range m.stems {
		track := &m.stems[i].track
		target := stemEffectiveGain(*track)
		current := m.stems[i].currentGain
		if current < target {
			current = min(target, current+rampStep)
		} else if current > target {
			current = max(target, current-rampStep)
		}
		m.stems[i].currentGain = current
		if current != 0 {
			frame := track.PCM.frame(frameIndex)
			out[0] += frame[0] * current
			out[1] += frame[1] * current
		}
	}
	m.sourceFrame++
	return SourceInputFrame, out
}

func (m *Mixer) Read(buf []float32) (int, error) {
	frames := len(buf) / 2
	if frames == 0 {
		return 0, nil
	}
	m.mu.Lock()
	raw := make([]float32, frames*2)
	produced := 0
	for produced < frames {
		frame, ok := m.processor.Next(m.pitchSemitones, m.tempoRate, 1, m.readSourceFrameLocked)
		if !ok {
			break
		}
		raw[produced*2] = frame[0]
		raw[produced*2+1] = frame[1]
		produced++
	}
	if produced > 0 {
		rendered := raw[:produced*2]
		if m.eq != nil {
			m.eq.SetEnabled(m.eqEnabled)
			m.eq.Process(rendered)
		}
		masterStep := float32(1)
		if m.sampleRate > 0 {
			masterStep = 1 / (float32(m.sampleRate) * 0.050)
		}
		for frameIndex := 0; frameIndex < produced; frameIndex++ {
			target := m.masterTarget
			if m.muted {
				target = 0
			}
			if m.masterCurrent < target {
				m.masterCurrent = min(target, m.masterCurrent+masterStep)
			} else if m.masterCurrent > target {
				m.masterCurrent = max(target, m.masterCurrent-masterStep)
			}
			fadeGain := float32(1)
			if m.seekFadeRemaining > 0 && m.seekFadeTotal > 0 {
				elapsed := m.seekFadeTotal - m.seekFadeRemaining + 1
				fadeGain = float32(elapsed) / float32(m.seekFadeTotal)
				m.seekFadeRemaining--
			}
			for ch := 0; ch < 2; ch++ {
				index := frameIndex*2 + ch
				sample := SoftLimit(rendered[index] * m.masterCurrent * fadeGain)
				rendered[index] = sample
				abs := float32(math.Abs(float64(sample)))
				if abs > m.meterPeaks[ch] {
					m.meterPeaks[ch] = abs
				}
				m.meterSums[ch] += float64(sample) * float64(sample)
			}
		}
		m.meterFrames += produced
		copy(buf, rendered)
	}

	var metering Metering
	emitMeter := false
	if m.meterFrames >= 1024 {
		peaks := m.meterPeaks
		m.peakRing[m.peakWriteIndex] = peaks
		m.peakWriteIndex = (m.peakWriteIndex + 1) % len(m.peakRing)
		ring := make([][2]float32, len(m.peakRing))
		copy(ring, m.peakRing)
		metering.Peaks = model.PeakLevels{WriteIndex: m.peakWriteIndex, Peaks: ring}
		for ch := 0; ch < 2; ch++ {
			metering.RMS[ch] = float32(math.Sqrt(m.meterSums[ch] / float64(m.meterFrames)))
		}
		m.meterFrames = 0
		m.meterSums = [2]float64{}
		m.meterPeaks = [2]float32{}
		emitMeter = m.meterCallback != nil
	}
	meterCallback := m.meterCallback
	tap := m.pcmTap
	rate := m.sampleRate
	finished := m.processor.Finished() || m.sourceFrame >= m.frames && produced < frames
	m.mu.Unlock()

	if produced > 0 && tap != nil {
		tap(uint32(rate), 2, append([]float32(nil), buf[:produced*2]...))
	}
	if emitMeter {
		meterCallback(metering)
	}
	if produced == 0 {
		if finished {
			return 0, io.EOF
		}
		return 0, nil
	}
	if finished && produced < frames {
		return produced * 2, io.EOF
	}
	return produced * 2, nil
}
