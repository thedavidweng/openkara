//go:build windows && (amd64 || arm64)

package audio

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/thedavidweng/openkara/internal/model"
)

type micGUID struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

var (
	micCLSIDMMDeviceEnumerator = micGUID{0xbcde0395, 0xe52f, 0x467c, [8]byte{0x8e, 0x3d, 0xc4, 0x57, 0x92, 0x91, 0x69, 0x2e}}
	micIIDIMMDeviceEnumerator  = micGUID{0xa95664d2, 0x9614, 0x4f35, [8]byte{0xa7, 0x46, 0xde, 0x8d, 0xb6, 0x36, 0x17, 0xe6}}
	micIIDIAudioClient         = micGUID{0x1cb9ad4c, 0xdbfa, 0x4c32, [8]byte{0xb1, 0x78, 0xc2, 0xf5, 0x68, 0xa7, 0x03, 0xb2}}
	micIIDIAudioClient3        = micGUID{0x7ed4ee07, 0x8e67, 0x4cd4, [8]byte{0x8c, 0x1a, 0x2b, 0x7a, 0x59, 0x87, 0xad, 0x42}}
	micIIDIAudioCaptureClient  = micGUID{0xc8adbd64, 0xe71e, 0x48a0, [8]byte{0xa4, 0xde, 0x18, 0x5c, 0x39, 0x5c, 0xd3, 0x17}}
	micIIDIAudioRenderClient   = micGUID{0xf294acfc, 0x3146, 0x4483, [8]byte{0xa7, 0xbf, 0xad, 0xdc, 0xa7, 0xc2, 0x60, 0xe2}}
	micKSSubtypePCM            = micGUID{0x00000001, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	micKSSubtypeFloat          = micGUID{0x00000003, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	micPKEYFriendlyName        = struct {
		guid micGUID
		pid  uint32
	}{micGUID{0xa45c254e, 0xdf1c, 0x4efd, [8]byte{0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0}}, 14}

	micOLE32                = syscall.NewLazyDLL("ole32.dll")
	micKernel32             = syscall.NewLazyDLL("kernel32.dll")
	micProcCoInitializeEx   = micOLE32.NewProc("CoInitializeEx")
	micProcCoCreateInstance = micOLE32.NewProc("CoCreateInstance")
	micProcCoTaskMemFree    = micOLE32.NewProc("CoTaskMemFree")
	micProcPropVariantClear = micOLE32.NewProc("PropVariantClear")
	micProcCreateEventW     = micKernel32.NewProc("CreateEventW")
	micProcCloseHandle      = micKernel32.NewProc("CloseHandle")
)

const (
	micCLSCTXAll                 = 0x17
	micCOINITMultithreaded       = 0
	micERender                   = 0
	micECapture                  = 1
	micEConsole                  = 0
	micDeviceStateActive         = 1
	micSTGMRead                  = 0
	micVTLPWSTR                  = 31
	micWaveFormatPCM             = 1
	micWaveFormatFloat           = 3
	micWaveFormatExtensibleTag   = 0xfffe
	micShareModeExclusive        = 1
	micStreamFlagsEventCB        = 0x00040000
	micStreamFlagsNoPersist      = 0x00080000
	micBufferFlagsSilent         = 1
	micWindowsMinimumPeriod100NS = 30000 // 3 ms
)

type micWaveFormatExtensible struct {
	formatTag      uint16
	channels       uint16
	samplesPerSec  uint32
	avgBytesPerSec uint32
	blockAlign     uint16
	bitsPerSample  uint16
	size           uint16
	validBits      uint16
	channelMask    uint32
	subFormat      micGUID
}

type micOutputSample int

const (
	micOutputFloat32 micOutputSample = iota
	micOutputInt16
)

func micCOMCall(obj uintptr, i int, args ...uintptr) uintptr {
	var a [16]uintptr
	a[0] = obj
	n := copy(a[1:], args)
	r, _, _ := syscall.SyscallN(micMethod(obj, i), a[:n+1]...)
	return r
}

func micMethod(obj uintptr, i int) uintptr {
	vtbl := *(*uintptr)(micNative(obj))
	return *(*uintptr)(unsafe.Add(micNative(vtbl), i*int(unsafe.Sizeof(uintptr(0)))))
}

func micNative(addr uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&addr)) }

func micFailed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

