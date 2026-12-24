package audio

import (
	"context"
	"errors"
	"iter"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/thedavidweng/openkara/internal/model"
)

const micMonitorSampleRate = 48000

type micInputHandle interface{ Close() error }
type micOutputHandle interface{ Close() error }

// MaxPhoneVoices is how many phones can sing at once, besides the computer's
// own microphone. Every open microphone also hears the speaker, and four
// phones share the Wi-Fi without trouble.
const MaxPhoneVoices = 4

var errPhoneVoicesTaken = errors.New("every phone microphone is taken")

// micVoice is one singer: what the microphone sent, and how it is played.
type micVoice struct {
	bus   *micBus
	mixer *micMixer
}

// phoneSinger is who sings into a phone voice. The key recognizes the phone
// when it comes back.
type phoneSinger struct {
	key, name string
}

// MicMonitor owns local microphone capture, the voices of singing phones, and
// the low-latency monitor render stream they share. Its samples go only to that output stream: never to the
// backing-track decoder, recordings, stems, or the PCM tap used by AirPlay.
type MicMonitor struct {
	local  micVoice
	phones [MaxPhoneVoices]micVoice

	singers [MaxPhoneVoices]phoneSinger
	// phoneLevels keeps the level of each phone key until OpenKara quits.
	phoneLevels map[string]float32

	openInput  func(deviceID string, exclusive bool, push func([]float32)) (micInputHandle, int, string, error)
	openOutput func(render func([]float32), exclusive bool) (micOutputHandle, error)

	mu                sync.Mutex
	enabled           bool
	deviceID          string
	deviceName        string
	gain              float32
	reverb            float32
	popFilter         bool
	exclusive         bool
	exclusiveFallback bool
	err               model.ErrorCode
	input             micInputHandle
	inputOwner        uint64
	output            micOutputHandle

	levelBits atomic.Uint32
	done      chan struct{}
	closeOnce sync.Once
	hookMu    sync.RWMutex
	levelHook func(float32)
	phoneHook func()
}

func NewMicMonitor() *MicMonitor {
	m := &MicMonitor{openInput: openMicInput, openOutput: openMicOutput, gain: 1, reverb: 0.3, popFilter: true, phoneLevels: map[string]float32{}, done: make(chan struct{})}
	for voice := range m.voices() {
		*voice = micVoice{bus: newMicBus(), mixer: newMicMixer(micMonitorSampleRate)}
	}
	go m.pollLevel()
	return m
}

func (m *MicMonitor) Close() {
	m.closeOnce.Do(func() {
		close(m.done)
		m.mu.Lock()
		m.closeStreamsLocked()
		m.mu.Unlock()
	})
}

func (m *MicMonitor) voices() iter.Seq[*micVoice] {
	return func(yield func(*micVoice) bool) {
		if !yield(&m.local) {
			return
		}
		for i := range m.phones {
			if !yield(&m.phones[i]) {
				return
			}
		}
	}
}

func (m *MicMonitor) SetLevelHook(hook func(float32)) {
	m.hookMu.Lock()
	m.levelHook = hook
	m.hookMu.Unlock()
}

// SetPhoneHook is told when a phone changes the microphone, which the desktop
// UI did not ask for itself. It reads State for what is current.
func (m *MicMonitor) SetPhoneHook(hook func()) {
	m.hookMu.Lock()
	m.phoneHook = hook
	m.hookMu.Unlock()
}

// PhoneChanged reports a phone's change to the phone hook.
func (m *MicMonitor) PhoneChanged() {
	m.hookMu.RLock()
	hook := m.phoneHook
	m.hookMu.RUnlock()
	if hook != nil {
		hook()
	}
}

// SetEnabled turns the computer's microphone on, beside any phones, or turns
// every microphone off.
func (m *MicMonitor) SetEnabled(ctx context.Context, enabled bool) (model.MicrophoneState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = ""
	if !enabled {
		m.enabled = false
		for i := range m.phones {
			m.phones[i].bus.detachInput(m.phones[i].bus.owner.Load())
		}
		m.closeStreamsLocked()
		return m.snapshotLocked(), nil
	}
	if !micCaptureSupported() {
		m.err = model.ErrMicrophoneUnavailable
		return m.snapshotLocked(), nil
	}
	permission := microphonePermission()
	switch permission {
	case model.MicrophonePermissionDenied:
		m.err = model.ErrMicrophonePermissionDenied
		return m.snapshotLocked(), nil
	case model.MicrophonePermissionNotDetermined, model.MicrophonePermissionUnknown:
		status, err := permissionflow.Request(ctx, permissionflow.Microphone)
		if err != nil && !errors.Is(err, errors.ErrUnsupported) {
			m.err = model.ErrMicrophoneUnavailable
			return m.snapshotLocked(), nil
		}
		permission = microphonePermissionFrom(status)
		if permission == model.MicrophonePermissionDenied {
			m.err = model.ErrMicrophonePermissionDenied
			return m.snapshotLocked(), nil
		}
	}

	m.enabled = true
	if err := m.openStreamsLocked(); err != nil {
		m.err = model.ErrMicrophoneUnavailable
	}
	return m.snapshotLocked(), nil
}

