package audio

import (
	"errors"
	"fmt"
	"io"
	"math"
	"sync"

	mygoaudio "github.com/egoist/mygo/audio"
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
	StemRolePreview       StemRole = "preview"
)

// StemTrack is the uniform original/stem representation. A track either owns
// in-memory PCM or a lazy seekable stream.
type StemTrack struct {
	Role         StemRole
	PCM          PCM
	Stream       mygoaudio.Decoder
	Closer       io.Closer
	Volume       float32
	Muted        bool
	PreviewID    string
	PreviewRole  model.PreviewStemRole
	PreviewLabel *string
}

func normalizeStemTrack(track StemTrack) StemTrack {
	if track.Stream == nil {
		track.PCM = track.PCM.Stereo()
	}
	return track
}

func validateStemTracks(tracks []StemTrack) error {
	if len(tracks) == 0 {
		return errors.New("audio: at least one stem track is required")
	}
	reference := normalizeStemTrack(tracks[0])
	if err := validateOneStemTrack(reference); err != nil {
		return err
	}
	rate, frames := stemTrackRate(reference), stemTrackFrames(reference)
	for i, track := range tracks[1:] {
		track = normalizeStemTrack(track)
		if err := validateOneStemTrack(track); err != nil {
			return err
		}
		if stemTrackRate(track) != rate {
			return fmt.Errorf("track %d: stem timeline mismatch: %s sample rate %d != %s sample rate %d", i+1, tracks[0].Role, rate, track.Role, stemTrackRate(track))
		}
		if stemTrackFrames(track) != frames {
			return fmt.Errorf("track %d: stem timeline mismatch: %s frames %d != %s frames %d", i+1, tracks[0].Role, frames, track.Role, stemTrackFrames(track))
		}
	}
	return nil
}

type Metering struct {
	Peaks model.PeakLevels
}

type mixerStem struct {
	track       StemTrack
	currentGain float32
	streamFrame int64
	streamDirty bool
	streamEnded bool
}

// Mixer is a thread-safe seekable multi-stem stereo decoder.
type Mixer struct {
	mu              sync.Mutex
	stems           []mixerStem
	sampleRate      int
	frames          int64
	sourceFrame     int64
	baseFrame       int64
	processor       *PitchTempoProcessor
	stereoSource    StereoSource
	pitchSemitones  int8
	tempoRate       float32
	masterTarget    float32
	masterCurrent   float32
	eq              *ParametricEQ
	eqEnabled       bool
	seekFadeTotal   int
	seekFadeRemain  int
	peakRing        [][2]float32
	peakWriteIndex  int
	meterFrames     int
	meterPeaks      [2]float32
	meterCallback   func(Metering)
	pcmTap          func(sampleRate uint32, channels uint16, samples []float32)
	streamScratch   []float32
	stereoScratch   []float32
	pitchCache      []float32
	pitchCachePos   int
	pitchCacheCount int
}

