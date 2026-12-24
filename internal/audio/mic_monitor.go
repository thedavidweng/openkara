package audio

import (
	"context"
	"errors"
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

// MicMonitor owns local microphone capture and the low-latency monitor
// render stream. Its samples go only to that output stream: never to the
// backing-track decoder, recordings, stems, or the PCM tap used by AirPlay.
type MicMonitor struct {
	bus *micBus

	mu                sync.Mutex
	enabled           bool
	running           bool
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
	externalInput     bool
	externalOwner     uint64
	externalRate      uint32

	levelBits atomic.Uint32
	done      chan struct{}
	closeOnce sync.Once
	hookMu    sync.RWMutex
	levelHook func(float32)
	stateHook func(model.MicrophoneState)
}

func NewMicMonitor() *MicMonitor {
	m := &MicMonitor{bus: newMicBus(), gain: 1, reverb: 0.3, popFilter: true, done: make(chan struct{})}
	go m.pollLevel()
	return m
}

func (m *MicMonitor) Close() {
	m.closeOnce.Do(func() {
		close(m.done)
		m.mu.Lock()
		m.stopLocked()
		m.mu.Unlock()
	})
}

func (m *MicMonitor) SetLevelHook(hook func(float32)) {
	m.hookMu.Lock()
	m.levelHook = hook
	m.hookMu.Unlock()
}

// SetStateHook receives what a phone changes, which the desktop UI did not
// ask for itself.
func (m *MicMonitor) SetStateHook(hook func(model.MicrophoneState)) {
	m.hookMu.Lock()
	m.stateHook = hook
	m.hookMu.Unlock()
}

// ReportState hands a phone's change to the state hook.
func (m *MicMonitor) ReportState(state model.MicrophoneState) {
	m.hookMu.RLock()
	hook := m.stateHook
	m.hookMu.RUnlock()
	if hook != nil {
		hook(state)
	}
}

func (m *MicMonitor) SetEnabled(ctx context.Context, enabled bool) (model.MicrophoneState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = ""
	m.externalInput = false
	if !enabled {
		m.enabled = false
		m.stopLocked()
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
	m.applyDSPLocked()
	if err := m.restartStreamsLocked(); err != nil {
		m.err = model.ErrMicrophoneUnavailable
		return m.snapshotLocked(), nil
	}
	return m.snapshotLocked(), nil
}

// SetExternalEnabled runs the monitor without opening a local capture device.
// Network PCM fed through FeedExternalPCM becomes the single input.
func (m *MicMonitor) SetExternalEnabled(enabled bool) (model.MicrophoneState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = ""
	if !enabled {
		m.enabled = false
		m.stopLocked()
		return m.snapshotLocked(), nil
	}
	m.externalInput = true
	m.enabled = true
	m.applyDSPLocked()
	if err := m.restartStreamsLocked(); err != nil {
		m.err = model.ErrMicrophoneUnavailable
		return m.snapshotLocked(), nil
	}
	return m.snapshotLocked(), nil
}

func (m *MicMonitor) SetDevice(deviceID string) (model.MicrophoneState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deviceID = deviceID
	m.err = ""
	if m.enabled {
		if err := m.restartStreamsLocked(); err != nil {
			m.err = model.ErrMicrophoneUnavailable
		}
	}
	return m.snapshotLocked(), nil
}

func (m *MicMonitor) SetGain(gain float32) model.MicrophoneState {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gain = min(MaxMicGain, max(0, gain))
	m.bus.setGain(m.gain)
	return m.snapshotLocked()
}

func (m *MicMonitor) SetReverb(amount float32) model.MicrophoneState {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reverb = clamp01(amount)
	m.bus.setReverb(m.reverb)
	return m.snapshotLocked()
}

func (m *MicMonitor) SetPopFilter(enabled bool) model.MicrophoneState {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.popFilter = enabled
	m.bus.popFilter.Store(enabled)
	return m.snapshotLocked()
}

func (m *MicMonitor) SetExclusive(enabled bool) (model.MicrophoneState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exclusive = enabled
	m.err = ""
	if m.enabled {
		if err := m.restartStreamsLocked(); err != nil {
			m.err = model.ErrMicrophoneUnavailable
		}
	}
	return m.snapshotLocked(), nil
}

// FeedExternalPCM is the small external-source entry point reserved for the
// network microphone: mono float PCM at sampleRate. It deliberately uses the
// network jitter profile. Feeding it makes the external source the owner of
// the single-producer bus; restarting monitoring returns to the device.
func (m *MicMonitor) FeedExternalPCM(sampleRate uint32, samples []float32) {
	m.mu.Lock()
	if !m.enabled || sampleRate == 0 || len(samples) == 0 {
		m.mu.Unlock()
		return
	}
	if m.externalOwner == 0 || m.externalRate != sampleRate {
		m.externalOwner = m.bus.attachInput(sampleRate, micLatencyNetwork)
		m.externalRate = sampleRate
	}
	owner := m.externalOwner
	m.mu.Unlock()
	m.bus.pushInput(owner, samples)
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
	return model.MicrophoneState{
		Supported:         micCaptureSupported(),
		Permission:        microphonePermission(),
		Enabled:           m.enabled,
		Running:           m.running && m.output != nil && (m.input != nil || m.externalInput),
		DeviceID:          m.deviceID,
		DeviceName:        m.deviceName,
		Devices:           append([]model.MicrophoneDevice(nil), devices...),
		Gain:              m.gain,
		Reverb:            m.reverb,
		PopFilter:         m.popFilter,
		Exclusive:         m.exclusive,
		ExclusiveFallback: m.exclusiveFallback,
		Error:             m.err,
	}
}

func (m *MicMonitor) applyDSPLocked() {
	m.bus.setEnabled(m.enabled)
	m.bus.setGain(m.gain)
	m.bus.setReverb(m.reverb)
	m.bus.popFilter.Store(m.popFilter)
}

func (m *MicMonitor) restartStreamsLocked() error {
	m.stopLocked()
	err := m.openStreamsLocked(m.exclusive)
	exclusiveFallback := false
	if m.exclusive && errors.Is(err, errMicExclusiveUnavailable) {
		exclusiveFallback = true
		err = m.openStreamsLocked(false)
	}
	if err != nil {
		m.stopLocked()
		return err
	}
	m.exclusiveFallback = exclusiveFallback
	m.running = true
	return nil
}

func (m *MicMonitor) openStreamsLocked(exclusive bool) error {
	m.bus.setEnabled(true)
	mixer := newMicMixer(micMonitorSampleRate)
	render := func(output []float32) { mixer.mixInto(m.bus, output, 2) }
	output, err := openMicOutput(render, exclusive)
	if err != nil {
		m.bus.setEnabled(false)
		return err
	}
	m.output = output
	if m.externalInput {
		return nil
	}
	if err := m.startInputLocked(exclusive); err != nil {
		m.stopLocked()
		return err
	}
	return nil
}

func (m *MicMonitor) startInputLocked(exclusive bool) error {
	m.closeInputLocked()
	var owner atomic.Uint64
	push := func(samples []float32) {
		if current := owner.Load(); current != 0 {
			m.bus.pushInput(current, samples)
		}
	}
	input, sampleRate, deviceName, err := openMicInput(m.deviceID, exclusive, push)
	if err != nil {
		return err
	}
	owner.Store(m.bus.attachInput(uint32(sampleRate), micLatencyWired))
	m.input = input
	m.inputOwner = owner.Load()
	m.deviceName = deviceName
	return nil
}

func (m *MicMonitor) closeInputLocked() {
	m.deviceName = ""
	if m.inputOwner != 0 {
		m.bus.detachInput(m.inputOwner)
		m.inputOwner = 0
	}
	if m.input != nil {
		_ = m.input.Close()
		m.input = nil
	}
}

func (m *MicMonitor) stopLocked() {
	m.closeInputLocked()
	if m.output != nil {
		_ = m.output.Close()
		m.output = nil
	}
	m.exclusiveFallback = false
	m.externalOwner = 0
	m.externalRate = 0
	m.running = false
	m.bus.setEnabled(false)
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
		peak := m.bus.takeLevel()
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