// OpenPhone adds a singing phone that sends mono samples at sampleRate. A phone
// that sang before under the same key gets its level back.
func (m *MicMonitor) OpenPhone(key, name string, sampleRate uint32) (*PhoneVoice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.phones {
		bus := m.phones[i].bus
		if bus.owner.Load() != 0 {
			continue
		}
		voice := &PhoneVoice{monitor: m, bus: bus, owner: bus.attachInput(sampleRate, micLatencyNetwork)}
		if err := m.openStreamsLocked(); err != nil {
			bus.detachInput(voice.owner)
			m.closeIdleStreamsLocked()
			return nil, err
		}
		m.singers[i] = phoneSinger{key: key, name: name}
		m.applyGainLocked()
		return voice, nil
	}
	return nil, errPhoneVoicesTaken
}

// PhoneVoice is one singing phone. One goroutine feeds it.
type PhoneVoice struct {
	monitor *MicMonitor
	bus     *micBus
	owner   uint64
}

// Feed plays samples. It reports false once the host turned the microphones off.
func (v *PhoneVoice) Feed(samples []float32) bool {
	if v.bus.owner.Load() != v.owner {
		return false
	}
	v.bus.pushInput(v.owner, samples)
	return true
}

func (v *PhoneVoice) Close() {
	v.monitor.mu.Lock()
	defer v.monitor.mu.Unlock()
	v.bus.detachInput(v.owner)
	v.monitor.closeIdleStreamsLocked()
}

func (m *MicMonitor) SetDevice(deviceID string) (model.MicrophoneState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deviceID = deviceID
	m.err = ""
	if m.enabled || m.phoneCount() > 0 {
		m.closeStreamsLocked()
		if err := m.openStreamsLocked(); err != nil {
			m.err = model.ErrMicrophoneUnavailable
		}
	}
	return m.snapshotLocked(), nil
}

func (m *MicMonitor) SetGain(gain float32) model.MicrophoneState {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gain = min(MaxMicGain, max(0, gain))
	m.applyGainLocked()
	return m.snapshotLocked()
}

// SetPhoneLevel sets how loud the phone in slot is beside the other singers.
func (m *MicMonitor) SetPhoneLevel(slot int, level float32) model.MicrophoneState {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.phoneLevels[m.singers[slot].key] = min(MaxPhoneLevel, max(0, level))
	m.applyGainLocked()
	return m.snapshotLocked()
}

func (m *MicMonitor) applyGainLocked() {
	m.local.bus.setGain(m.gain)
	for i := range m.phones {
		m.phones[i].bus.setGain(m.gain * m.phoneLevelLocked(i))
	}
}

func (m *MicMonitor) phoneLevelLocked(slot int) float32 {
	if level, set := m.phoneLevels[m.singers[slot].key]; set {
		return level
	}
	return 1
}

func (m *MicMonitor) SetReverb(amount float32) model.MicrophoneState {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reverb = clamp01(amount)
	for voice := range m.voices() {
		voice.bus.setReverb(m.reverb)
	}
	return m.snapshotLocked()
}

func (m *MicMonitor) SetPopFilter(enabled bool) model.MicrophoneState {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.popFilter = enabled
	for voice := range m.voices() {
		voice.bus.popFilter.Store(enabled)
	}
	return m.snapshotLocked()
}

func (m *MicMonitor) SetExclusive(enabled bool) (model.MicrophoneState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exclusive = enabled
	m.err = ""
	if m.enabled || m.phoneCount() > 0 {
		m.closeStreamsLocked()
		if err := m.openStreamsLocked(); err != nil {
			m.err = model.ErrMicrophoneUnavailable
		}
	}
	return m.snapshotLocked(), nil
}

func (m *MicMonitor) OpenSystemSettings() error {
	return permissionflow.OpenSettings(permissionflow.Microphone)
}

func (m *MicMonitor) State() model.MicrophoneState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *MicMonitor) Level() float32 {
	return math.Float32frombits(m.levelBits.Load())
}