func NewMixer(tracks []StemTrack) (*Mixer, error) {
	if err := validateStemTracks(tracks); err != nil {
		return nil, err
	}
	m := &Mixer{processor: NewPitchTempoProcessor(), tempoRate: 1, masterTarget: 1, masterCurrent: 1, peakRing: make([][2]float32, 128)}
	m.stereoSource = m.readSourceFrameLocked
	m.SetStemTracks(tracks)
	m.eq = NewOpenKaraEQ(float32(m.sampleRate), 2)
	return m, nil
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

func (m *Mixer) SetStemTracks(tracks []StemTrack) {
	m.mu.Lock()
	m.setStemTracksLocked(tracks, 0)
	m.mu.Unlock()
}

// SetStemTracksAtFrame atomically replaces stems while preserving the source clock.
func (m *Mixer) SetStemTracksAtFrame(tracks []StemTrack, frame int64) error {
	if err := validateStemTracks(tracks); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	frame = max(frame, 0)
	if frames := stemTrackFrames(normalizeStemTrack(tracks[0])); frame > frames {
		frame = frames
	}
	m.setStemTracksLocked(tracks, frame)
	return nil
}

func (m *Mixer) setStemTracksLocked(tracks []StemTrack, position int64) {
	m.stems = make([]mixerStem, len(tracks))
	for i, track := range tracks {
		track = normalizeStemTrack(track)
		m.stems[i] = mixerStem{track: track, currentGain: stemEffectiveGain(track), streamDirty: track.Stream != nil}
	}
	reference := m.stems[0].track
	m.sampleRate, m.frames = stemTrackRate(reference), stemTrackFrames(reference)
	m.resetClockLocked(position)
	m.seekFadeTotal = max(1, m.sampleRate*8/1000)
	m.seekFadeRemain = 0
}

func (m *Mixer) resetClockLocked(position int64) {
	m.sourceFrame, m.baseFrame = position, position
	m.processor.Reset()
	m.pitchCachePos, m.pitchCacheCount = 0, 0
}

func clampUnitVolume(volume float32) float32 {
	if math.IsNaN(float64(volume)) || volume < 0 {
		return 0
	}
	return min(volume, 1)
}

func stemEffectiveGain(track StemTrack) float32 {
	if track.Muted {
		return 0
	}
	return clampUnitVolume(track.Volume)
}

// SetPreviewStemState updates one dynamic multitrack preview stem. It returns
// false when the loaded media has no stem with that source-declared id.
func (m *Mixer) SetPreviewStemState(stemID string, volume *float32, muted *bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.stems {
		if m.stems[i].track.PreviewID != stemID {
			continue
		}
		if volume != nil {
			m.stems[i].track.Volume = clampUnitVolume(*volume)
		}
		if muted != nil {
			m.stems[i].track.Muted = *muted
		}
		return true
	}
	return false
}

// leadVocalMix is how loud the original singer is. OpenKara leaves the lead to
// the person singing, so it starts muted.
type leadVocalMix struct {
	volume float32
	muted  bool
}

// apply sets the lead vocals of tracks before a mixer plays them, so that no
// muted voice is heard fading out at the start.
func (mix leadVocalMix) apply(tracks []StemTrack) {
	for i := range tracks {
		if tracks[i].PreviewRole == model.PreviewStemRoleLeadVocal {
			tracks[i].Volume, tracks[i].Muted = mix.volume, mix.muted
		}
	}
}

// soloLeadVocal returns the mix of stemID when it is the song's only lead
// vocal. One half of a duet says nothing about how to mix the next song.
func (m *Mixer) soloLeadVocal(stemID string) (leadVocalMix, bool) {
	var solo *model.PreviewStemChannel
	for _, stem := range m.PreviewStemStates() {
		if stem.Role != model.PreviewStemRoleLeadVocal {
			continue
		}
		if solo != nil {
			return leadVocalMix{}, false
		}
		solo = &stem
	}
	if solo == nil || solo.ID != stemID {
		return leadVocalMix{}, false
	}
	return leadVocalMix{solo.Volume, solo.Muted}, true
}

func (m *Mixer) PreviewStemStates() []model.PreviewStemChannel {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.PreviewStemChannel, 0, len(m.stems))
	for _, stem := range m.stems {
		if stem.track.PreviewID == "" {
			continue
		}
		out = append(out, model.PreviewStemChannel{ID: stem.track.PreviewID, Role: stem.track.PreviewRole, Label: stem.track.PreviewLabel, Volume: stem.track.Volume, Muted: stem.track.Muted})
	}
	return out
}

func (m *Mixer) SetStemLevels(levels model.StemLevels) {
	m.mu.Lock()
	for i := range m.stems {
		// The parts of an online song have levels of their own.
		if m.stems[i].track.PreviewID != "" {
			continue
		}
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

func (m *Mixer) markStreamsDirtyLocked() {
	for i := range m.stems {
		if m.stems[i].track.Stream != nil {
			m.stems[i].streamDirty = true
		}
	}
}

func (m *Mixer) restartProcessorLocked() {
	m.resetClockLocked(m.sourcePositionFrameLocked())
	m.seekFadeRemain = m.seekFadeTotal
	m.markStreamsDirtyLocked()
}

func (m *Mixer) SetPitchSemitones(semitones int8) {
	m.mu.Lock()
	m.pitchSemitones = ClampSemitones(semitones)
	m.restartProcessorLocked()
	m.mu.Unlock()
}

func (m *Mixer) SetTempoRate(rate float32) {
	m.mu.Lock()
	m.tempoRate = ClampTempo(rate)
	m.restartProcessorLocked()
	m.mu.Unlock()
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
		m.eq.SetEnabled(m.eqEnabled)
	}
	return m.eq.SetGains(gains[:])
}

func (m *Mixer) SetMeterCallback(callback func(Metering)) {
	m.mu.Lock()
	m.meterCallback = callback
	m.mu.Unlock()
}

func (m *Mixer) SetPCMTap(callback func(uint32, uint16, []float32)) {
	m.mu.Lock()
	m.pcmTap = callback
	m.mu.Unlock()
}

func (m *Mixer) SetPosition(frame int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	frame = max(frame, 0)
	if m.frames > 0 {
		frame = min(frame, m.frames)
	}
	m.resetClockLocked(frame)
	m.seekFadeRemain = m.seekFadeTotal
	m.markStreamsDirtyLocked()
	return nil
}

func (m *Mixer) sourcePositionFrameLocked() int64 {
	return min(m.baseFrame+int64(m.processor.Presented()), m.frames)
}

func (m *Mixer) SourcePositionMS() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sampleRate <= 0 {
		return 0
	}
	return uint64(m.sourcePositionFrameLocked()) * 1000 / uint64(m.sampleRate)
}