func micHRESULT(what string, hr uintptr) error {
	return fmt.Errorf("%s failed (HRESULT %#08x)", what, uint32(hr))
}

func micRelease(obj uintptr) {
	if obj != 0 {
		micCOMCall(obj, 2)
	}
}

func micInitCOM() error {
	runtime.LockOSThread()
	hr, _, _ := micProcCoInitializeEx.Call(0, micCOINITMultithreaded)
	if micFailed(hr) {
		runtime.UnlockOSThread()
		return micHRESULT("CoInitializeEx", hr)
	}
	return nil
}

func micCreateEnumerator() (uintptr, error) {
	var enumerator uintptr
	hr, _, _ := micProcCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&micCLSIDMMDeviceEnumerator)), 0, micCLSCTXAll,
		uintptr(unsafe.Pointer(&micIIDIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enumerator)))
	if micFailed(hr) {
		return 0, micHRESULT("CoCreateInstance(MMDeviceEnumerator)", hr)
	}
	return enumerator, nil
}

func micEndpointID(device uintptr) (string, error) {
	var p *uint16
	if hr := micCOMCall(device, 5, uintptr(unsafe.Pointer(&p))); micFailed(hr) {
		return "", micHRESULT("IMMDevice.GetId", hr)
	}
	defer micProcCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	n := 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(p), n*2)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice(p, n)), nil
}

func micCaptureDevice(enumerator uintptr, id string) (uintptr, error) {
	var device uintptr
	var hr uintptr
	if id == "" {
		hr = micCOMCall(enumerator, 4, micECapture, micEConsole, uintptr(unsafe.Pointer(&device)))
		if micFailed(hr) && uint32(hr) == 0x80070490 {
			return 0, errors.New("no audio input device")
		}
	} else {
		utf16, err := syscall.UTF16PtrFromString(id)
		if err != nil {
			return 0, err
		}
		hr = micCOMCall(enumerator, 5, uintptr(unsafe.Pointer(utf16)), uintptr(unsafe.Pointer(&device)))
	}
	if micFailed(hr) {
		return 0, micHRESULT("opening capture endpoint", hr)
	}
	return device, nil
}

func micDefaultCaptureID(enumerator uintptr) string {
	device, err := micCaptureDevice(enumerator, "")
	if err != nil {
		return ""
	}
	defer micRelease(device)
	id, _ := micEndpointID(device)
	return id
}

type micPropVariant struct {
	vt        uint16
	reserved  [3]uint16
	value     unsafe.Pointer
	remainder uintptr
}

func listMicInputDevices() []model.MicrophoneDevice {
	if err := micInitCOM(); err != nil {
		return nil
	}
	defer runtime.UnlockOSThread()
	enumerator, err := micCreateEnumerator()
	if err != nil {
		return nil
	}
	defer micRelease(enumerator)
	var collection uintptr
	if hr := micCOMCall(enumerator, 3, micECapture, micDeviceStateActive, uintptr(unsafe.Pointer(&collection))); micFailed(hr) {
		return nil
	}
	defer micRelease(collection)
	var count uint32
	if hr := micCOMCall(collection, 3, uintptr(unsafe.Pointer(&count))); micFailed(hr) {
		return nil
	}
	defaultID := micDefaultCaptureID(enumerator)
	devices := make([]model.MicrophoneDevice, 0, count)
	for i := uint32(0); i < count; i++ {
		var device uintptr
		if hr := micCOMCall(collection, 4, uintptr(i), uintptr(unsafe.Pointer(&device))); micFailed(hr) {
			continue
		}
		id, _ := micEndpointID(device)
		name := id
		var store uintptr
		if hr := micCOMCall(device, 4, micSTGMRead, uintptr(unsafe.Pointer(&store))); !micFailed(hr) {
			var value micPropVariant
			if hr := micCOMCall(store, 5, uintptr(unsafe.Pointer(&micPKEYFriendlyName)), uintptr(unsafe.Pointer(&value))); !micFailed(hr) && value.vt == micVTLPWSTR && value.value != nil {
				length := 0
				for *(*uint16)(unsafe.Add(value.value, length*2)) != 0 {
					length++
				}
				name = syscall.UTF16ToString(unsafe.Slice((*uint16)(value.value), length))
			}
			micProcPropVariantClear.Call(uintptr(unsafe.Pointer(&value)))
			micRelease(store)
		}
		micRelease(device)
		if id != "" && name != "" {
			devices = append(devices, model.MicrophoneDevice{ID: id, Name: name, Default: id == defaultID})
		}
	}
	return devices
}