func (m *MicMonitor) snapshotLocked() model.MicrophoneState {
	devices := listMicInputDevices()
	var phones []model.MicrophonePhone
	for i := range m.phones {
		if m.phones[i].bus.owner.Load() != 0 {
			phones = append(phones, model.MicrophonePhone{Slot: i, Name: m.singers[i].name, Level: m.phoneLevelLocked(i)})
		}
	}
	return model.MicrophoneState{
		Supported:         micCaptureSupported(),
		Permission:        microphonePermission(),
		Enabled:           m.enabled || m.phoneCount() > 0,
		Running:           m.output != nil && (m.input != nil || m.phoneCount() > 0),
		DeviceID:          m.deviceID,
		DeviceName:        m.deviceName,
		Devices:           append([]model.MicrophoneDevice(nil), devices...),
		Gain:              m.gain,
		Reverb:            m.reverb,
		PopFilter:         m.popFilter,
		Exclusive:         m.exclusive,
		ExclusiveFallback: m.exclusiveFallback,
		Phones:            phones,
		Error:             m.err,
	}
}

func (m *MicMonitor) phoneCount() int {
	count := 0
	for i := range m.phones {
		if m.phones[i].bus.owner.Load() != 0 {
			count++
		}
	}
	return count
}

// openStreamsLocked opens the streams that are wanted and not open yet, so a
// singer who joins does not interrupt the others.
func (m *MicMonitor) openStreamsLocked() error {
	err := m.openMissingLocked(m.exclusive && !m.exclusiveFallback)
	if errors.Is(err, errMicExclusiveUnavailable) {
		m.closeStreamsLocked()
		m.exclusiveFallback = true
		err = m.openMissingLocked(false)
	}
	if err != nil {
		m.closeIdleStreamsLocked()
	}
	return err
}

func (m *MicMonitor) openMissingLocked(exclusive bool) error {
	if m.output == nil {
		output, err := m.openOutput(func(output []float32) {
			for voice := range m.voices() {
				voice.mixer.mixInto(voice.bus, output, 2)
			}
		}, exclusive)
		if err != nil {
			return err
		}
		m.output = output
	}
	if !m.enabled || m.input != nil {
		return nil
	}
	var owner atomic.Uint64
	push := func(samples []float32) {
		if current := owner.Load(); current != 0 {
			m.local.bus.pushInput(current, samples)
		}
	}
	input, sampleRate, deviceName, err := m.openInput(m.deviceID, exclusive, push)
	if err != nil {
		return err
	}
	m.input, m.deviceName = input, deviceName
	m.inputOwner = m.local.bus.attachInput(uint32(sampleRate), micLatencyWired)
	owner.Store(m.inputOwner)
	return nil
}

func (m *MicMonitor) closeStreamsLocked() {
	m.deviceName = ""
	m.local.bus.detachInput(m.inputOwner)
	if m.input != nil {
		_ = m.input.Close()
		m.input = nil
	}
	if m.output != nil {
		_ = m.output.Close()
		m.output = nil
	}
	m.exclusiveFallback = false
}

func (m *MicMonitor) closeIdleStreamsLocked() {
	if m.input == nil && m.phoneCount() == 0 {
		m.closeStreamsLocked()
	}
}

func (m *MicMonitor) pollLevel() {
	ticker := time.NewTicker(33 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-m.done:
			return
		case <-ticker.C:
		}
		peak := float32(0)
		for voice := range m.voices() {
			peak = max(peak, voice.bus.takeLevel())
		}
		bits := m.levelBits.Load()
		level := math.Float32frombits(bits)
		if peak > level {
			level = peak
		} else {
			level *= 0.82
		}
		if level < 0.002 {
			level = 0
		}
		m.levelBits.Store(math.Float32bits(level))
		m.hookMu.RLock()
		hook := m.levelHook
		m.hookMu.RUnlock()
		if hook != nil {
			hook(level)
		}
	}
}

func microphonePermission() model.MicrophonePermission {
	status, err := permissionflow.Check(permissionflow.Microphone)
	if errors.Is(err, errors.ErrUnsupported) {
		if permissionflow.Allowed(permissionflow.Microphone) {
			return model.MicrophonePermissionNotRequired
		}
		return model.MicrophonePermissionUnknown
	}
	if err != nil {
		return model.MicrophonePermissionUnknown
	}
	return microphonePermissionFrom(status)
}

func microphonePermissionFrom(status permissionflow.Status) model.MicrophonePermission {
	switch status {
	case permissionflow.NotDetermined:
		return model.MicrophonePermissionNotDetermined
	case permissionflow.Denied:
		return model.MicrophonePermissionDenied
	case permissionflow.Granted:
		return model.MicrophonePermissionGranted
	default:
		return model.MicrophonePermissionUnknown
	}
}