func stereoFrameFromSamples(samples []float32) [2]float32 {
	switch len(samples) {
	case 0:
		return [2]float32{}
	case 1:
		return [2]float32{samples[0], samples[0]}
	case 2:
		return [2]float32{samples[0], samples[1]}
	}
	const gain = float32(0.70710678)
	left, right := samples[0], samples[1]
	switch len(samples) {
	case 3:
		left += samples[2] * gain
		right += samples[2] * gain
	case 4:
		left += samples[2] * gain
		right += samples[3] * gain
	case 5:
		left += (samples[2] + samples[3]) * gain
		right += (samples[2] + samples[4]) * gain
	default:
		left += (samples[2] + samples[4]) * gain
		right += (samples[2] + samples[5]) * gain
		for ch := 6; ch < len(samples); ch++ {
			if ch%2 == 0 {
				left += samples[ch] * gain
			} else {
				right += samples[ch] * gain
			}
		}
	}
	return [2]float32{left, right}
}

func mixSetStereo(dst, src []float32, frames, available int, gain float32) {
	n := available * 2
	full := dst[:frames*2]
	dst = full[:n]
	src = src[:n]
	for i, sample := range src {
		dst[i] = sample * gain
	}
	clear(full[n:])
}

func mixConstantStereo(dst, src []float32, frames int, gain float32) {
	samples := frames * 2
	dst = dst[:samples]
	src = src[:samples]
	if gain == 1 {
		for i, sample := range src {
			dst[i] += sample
		}
		return
	}
	for i, sample := range src {
		dst[i] += sample * gain
	}
}

func mixRampedStereo(dst, src []float32, frames int, current, target, step float32) float32 {
	for frame := 0; frame < frames; frame++ {
		if current < target {
			current = min(target, current+step)
		} else if current > target {
			current = max(target, current-step)
		}
		if current != 0 {
			dst[frame*2] += src[frame*2] * current
			dst[frame*2+1] += src[frame*2+1] * current
		}
	}
	return current
}

func advanceGain(current, target, step float32, frames int) float32 {
	if current < target {
		return min(target, current+step*float32(frames))
	}
	if current > target {
		return max(target, current-step*float32(frames))
	}
	return current
}

func (m *Mixer) ensureStreamPositionLocked(stem *mixerStem, frame int64) error {
	if stem.streamEnded && !stem.streamDirty {
		return io.EOF
	}
	if !stem.streamDirty && stem.streamFrame == frame {
		return nil
	}
	if actual := stem.track.Stream.Len(); actual >= 0 && frame >= actual {
		stem.streamEnded, stem.streamFrame = true, actual
		return io.EOF
	}
	if err := stem.track.Stream.SetPosition(frame); err != nil {
		stem.streamEnded = true
		return err
	}
	stem.streamFrame, stem.streamDirty, stem.streamEnded = frame, false, false
	return nil
}