func micCopyFormat(source unsafe.Pointer) micWaveFormatExtensible {
	base := (*struct {
		formatTag      uint16
		channels       uint16
		samplesPerSec  uint32
		avgBytesPerSec uint32
		blockAlign     uint16
		bitsPerSample  uint16
		size           uint16
	})(source)
	size := 18 + int(base.size)
	size = min(size, int(unsafe.Sizeof(micWaveFormatExtensible{})))
	var format micWaveFormatExtensible
	copy(unsafe.Slice((*byte)(unsafe.Pointer(&format)), unsafe.Sizeof(format))[:size], unsafe.Slice((*byte)(source), size))
	return format
}

func micFormatIsFloat(format *micWaveFormatExtensible) bool {
	if format.formatTag == micWaveFormatFloat {
		return true
	}
	return format.formatTag == micWaveFormatExtensibleTag && format.subFormat == micKSSubtypeFloat
}

func micFormatIsPCM(format *micWaveFormatExtensible) bool {
	if format.formatTag == micWaveFormatPCM {
		return true
	}
	return format.formatTag == micWaveFormatExtensibleTag && format.subFormat == micKSSubtypePCM
}

// micDecodePCM averages interleaved channels to mono. WASAPI capture is
// interleaved; float, 16-bit, 24-bit and 32-bit PCM cover device mix formats.
func micDecodePCM(data unsafe.Pointer, frames int, format *micWaveFormatExtensible, out []float32) []float32 {
	channels := int(format.channels)
	if data == nil || frames <= 0 || channels <= 0 || len(out) < frames {
		return nil
	}
	if micFormatIsFloat(format) && format.bitsPerSample == 32 {
		samples := unsafe.Slice((*float32)(data), frames*channels)
		for frame := range frames {
			sum := float32(0)
			for ch := range channels {
				sum += samples[frame*channels+ch]
			}
			out[frame] = sum / float32(channels)
		}
		return out[:frames]
	}
	if !micFormatIsPCM(format) {
		return nil
	}
	bytes := int(format.blockAlign) * frames
	raw := unsafe.Slice((*byte)(data), bytes)
	stride := int(format.blockAlign)
	width := int(format.bitsPerSample+7) / 8
	for frame := range frames {
		sum := float64(0)
		for ch := range channels {
			offset := frame*stride + ch*width
			var sample float64
			switch format.bitsPerSample {
			case 16:
				v := int16(binaryLittleEndianUint16(raw[offset:]))
				sample = float64(v) / 32768
			case 24:
				v := int32(raw[offset]) | int32(raw[offset+1])<<8 | int32(raw[offset+2])<<16
				if v&0x800000 != 0 {
					v |= ^0xffffff
				}
				sample = float64(v) / 8388608
			case 32:
				v := int32(binaryLittleEndianUint32(raw[offset:]))
				sample = float64(v) / 2147483648
			default:
				return nil
			}
			sum += sample
		}
		out[frame] = float32(sum / float64(channels))
	}
	return out[:frames]
}

func binaryLittleEndianUint16(b []byte) uint16 { return uint16(b[0]) | uint16(b[1])<<8 }
func binaryLittleEndianUint32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func micInitSharedLowLatency(client uintptr, format *micWaveFormatExtensible, flags uintptr) (uint32, error) {
	var client3 uintptr
	if hr := micCOMCall(client, 0, uintptr(unsafe.Pointer(&micIIDIAudioClient3)), uintptr(unsafe.Pointer(&client3))); micFailed(hr) || client3 == 0 {
		return 0, micHRESULT("IAudioClient.QueryInterface(IAudioClient3)", hr)
	}
	defer micRelease(client3)
	var defaultPeriod, fundamental, minimum, maximum uint32
	if hr := micCOMCall(client3, 18, uintptr(unsafe.Pointer(format)), uintptr(unsafe.Pointer(&defaultPeriod)), uintptr(unsafe.Pointer(&fundamental)), uintptr(unsafe.Pointer(&minimum)), uintptr(unsafe.Pointer(&maximum))); micFailed(hr) {
		return 0, micHRESULT("IAudioClient3.GetSharedModeEnginePeriod", hr)
	}
	period := max(minimum, uint32(float64(format.samplesPerSec)*0.003))
	if fundamental > 0 {
		period = (period + fundamental - 1) / fundamental * fundamental
	}
	if maximum > 0 {
		period = min(period, maximum)
	}
	if hr := micCOMCall(client3, 20, flags, uintptr(period), uintptr(unsafe.Pointer(format)), 0); micFailed(hr) {
		return 0, micHRESULT("IAudioClient3.InitializeSharedAudioStream", hr)
	}
	return period, nil
}

