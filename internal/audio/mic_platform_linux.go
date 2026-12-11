//go:build linux && !android && (amd64 || arm64)

package audio

import (
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/thedavidweng/openkara/internal/model"
)

const (
	micLinuxFrames       = 256
	micLinuxInputBytes   = micLinuxFrames * 4
	micLinuxOutputBytes  = micLinuxFrames * 2 * 4
	micPAStreamPlayback  = 1
	micPAStreamRecord    = 2
	micPASampleFloat32LE = 5
)

var (
	micPulseLoad     sync.Once
	micPulseErr      error
	micPulseLib      uintptr
	micPASimpleNew   func(server, name *byte, dir int32, dev, stream *byte, spec *micPASampleSpec, chmap, attr unsafe.Pointer, err *int32) uintptr
	micPASimpleRead  func(s uintptr, data unsafe.Pointer, bytes uintptr, err *int32) int32
	micPASimpleWrite func(s uintptr, data unsafe.Pointer, bytes uintptr, err *int32) int32
	micPASimpleFree  func(s uintptr)
	micPAStrerror    func(err int32) string
)

type micPASampleSpec struct {
	format   int32
	rate     uint32
	channels uint8
}

type micPABufferAttr struct {
	maxLength, tLength, preBuf, minReq, fragSize uint32
}

func micLoadPulse() error {
	micPulseLoad.Do(func() {
		var err error
		micPulseLib, err = purego.Dlopen("libpulse-simple.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			micPulseErr = err
			return
		}
		purego.RegisterLibFunc(&micPASimpleNew, micPulseLib, "pa_simple_new")
		purego.RegisterLibFunc(&micPASimpleRead, micPulseLib, "pa_simple_read")
		purego.RegisterLibFunc(&micPASimpleWrite, micPulseLib, "pa_simple_write")
		purego.RegisterLibFunc(&micPASimpleFree, micPulseLib, "pa_simple_free")
		purego.RegisterLibFunc(&micPAStrerror, micPulseLib, "pa_strerror")
	})
	return micPulseErr
}

func micCString(value string) *byte {
	b := append([]byte(value), 0)
	return &b[0]
}

func micCaptureSupported() bool { return true }

func listMicInputDevices() []model.MicrophoneDevice {
	// PulseAudio's simple API has no source enumeration. The default source
	// follows the system, as the output backend's default sink does.
	return nil
}

type micLinuxInput struct {
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func openMicInput(deviceID string, _ bool, push func([]float32)) (micInputHandle, int, string, error) {
	input := &micLinuxInput{stop: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan error, 1)
	go input.run(deviceID, push, ready)
	if err := <-ready; err != nil {
		<-input.done
		return nil, 0, "", err
	}
	return input, micMonitorSampleRate, "Default input", nil
}

func (d *micLinuxInput) Close() error {
	d.closeOnce.Do(func() {
		close(d.stop)
		<-d.done
	})
	return nil
}

func (d *micLinuxInput) run(deviceID string, push func([]float32), ready chan<- error) {
	defer close(d.done)
	stream, err := micOpenPulseCapture(deviceID)
	if err != nil {
		ready <- err
		return
	}
	ready <- nil
	defer stream.close()
	buf := make([]byte, micLinuxInputBytes)
	for {
		select {
		case <-d.stop:
			return
		default:
		}
		n, err := stream.read(buf)
		if err != nil {
			return
		}
		count := n / 4
		if count > 0 {
			push(unsafe.Slice((*float32)(unsafe.Pointer(&buf[0])), count))
		}
	}
}

type micPulseCapture struct{ s uintptr }

func micOpenPulseCapture(deviceID string) (*micPulseCapture, error) {
	if err := micLoadPulse(); err != nil {
		return nil, err
	}
	spec := micPASampleSpec{format: micPASampleFloat32LE, rate: micMonitorSampleRate, channels: 1}
	attr := micPABufferAttr{maxLength: 4096, tLength: ^uint32(0), preBuf: ^uint32(0), minReq: ^uint32(0), fragSize: micLinuxInputBytes}
	var device *byte
	if deviceID != "" {
		device = micCString(deviceID)
	}
	name := "openkara"
	var code int32
	stream := micPASimpleNew(nil, micCString(name), micPAStreamRecord, device, micCString(name), &spec, nil, unsafe.Pointer(&attr), &code)
	if stream == 0 {
		return nil, fmt.Errorf("PulseAudio capture: %s", micPAStrerror(code))
	}
	return &micPulseCapture{s: stream}, nil
}

func (d *micPulseCapture) read(buf []byte) (int, error) {
	var code int32
	if micPASimpleRead(d.s, unsafe.Pointer(&buf[0]), uintptr(len(buf)), &code) < 0 {
		return 0, fmt.Errorf("PulseAudio capture: %s", micPAStrerror(code))
	}
	return len(buf), nil
}

func (d *micPulseCapture) close() { micPASimpleFree(d.s) }

type micLinuxOutput struct {
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func openMicOutput(render func([]float32), _ bool) (micOutputHandle, error) {
	output := &micLinuxOutput{stop: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan error, 1)
	go output.run(render, ready)
	if err := <-ready; err != nil {
		<-output.done
		return nil, err
	}
	return output, nil
}

func (d *micLinuxOutput) Close() error {
	d.closeOnce.Do(func() {
		close(d.stop)
		<-d.done
	})
	return nil
}

func (d *micLinuxOutput) run(render func([]float32), ready chan<- error) {
	defer close(d.done)
	stream, err := micOpenPulsePlayback()
	if err != nil {
		ready <- err
		return
	}
	ready <- nil
	defer stream.close()
	buf := make([]float32, micLinuxFrames*2)
	for {
		select {
		case <-d.stop:
			return
		default:
		}
		clear(buf)
		render(buf)
		if err := stream.write(buf); err != nil {
			return
		}
	}
}

type micPulsePlayback struct{ s uintptr }

func micOpenPulsePlayback() (*micPulsePlayback, error) {
	if err := micLoadPulse(); err != nil {
		return nil, err
	}
	spec := micPASampleSpec{format: micPASampleFloat32LE, rate: micMonitorSampleRate, channels: 2}
	attr := micPABufferAttr{
		maxLength: ^uint32(0), tLength: uint32(micLinuxFrames * 2 * 4 * 2),
		preBuf: ^uint32(0), minReq: micLinuxOutputBytes, fragSize: ^uint32(0),
	}
	name := "openkara"
	var code int32
	stream := micPASimpleNew(nil, micCString(name), micPAStreamPlayback, nil, micCString(name), &spec, nil, unsafe.Pointer(&attr), &code)
	if stream == 0 {
		return nil, fmt.Errorf("PulseAudio playback: %s", micPAStrerror(code))
	}
	return &micPulsePlayback{s: stream}, nil
}

func (d *micPulsePlayback) write(samples []float32) error {
	var code int32
	if micPASimpleWrite(d.s, unsafe.Pointer(&samples[0]), uintptr(len(samples)*4), &code) < 0 {
		return fmt.Errorf("PulseAudio playback: %s", micPAStrerror(code))
	}
	return nil
}

func (d *micPulsePlayback) close() { micPASimpleFree(d.s) }