// readStemChunkLocked returns one stereo chunk for either in-memory PCM or a
// streaming decoder. Multi-channel streams are downmixed after decoding; PCM is
// already normalized to stereo when installed.
func (m *Mixer) readStemChunkLocked(stem *mixerStem, frame int64, frames int) ([]float32, int, error) {
	if stem.track.Stream == nil {
		pcm := stem.track.PCM
		available := 0
		if frame < int64(pcm.Frames()) {
			available = min(frames, pcm.Frames()-int(frame))
		}
		return pcm.Samples[int(frame)*2 : int(frame)*2+available*2], available, nil
	}
	channels := stem.track.PCM.Channels
	if frames <= 0 || channels <= 0 {
		return nil, 0, nil
	}
	if err := m.ensureStreamPositionLocked(stem, frame); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	need := frames * channels
	if cap(m.streamScratch) < need {
		m.streamScratch = make([]float32, need)
	}
	raw := m.streamScratch[:need]
	got := 0
	var err error
	for got < frames {
		n, readErr := stem.track.Stream.Read(raw[got*channels : need])
		n -= n % channels
		got += n / channels
		stem.streamFrame += int64(n / channels)
		if readErr != nil {
			stem.streamEnded = true
			if !errors.Is(readErr, io.EOF) {
				err = readErr
			}
			break
		}
		if n == 0 {
			stem.streamEnded = true
			err = io.ErrNoProgress
			break
		}
	}
	if channels == 2 {
		return raw[:got*channels], got, err
	}
	if cap(m.stereoScratch) < frames*2 {
		m.stereoScratch = make([]float32, frames*2)
	}
	stereo := m.stereoScratch[:got*2]
	for i := 0; i < got; i++ {
		v := stereoFrameFromSamples(raw[i*channels : (i+1)*channels])
		stereo[i*2], stereo[i*2+1] = v[0], v[1]
	}
	return stereo, got, err
}

func (m *Mixer) readFastLocked(dst []float32, frames int) (int, error) {
	if m.sourceFrame >= m.frames {
		return 0, nil
	}
	produce := min(frames, int(m.frames-m.sourceFrame))
	if produce <= 0 {
		return 0, nil
	}
	startFrame := m.sourceFrame
	rampStep := float32(1)
	if m.sampleRate > 0 {
		rampStep = 1 / (float32(m.sampleRate) * 0.050)
	}
	var firstErr error
	mixed := false
	for i := range m.stems {
		stem := &m.stems[i]
		target, current := stemEffectiveGain(stem.track), stem.currentGain
		if current == 0 && target == 0 {
			continue
		}
		src, available, err := m.readStemChunkLocked(stem, startFrame, produce)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if available > 0 {
			if current == target {
				if !mixed {
					mixSetStereo(dst, src, produce, available, current)
					mixed = true
				} else {
					mixConstantStereo(dst, src, available, current)
				}
			} else {
				if !mixed {
					clear(dst[:produce*2])
					mixed = true
				}
				current = mixRampedStereo(dst, src, available, current, target, rampStep)
			}
		}
		if current != target && available < produce {
			current = advanceGain(current, target, rampStep, produce-available)
		}
		stem.currentGain = current
	}
	if !mixed {
		clear(dst[:produce*2])
	}
	m.sourceFrame += int64(produce)
	m.baseFrame = m.sourceFrame
	return produce, firstErr
}

func (m *Mixer) readSourceFrameLocked() (SourceInputKind, [2]float32) {
	if m.pitchCachePos >= m.pitchCacheCount {
		if m.sourceFrame >= m.frames {
			return SourceInputEnd, [2]float32{}
		}
		fill := min(1024, int(m.frames-m.sourceFrame))
		if cap(m.pitchCache) < fill*2 {
			m.pitchCache = make([]float32, 2048)
		}
		baseFrame := m.baseFrame
		got, err := m.readFastLocked(m.pitchCache[:fill*2], fill)
		m.baseFrame = baseFrame
		if got == 0 || err != nil {
			return SourceInputEnd, [2]float32{}
		}
		m.pitchCachePos, m.pitchCacheCount = 0, got
	}
	index := m.pitchCachePos * 2
	frame := [2]float32{m.pitchCache[index], m.pitchCache[index+1]}
	m.pitchCachePos++
	return SourceInputFrame, frame
}