type micInputOpenResult struct {
	rate int
	name string
	err  error
}

type micWindowsInput struct {
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func openMicInput(deviceID string, exclusive bool, push func([]float32)) (micInputHandle, int, string, error) {
	input := &micWindowsInput{stop: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan micInputOpenResult, 1)
	go input.run(deviceID, exclusive, push, ready)
	result := <-ready
	if result.err != nil {
		<-input.done
		return nil, 0, "", result.err
	}
	return input, result.rate, result.name, nil
}

func (d *micWindowsInput) Close() error {
	d.closeOnce.Do(func() {
		close(d.stop)
		<-d.done
	})
	return nil
}

func (d *micWindowsInput) run(deviceID string, exclusive bool, push func([]float32), ready chan<- micInputOpenResult) {
	defer close(d.done)
	if err := micInitCOM(); err != nil {
		ready <- micInputOpenResult{err: err}
		return
	}
	enumerator, client, capture, event, format, deviceName, err := micOpenCaptureClient(deviceID, exclusive)
	if err != nil {
		ready <- micInputOpenResult{err: err}
		micRelease(enumerator)
		micRelease(client)
		return
	}
	ready <- struct {
		rate int
		name string
		err  error
	}{rate: int(format.samplesPerSec), name: deviceName}
	defer func() {
		if client != 0 {
			micCOMCall(client, 11)
		}
		micRelease(capture)
		micRelease(client)
		micRelease(enumerator)
		if event != 0 {
			micProcCloseHandle.Call(event)
		}
	}()
	buffer := make([]float32, 4096)
	for {
		select {
		case <-d.stop:
			return
		default:
		}
		syscall.WaitForSingleObject(syscall.Handle(event), 100)
		for {
			var packetFrames uint32
			if hr, _, _ := syscall.SyscallN(micMethod(capture, 5), capture, uintptr(unsafe.Pointer(&packetFrames))); micFailed(hr) || packetFrames == 0 {
				break
			}
			var data unsafe.Pointer
			var frames, flags uint32
			var devicePosition, qpcPosition uint64
			if hr, _, _ := syscall.SyscallN(micMethod(capture, 3), capture, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), uintptr(unsafe.Pointer(&devicePosition)), uintptr(unsafe.Pointer(&qpcPosition))); micFailed(hr) {
				break
			}
			if int(frames) > len(buffer) {
				buffer = make([]float32, frames)
			}
			var samples []float32
			if flags&micBufferFlagsSilent != 0 {
				samples = buffer[:frames]
				clear(samples)
			} else {
				samples = micDecodePCM(data, int(frames), &format, buffer)
			}
			if len(samples) != 0 {
				push(samples)
			}
			syscall.SyscallN(micMethod(capture, 4), capture, uintptr(frames))
		}
	}
}

func micOpenCaptureClient(deviceID string, exclusive bool) (enumerator, client, capture, event uintptr, format micWaveFormatExtensible, deviceName string, err error) {
	enumerator, err = micCreateEnumerator()
	if err != nil {
		return
	}
	device, err := micCaptureDevice(enumerator, deviceID)
	if err != nil {
		micRelease(enumerator)
		return
	}
	defer micRelease(device)
	deviceName, _ = micEndpointID(device)
	for _, candidate := range listMicInputDevices() {
		if (deviceID == "" && candidate.Default) || candidate.ID == deviceID {
			deviceName = candidate.Name
			break
		}
	}
	if hr := micCOMCall(device, 3, uintptr(unsafe.Pointer(&micIIDIAudioClient)), micCLSCTXAll, 0, uintptr(unsafe.Pointer(&client))); micFailed(hr) {
		err = micHRESULT("IMMDevice.Activate", hr)
		micRelease(enumerator)
		return
	}
	var mixFormat unsafe.Pointer
	if hr := micCOMCall(client, 8, uintptr(unsafe.Pointer(&mixFormat))); micFailed(hr) {
		err = micHRESULT("IAudioClient.GetMixFormat", hr)
		return
	}
	format = micCopyFormat(mixFormat)
	micProcCoTaskMemFree.Call(uintptr(mixFormat))
	flags := uintptr(micStreamFlagsEventCB | micStreamFlagsNoPersist)
	if exclusive {
		var defaultPeriod, minimumPeriod uint64
		if hr := micCOMCall(client, 9, uintptr(unsafe.Pointer(&defaultPeriod)), uintptr(unsafe.Pointer(&minimumPeriod))); micFailed(hr) {
			err = micHRESULT("IAudioClient.GetDevicePeriod", hr)
			return
		}
		period := max(minimumPeriod, uint64(micWindowsMinimumPeriod100NS))
		for aligned := false; ; {
			hr := micCOMCall(client, 3, micShareModeExclusive, micStreamFlagsEventCB, uintptr(period), uintptr(period), uintptr(unsafe.Pointer(&format)), 0)
			if !micFailed(hr) {
				break
			}
			if uint32(hr) != 0x88890019 || aligned {
				err = fmt.Errorf("%w: %v", errMicExclusiveUnavailable, micHRESULT("IAudioClient.Initialize(exclusive)", hr))
				return
			}
			aligned = true
			var alignedFrames uint32
			if sizeHR := micCOMCall(client, 4, uintptr(unsafe.Pointer(&alignedFrames))); micFailed(sizeHR) {
				err = micHRESULT("IAudioClient.GetBufferSize", sizeHR)
				return
			}
			micRelease(client)
			client = 0
			if activateHR := micCOMCall(device, 3, uintptr(unsafe.Pointer(&micIIDIAudioClient)), micCLSCTXAll, 0, uintptr(unsafe.Pointer(&client))); micFailed(activateHR) {
				err = micHRESULT("IMMDevice.Activate", activateHR)
				return
			}
			rate := uint64(format.samplesPerSec)
			period = (10000000*uint64(alignedFrames) + rate/2) / rate
		}
	} else if _, err = micInitSharedLowLatency(client, &format, flags); err != nil {
		return
	}
	if hr := micCOMCall(client, 14, uintptr(unsafe.Pointer(&micIIDIAudioCaptureClient)), uintptr(unsafe.Pointer(&capture))); micFailed(hr) {
		err = micHRESULT("IAudioClient.GetService(IAudioCaptureClient)", hr)
		return
	}
	ev, _, createErr := micProcCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		err = fmt.Errorf("CreateEvent failed: %v", createErr)
		return
	}
	event = ev
	if hr := micCOMCall(client, 13, event); micFailed(hr) {
		err = micHRESULT("IAudioClient.SetEventHandle", hr)
		return
	}
	if hr := micCOMCall(client, 10); micFailed(hr) {
		err = micHRESULT("IAudioClient.Start", hr)
		return
	}
	return
}