func (m *Mixer) processOutputLocked(rendered []float32, produced int) {
	if m.eq != nil {
		m.eq.Process(rendered)
	}
	rendered = rendered[:produced*2]
	target := m.masterTarget
	master, fadeRemaining := m.masterCurrent, m.seekFadeRemain
	peakL, peakR := m.meterPeaks[0], m.meterPeaks[1]
	if master == target && fadeRemaining == 0 {
		if master == 1 {
			for len(rendered) >= 2 {
				left := SoftLimit(rendered[0])
				right := SoftLimit(rendered[1])
				rendered[0], rendered[1] = left, right
				absL, absR := left, right
				if absL < 0 {
					absL = -absL
				}
				if absR < 0 {
					absR = -absR
				}
				peakL, peakR = max(peakL, absL), max(peakR, absR)
				rendered = rendered[2:]
			}
		} else {
			for index := 0; index < len(rendered); index += 2 {
				left := SoftLimit(rendered[index] * master)
				right := SoftLimit(rendered[index+1] * master)
				rendered[index], rendered[index+1] = left, right
				absL, absR := left, right
				if absL < 0 {
					absL = -absL
				}
				if absR < 0 {
					absR = -absR
				}
				peakL, peakR = max(peakL, absL), max(peakR, absR)
			}
		}
		m.meterPeaks = [2]float32{peakL, peakR}
		m.meterFrames += produced
		return
	}
	masterStep := float32(1)
	if m.sampleRate > 0 {
		masterStep = 1 / (float32(m.sampleRate) * 0.050)
	}
	for index := 0; index < len(rendered); index += 2 {
		if master < target {
			master = min(target, master+masterStep)
		} else if master > target {
			master = max(target, master-masterStep)
		}
		fadeGain := float32(1)
		if fadeRemaining > 0 && m.seekFadeTotal > 0 {
			fadeGain = float32(m.seekFadeTotal-fadeRemaining+1) / float32(m.seekFadeTotal)
			fadeRemaining--
		}
		left := SoftLimit(rendered[index] * master * fadeGain)
		right := SoftLimit(rendered[index+1] * master * fadeGain)
		rendered[index], rendered[index+1] = left, right
		absL, absR := left, right
		if absL < 0 {
			absL = -absL
		}
		if absR < 0 {
			absR = -absR
		}
		peakL, peakR = max(peakL, absL), max(peakR, absR)
	}
	m.masterCurrent, m.seekFadeRemain = master, fadeRemaining
	m.meterPeaks = [2]float32{peakL, peakR}
	m.meterFrames += produced
}

func (m *Mixer) Read(buf []float32) (int, error) {
	frames := len(buf) / 2
	if frames == 0 {
		return 0, nil
	}
	m.mu.Lock()
	raw := buf[:frames*2]
	produced := 0
	var sourceErr error
	fast := m.pitchSemitones == 0 && m.tempoRate == 1 && !m.processor.Active()
	if fast {
		produced, sourceErr = m.readFastLocked(raw, frames)
	} else {
		produced = m.processor.readInterleaved(m.pitchSemitones, m.tempoRate, 1, m.stereoSource, raw)
	}
	if produced > 0 {
		m.processOutputLocked(raw[:produced*2], produced)
	}

	var metering Metering
	emitMeter := false
	if m.meterFrames >= 1024 {
		m.peakRing[m.peakWriteIndex] = m.meterPeaks
		m.peakWriteIndex = (m.peakWriteIndex + 1) % len(m.peakRing)
		if m.meterCallback != nil {
			ring := make([][2]float32, len(m.peakRing))
			copy(ring, m.peakRing)
			metering.Peaks = model.PeakLevels{WriteIndex: m.peakWriteIndex, Peaks: ring}
			emitMeter = true
		}
		m.meterFrames, m.meterPeaks = 0, [2]float32{}
	}
	meterCallback, tap, rate := m.meterCallback, m.pcmTap, m.sampleRate
	finished := m.processor.Finished()
	if fast {
		finished = m.sourceFrame >= m.frames
	}
	m.mu.Unlock()

	if produced > 0 && tap != nil {
		tap(uint32(rate), 2, buf[:produced*2])
	}
	if emitMeter {
		meterCallback(metering)
	}
	if produced == 0 {
		if sourceErr != nil {
			return 0, sourceErr
		}
		if finished {
			return 0, io.EOF
		}
		return 0, nil
	}
	if sourceErr != nil {
		return produced * 2, sourceErr
	}
	if finished && produced < frames {
		return produced * 2, io.EOF
	}
	return produced * 2, nil
}