type micWindowsOutput struct {
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func openMicOutput(render func([]float32), exclusive bool) (micOutputHandle, error) {
	output := &micWindowsOutput{stop: make(chan struct{}), done: make(chan struct{})}
	ready := make(chan error, 1)
	go output.run(render, exclusive, ready)
	if err := <-ready; err != nil {
		<-output.done
		return nil, err
	}
	return output, nil
}

func (d *micWindowsOutput) Close() error {
	d.closeOnce.Do(func() {
		close(d.stop)
		<-d.done
	})
	return nil
}

func (d *micWindowsOutput) run(render func([]float32), exclusive bool, ready chan<- error) {
	defer close(d.done)
	if err := micInitCOM(); err != nil {
		ready <- err
		return
	}
	enumerator, client, renderClient, event, frames, period, lowLatency, exclusiveMode, sampleKind, err := micOpenRenderClient(exclusive)
	if err != nil {
		ready <- err
		micRelease(renderClient)
		micRelease(client)
		micRelease(enumerator)
		if event != 0 {
			micProcCloseHandle.Call(event)
		}
		return
	}
	ready <- nil
	defer func() {
		micCOMCall(client, 11)
		micRelease(renderClient)
		micRelease(client)
		micRelease(enumerator)
		if event != 0 {
			micProcCloseHandle.Call(event)
		}
	}()
	target := frames
	if lowLatency {
		target = min(period+period/4, frames)
	}
	buf := make([]float32, 0, frames*2)
	writeBuffer := func(writeFrames uint32) bool {
		if writeFrames == 0 {
			return true
		}
		if cap(buf) < int(writeFrames)*2 {
			buf = make([]float32, 0, writeFrames*2)
		}
		samples := buf[:writeFrames*2]
		clear(samples)
		render(samples)
		var data unsafe.Pointer
		if hr, _, _ := syscall.SyscallN(micMethod(renderClient, 3), renderClient, uintptr(writeFrames), uintptr(unsafe.Pointer(&data))); micFailed(hr) {
			return false
		}
		micWriteRenderSamples(data, samples, sampleKind)
		return !micFailed(micCOMCall(renderClient, 4, uintptr(writeFrames), 0))
	}
	if exclusiveMode {
		if !writeBuffer(frames) {
			return
		}
		if hr := micCOMCall(client, 10); micFailed(hr) {
			return
		}
	}
	primed := false
	for {
		select {
		case <-d.stop:
			return
		default:
		}
		if r, _ := syscall.WaitForSingleObject(syscall.Handle(event), 100); r != 0 {
			continue
		}
		writeFrames := frames
		if !exclusiveMode {
			var padding uint32
			if hr, _, _ := syscall.SyscallN(micMethod(client, 6), client, uintptr(unsafe.Pointer(&padding))); micFailed(hr) {
				return
			}
			if primed && padding == 0 && target < frames {
				target = min(target+period/4, frames)
			}
			if padding > target {
				continue
			}
			writeFrames = target - padding
			if writeFrames == 0 {
				continue
			}
		}
		if !writeBuffer(writeFrames) {
			return
		}
		primed = true
	}
}

func micOpenRenderClient(exclusiveWanted bool) (enumerator, client, renderClient, event uintptr, frames, period uint32, lowLatency, exclusiveMode bool, sampleKind micOutputSample, err error) {
	enumerator, err = micCreateEnumerator()
	if err != nil {
		return
	}
	var device uintptr
	if hr := micCOMCall(enumerator, 4, micERender, micEConsole, uintptr(unsafe.Pointer(&device))); micFailed(hr) {
		err = micHRESULT("GetDefaultAudioEndpoint", hr)
		return
	}
	defer micRelease(device)
	if exclusiveWanted {
		var exclusiveErr error
		client, sampleKind, exclusiveErr = micOpenExclusiveRenderClient(device)
		if exclusiveErr != nil {
			micRelease(client)
			client = 0
			err = exclusiveErr
			return
		}
		renderClient, event, frames, err = micFinishRenderClient(client, false)
		if err == nil {
			period = frames
			lowLatency = true
			exclusiveMode = true
		}
		return
	}
	if hr := micCOMCall(device, 3, uintptr(unsafe.Pointer(&micIIDIAudioClient)), micCLSCTXAll, 0, uintptr(unsafe.Pointer(&client))); micFailed(hr) {
		err = micHRESULT("IMMDevice.Activate", hr)
		return
	}
	format := micWaveFormatExtensible{
		formatTag:      micWaveFormatExtensibleTag,
		channels:       2,
		samplesPerSec:  micMonitorSampleRate,
		avgBytesPerSec: micMonitorSampleRate * 2 * 4,
		blockAlign:     2 * 4,
		bitsPerSample:  32,
		size:           22,
		validBits:      32,
		channelMask:    0x1 | 0x2,
		subFormat:      micKSSubtypeFloat,
	}
	sampleKind = micOutputFloat32
	flags := uintptr(micStreamFlagsEventCB | micStreamFlagsNoPersist)
	period, err = micInitSharedLowLatency(client, &format, flags)
	if err != nil {
		return
	}
	lowLatency = true
	renderClient, event, frames, err = micFinishRenderClient(client, true)
	return
}

func micFinishRenderClient(client uintptr, start bool) (renderClient, event uintptr, frames uint32, err error) {
	if hr := micCOMCall(client, 4, uintptr(unsafe.Pointer(&frames))); micFailed(hr) {
		err = micHRESULT("IAudioClient.GetBufferSize", hr)
		return
	}
	if hr := micCOMCall(client, 14, uintptr(unsafe.Pointer(&micIIDIAudioRenderClient)), uintptr(unsafe.Pointer(&renderClient))); micFailed(hr) {
		err = micHRESULT("IAudioClient.GetService(IAudioRenderClient)", hr)
		return
	}
	ev, _, createErr := micProcCreateEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		err = fmt.Errorf("CreateEvent failed: %v", createErr)
		return
	}
	event = ev
	if hr := micCOMCall(client, 13, event); micFailed(hr) {
		err = micHRESULT("IAudioClient.SetEventHandle", hr)
		return
	}
	if start {
		if hr := micCOMCall(client, 10); micFailed(hr) {
			err = micHRESULT("IAudioClient.Start", hr)
		}
	}
	return
}

func micOpenExclusiveRenderClient(device uintptr) (client uintptr, sampleKind micOutputSample, err error) {
	activate := func() error {
		if hr := micCOMCall(device, 3, uintptr(unsafe.Pointer(&micIIDIAudioClient)), micCLSCTXAll, 0, uintptr(unsafe.Pointer(&client))); micFailed(hr) {
			return micHRESULT("IMMDevice.Activate", hr)
		}
		return nil
	}
	if err = activate(); err != nil {
		return
	}
	format, kind, supported := micSupportedExclusiveRenderFormat(client)
	if !supported {
		micRelease(client)
		client = 0
		err = fmt.Errorf("%w: no usable render format", errMicExclusiveUnavailable)
		return
	}
	var defaultPeriod, minimum uint64
	if hr := micCOMCall(client, 9, uintptr(unsafe.Pointer(&defaultPeriod)), uintptr(unsafe.Pointer(&minimum))); micFailed(hr) {
		err = micHRESULT("IAudioClient.GetDevicePeriod", hr)
		return
	}
	period := max(minimum, uint64(micWindowsMinimumPeriod100NS))
	for aligned := false; ; {
		hr := micCOMCall(client, 3, micShareModeExclusive, micStreamFlagsEventCB, uintptr(period), uintptr(period), uintptr(unsafe.Pointer(&format)), 0)
		if !micFailed(hr) {
			sampleKind = kind
			return
		}
		if uint32(hr) != 0x88890019 || aligned {
			err = fmt.Errorf("%w: %v", errMicExclusiveUnavailable, micHRESULT("IAudioClient.Initialize(exclusive)", hr))
			return
		}
		aligned = true
		var alignedFrames uint32
		if sizeHR := micCOMCall(client, 4, uintptr(unsafe.Pointer(&alignedFrames))); micFailed(sizeHR) {
			err = micHRESULT("IAudioClient.GetBufferSize", sizeHR)
			return
		}
		micRelease(client)
		client = 0
		if err = activate(); err != nil {
			return
		}
		rate := uint64(format.samplesPerSec)
		period = (10000000*uint64(alignedFrames) + rate/2) / rate
	}
}

func micSupportedExclusiveRenderFormat(client uintptr) (micWaveFormatExtensible, micOutputSample, bool) {
	for _, kind := range []micOutputSample{micOutputFloat32, micOutputInt16} {
		format := micExclusiveRenderFormat(kind)
		hr := micCOMCall(client, 7, micShareModeExclusive, uintptr(unsafe.Pointer(&format)), 0)
		if hr == 0 {
			return format, kind, true
		}
	}
	return micWaveFormatExtensible{}, micOutputFloat32, false
}

func micExclusiveRenderFormat(kind micOutputSample) micWaveFormatExtensible {
	bits := uint16(32)
	subFormat := micKSSubtypeFloat
	if kind == micOutputInt16 {
		bits = 16
		subFormat = micKSSubtypePCM
	}
	bytes := bits / 8
	block := bytes * 2
	return micWaveFormatExtensible{
		formatTag:      micWaveFormatExtensibleTag,
		channels:       2,
		samplesPerSec:  micMonitorSampleRate,
		avgBytesPerSec: micMonitorSampleRate * uint32(block),
		blockAlign:     block,
		bitsPerSample:  bits,
		size:           22,
		validBits:      bits,
		channelMask:    0x1 | 0x2,
		subFormat:      subFormat,
	}
}

func micWriteRenderSamples(data unsafe.Pointer, samples []float32, kind micOutputSample) {
	if kind == micOutputInt16 {
		out := unsafe.Slice((*int16)(data), len(samples))
		for i, sample := range samples {
			out[i] = int16(max(-1, min(1, sample)) * 32767)
		}
		return
	}
	copy(unsafe.Slice((*float32)(data), len(samples)), samples)
}

func micCaptureSupported() bool { return true }
