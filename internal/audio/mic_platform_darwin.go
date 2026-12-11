//go:build darwin

package audio

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/thedavidweng/openkara/internal/model"
)

const cfStringEncodingUTF8 = 0x08000100

var (
	micAudioToolboxOnce sync.Once
	micAudioToolbox     uintptr

	micAUComponentFindNext    func(component uintptr, desc *audioComponentDescription) uintptr
	micAUComponentInstanceNew func(component uintptr, out *uintptr) int32
	micAUComponentDispose     func(unit uintptr) int32
	micAUSetProperty          func(unit uintptr, property, scope, element uint32, data unsafe.Pointer, size uint32) int32
	micAUInitialize           func(unit uintptr) int32
	micAUUninitialize         func(unit uintptr) int32
	micAURender               func(unit uintptr, flags, timestamp unsafe.Pointer, bus, frames uint32, data unsafe.Pointer) int32
	micAUOutputUnitStart      func(unit uintptr) int32
	micAUOutputUnitStop       func(unit uintptr) int32

	micCoreAudioOnce sync.Once
	micCoreAudio     uintptr
	micCAGetSize     func(objectID uint32, address *micCAAddress, qualifierSize uint32, qualifier unsafe.Pointer, size *uint32) int32
	micCAGetData     func(objectID uint32, address *micCAAddress, qualifierSize uint32, qualifier unsafe.Pointer, size *uint32, data unsafe.Pointer) int32
	micCASetData     func(objectID uint32, address *micCAAddress, qualifierSize uint32, qualifier unsafe.Pointer, size uint32, data unsafe.Pointer) int32

	micCoreFoundationOnce sync.Once
	micCoreFoundation     uintptr
	micCFStringGetCString func(str uintptr, buffer *byte, size int64, encoding uint32) bool
	micCFRelease          func(cf uintptr)
)

type audioStreamBasicDescription struct {
	sampleRate       float64
	formatID         uint32
	formatFlags      uint32
	bytesPerPacket   uint32
	framesPerPacket  uint32
	bytesPerFrame    uint32
	channelsPerFrame uint32
	bitsPerChannel   uint32
	reserved         uint32
}

type micCAAddress struct {
	selector uint32
	scope    uint32
	element  uint32
}

type audioComponentDescription struct {
	componentType         uint32
	componentSubType      uint32
	componentManufacturer uint32
	componentFlags        uint32
	componentFlagsMask    uint32
}

type micAURenderCallbackStruct struct {
	callback uintptr
	userData unsafe.Pointer
}

type micAudioBuffer struct {
	channels uint32
	byteSize uint32
	data     unsafe.Pointer
}

type micAudioBufferList struct {
	count  uint32
	buffer micAudioBuffer
}

func micFourCC(s string) uint32 {
	return uint32(s[0])<<24 | uint32(s[1])<<16 | uint32(s[2])<<8 | uint32(s[3])
}

func loadMicAudioToolbox() (uintptr, error) {
	var err error
	micAudioToolboxOnce.Do(func() {
		micAudioToolbox, err = purego.Dlopen("/System/Library/Frameworks/AudioToolbox.framework/AudioToolbox", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&micAUComponentFindNext, micAudioToolbox, "AudioComponentFindNext")
		purego.RegisterLibFunc(&micAUComponentInstanceNew, micAudioToolbox, "AudioComponentInstanceNew")
		purego.RegisterLibFunc(&micAUComponentDispose, micAudioToolbox, "AudioComponentInstanceDispose")
		purego.RegisterLibFunc(&micAUSetProperty, micAudioToolbox, "AudioUnitSetProperty")
		purego.RegisterLibFunc(&micAUInitialize, micAudioToolbox, "AudioUnitInitialize")
		purego.RegisterLibFunc(&micAUUninitialize, micAudioToolbox, "AudioUnitUninitialize")
		purego.RegisterLibFunc(&micAURender, micAudioToolbox, "AudioUnitRender")
		purego.RegisterLibFunc(&micAUOutputUnitStart, micAudioToolbox, "AudioOutputUnitStart")
		purego.RegisterLibFunc(&micAUOutputUnitStop, micAudioToolbox, "AudioOutputUnitStop")
	})
	return micAudioToolbox, err
}

func loadMicCoreAudio() error {
	var err error
	micCoreAudioOnce.Do(func() {
		micCoreAudio, err = purego.Dlopen("/System/Library/Frameworks/CoreAudio.framework/CoreAudio", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&micCAGetSize, micCoreAudio, "AudioObjectGetPropertyDataSize")
		purego.RegisterLibFunc(&micCAGetData, micCoreAudio, "AudioObjectGetPropertyData")
		purego.RegisterLibFunc(&micCASetData, micCoreAudio, "AudioObjectSetPropertyData")
	})
	return err
}

func loadMicCoreFoundation() error {
	var err error
	micCoreFoundationOnce.Do(func() {
		micCoreFoundation, err = purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		purego.RegisterLibFunc(&micCFStringGetCString, micCoreFoundation, "CFStringGetCString")
		purego.RegisterLibFunc(&micCFRelease, micCoreFoundation, "CFRelease")
	})
	return err
}

func micCaptureSupported() bool {
	_, err := loadMicAudioToolbox()
	return err == nil
}

func micCAStringProperty(device uint32, selector uint32) string {
	if loadMicCoreAudio() != nil || loadMicCoreFoundation() != nil {
		return ""
	}
	address := micCAAddress{selector: selector, scope: micFourCC("glob")}
	var cf uintptr
	size := uint32(unsafe.Sizeof(cf))
	if micCAGetData(device, &address, 0, nil, &size, unsafe.Pointer(&cf)) != 0 || cf == 0 {
		return ""
	}
	defer micCFRelease(cf)
	buffer := make([]byte, 512)
	if !micCFStringGetCString(cf, &buffer[0], int64(len(buffer)), cfStringEncodingUTF8) {
		return ""
	}
	if end := bytes.IndexByte(buffer, 0); end >= 0 {
		buffer = buffer[:end]
	}
	return string(buffer)
}

type micInputDeviceInfo struct {
	object    uint32
	uid       string
	name      string
	isDefault bool
}

func micInputDeviceInfos() []micInputDeviceInfo {
	if loadMicCoreAudio() != nil {
		return nil
	}
	global := micFourCC("glob")
	devicesAddress := micCAAddress{selector: micFourCC("dev#"), scope: global}
	var size uint32
	if micCAGetSize(1, &devicesAddress, 0, nil, &size) != 0 || size < 4 {
		return nil
	}
	ids := make([]uint32, int(size)/4)
	dataSize := size
	if micCAGetData(1, &devicesAddress, 0, nil, &dataSize, unsafe.Pointer(&ids[0])) != 0 {
		return nil
	}

	defaultInput := uint32(0)
	defaultAddress := micCAAddress{selector: micFourCC("dIn "), scope: global}
	defaultSize := uint32(4)
	_ = micCAGetData(1, &defaultAddress, 0, nil, &defaultSize, unsafe.Pointer(&defaultInput))

	devices := make([]micInputDeviceInfo, 0, len(ids))
	for _, id := range ids {
		streamsAddress := micCAAddress{selector: micFourCC("stm#"), scope: micFourCC("inpt")}
		var streamBytes uint32
		if micCAGetSize(id, &streamsAddress, 0, nil, &streamBytes) != 0 || streamBytes == 0 {
			continue
		}
		uid := micCAStringProperty(id, micFourCC("uid "))
		name := micCAStringProperty(id, micFourCC("lnam"))
		if uid == "" || name == "" {
			continue
		}
		devices = append(devices, micInputDeviceInfo{object: id, uid: uid, name: name, isDefault: id == defaultInput})
	}
	return devices
}

func listMicInputDevices() []model.MicrophoneDevice {
	infos := micInputDeviceInfos()
	devices := make([]model.MicrophoneDevice, 0, len(infos))
	for _, info := range infos {
		devices = append(devices, model.MicrophoneDevice{ID: info.uid, Name: info.name, Default: info.isDefault})
	}
	return devices
}

func micInputObject(deviceID string) (uint32, string, bool) {
	defaultDevice := uint32(0)
	defaultName := ""
	for _, device := range micInputDeviceInfos() {
		if device.isDefault {
			defaultDevice, defaultName = device.object, device.name
		}
		if deviceID != "" && device.uid == deviceID {
			return device.object, device.name, true
		}
	}
	if deviceID == "" && defaultDevice != 0 {
		return defaultDevice, defaultName, true
	}
	return 0, "", false
}

const (
	micAUScopeInput                     = 1
	micAUScopeOutput                    = 2
	micAUScopeGlobal                    = 0
	micAUPropertyStreamFormat           = 8
	micAUPropertySetRenderCallback      = 23
	micAUOutputPropertyCurrentDevice    = 2000
	micAUOutputPropertyEnableIO         = 2003
	micAUOutputPropertySetInputCallback = 2005
	micAUInputElement                   = 1
	micAUOutputElement                  = 0
	micAUPreferredFrames                = 256
)

type micDarwinAUInput struct {
	unit       uintptr
	push       func([]float32)
	samples    []float32
	bufferList micAudioBufferList
	closed     atomic.Bool
	device     uint32
	oldFrames  uint32
	restore    bool
}

func openMicInput(deviceID string, _ bool, push func([]float32)) (micInputHandle, int, string, error) {
	if _, err := loadMicAudioToolbox(); err != nil {
		return nil, 0, "", err
	}
	object, name, ok := micInputObject(deviceID)
	if !ok {
		return nil, 0, "", errors.New("microphone device is unavailable")
	}
	desc := audioComponentDescription{
		componentType:         micFourCC("auou"),
		componentSubType:      micFourCC("ahal"),
		componentManufacturer: micFourCC("appl"),
	}
	component := micAUComponentFindNext(0, &desc)
	if component == 0 {
		return nil, 0, "", errors.New("AUHAL audio unit is unavailable")
	}
	input := &micDarwinAUInput{push: push, device: object, samples: make([]float32, micAUPreferredFrames*2)}
	if status := micAUComponentInstanceNew(component, &input.unit); status != 0 {
		return nil, 0, "", fmt.Errorf("AudioComponentInstanceNew failed: %d", status)
	}
	fail := func(err error) (micInputHandle, int, string, error) {
		input.close()
		return nil, 0, "", err
	}
	set := func(property, scope, element uint32, data unsafe.Pointer, size uint32) error {
		if status := micAUSetProperty(input.unit, property, scope, element, data, size); status != 0 {
			return fmt.Errorf("AudioUnitSetProperty(%d) failed: %d", property, status)
		}
		return nil
	}
	enable := uint32(1)
	if err := set(micAUOutputPropertyEnableIO, micAUScopeInput, micAUInputElement, unsafe.Pointer(&enable), 4); err != nil {
		return fail(err)
	}
	disable := uint32(0)
	if err := set(micAUOutputPropertyEnableIO, micAUScopeOutput, micAUOutputElement, unsafe.Pointer(&disable), 4); err != nil {
		return fail(err)
	}
	if err := set(micAUOutputPropertyCurrentDevice, micAUScopeGlobal, 0, unsafe.Pointer(&object), 4); err != nil {
		return fail(err)
	}
	input.oldFrames, input.restore = micSetBufferFrames(object, micFourCC("inpt"), micAUPreferredFrames)
	format := audioStreamBasicDescription{
		sampleRate:       micMonitorSampleRate,
		formatID:         micFourCC("lpcm"),
		formatFlags:      1 | 8, // float32, packed
		bytesPerPacket:   4,
		framesPerPacket:  1,
		bytesPerFrame:    4,
		channelsPerFrame: 1,
		bitsPerChannel:   32,
	}
	if err := set(micAUPropertyStreamFormat, micAUScopeOutput, micAUInputElement, unsafe.Pointer(&format), uint32(unsafe.Sizeof(format))); err != nil {
		return fail(err)
	}
	callback := purego.NewCallback(func(userData unsafe.Pointer, flags *uint32, timestamp unsafe.Pointer, busNumber, frames uint32, ioData unsafe.Pointer) int32 {
		if input.closed.Load() || frames == 0 {
			return 0
		}
		if frames > uint32(cap(input.samples)) {
			input.samples = make([]float32, frames)
		}
		samples := input.samples[:frames]
		input.bufferList.count = 1
		input.bufferList.buffer.channels = 1
		input.bufferList.buffer.byteSize = frames * 4
		input.bufferList.buffer.data = unsafe.Pointer(&samples[0])
		if status := micAURender(input.unit, unsafe.Pointer(flags), timestamp, micAUInputElement, frames, unsafe.Pointer(&input.bufferList)); status != 0 {
			return status
		}
		input.push(samples)
		return 0
	})
	callbackStruct := micAURenderCallbackStruct{callback: callback}
	if err := set(micAUOutputPropertySetInputCallback, micAUScopeGlobal, 0, unsafe.Pointer(&callbackStruct), uint32(unsafe.Sizeof(callbackStruct))); err != nil {
		return fail(err)
	}
	if status := micAUInitialize(input.unit); status != 0 {
		return fail(fmt.Errorf("AudioUnitInitialize failed: %d", status))
	}
	if status := micAUOutputUnitStart(input.unit); status != 0 {
		return fail(fmt.Errorf("AudioOutputUnitStart failed: %d", status))
	}
	return input, micMonitorSampleRate, name, nil
}

func (d *micDarwinAUInput) Close() error {
	d.close()
	return nil
}

func (d *micDarwinAUInput) close() {
	if d.closed.Swap(true) {
		return
	}
	if d.unit != 0 {
		micAUOutputUnitStop(d.unit)
		micAUUninitialize(d.unit)
		micAUComponentDispose(d.unit)
		d.unit = 0
	}
	if d.restore {
		address := micCAAddress{selector: micFourCC("fsiz"), scope: micFourCC("inpt")}
		micCASetData(d.device, &address, 0, nil, 4, unsafe.Pointer(&d.oldFrames))
		d.restore = false
	}
}

type micDarwinAUOutput struct {
	unit      uintptr
	render    func([]float32)
	closed    atomic.Bool
	device    uint32
	oldFrames uint32
	restore   bool
}

func openMicOutput(render func([]float32), _ bool) (micOutputHandle, error) {
	if _, err := loadMicAudioToolbox(); err != nil {
		return nil, err
	}
	desc := audioComponentDescription{
		componentType:         micFourCC("auou"),
		componentSubType:      micFourCC("ahal"),
		componentManufacturer: micFourCC("appl"),
	}
	component := micAUComponentFindNext(0, &desc)
	if component == 0 {
		return nil, errors.New("HAL output audio unit is unavailable")
	}
	output := &micDarwinAUOutput{render: render, device: micDefaultOutputObject()}
	if status := micAUComponentInstanceNew(component, &output.unit); status != 0 {
		return nil, fmt.Errorf("AudioComponentInstanceNew failed: %d", status)
	}
	fail := func(err error) (micOutputHandle, error) {
		output.close()
		return nil, err
	}
	set := func(property, scope, element uint32, data unsafe.Pointer, size uint32) error {
		if status := micAUSetProperty(output.unit, property, scope, element, data, size); status != 0 {
			return fmt.Errorf("AudioUnitSetProperty(%d) failed: %d", property, status)
		}
		return nil
	}
	disable := uint32(0)
	if err := set(micAUOutputPropertyEnableIO, micAUScopeInput, micAUInputElement, unsafe.Pointer(&disable), 4); err != nil {
		return fail(err)
	}
	enable := uint32(1)
	if err := set(micAUOutputPropertyEnableIO, micAUScopeOutput, micAUOutputElement, unsafe.Pointer(&enable), 4); err != nil {
		return fail(err)
	}
	output.oldFrames, output.restore = micSetBufferFrames(output.device, micFourCC("outp"), micAUPreferredFrames)
	format := audioStreamBasicDescription{
		sampleRate:       micMonitorSampleRate,
		formatID:         micFourCC("lpcm"),
		formatFlags:      1 | 8, // float32, packed
		bytesPerPacket:   8,
		framesPerPacket:  1,
		bytesPerFrame:    8,
		channelsPerFrame: 2,
		bitsPerChannel:   32,
	}
	if err := set(micAUPropertyStreamFormat, micAUScopeInput, micAUOutputElement, unsafe.Pointer(&format), uint32(unsafe.Sizeof(format))); err != nil {
		return fail(err)
	}
	callback := purego.NewCallback(func(userData unsafe.Pointer, flags *uint32, timestamp unsafe.Pointer, busNumber, frames uint32, ioData unsafe.Pointer) int32 {
		if output.closed.Load() || frames == 0 || ioData == nil {
			return 0
		}
		list := (*micAudioBufferList)(ioData)
		if list.count < 1 || list.buffer.data == nil {
			return 0
		}
		channels := int(list.buffer.channels)
		if channels < 1 {
			return 0
		}
		samples := unsafe.Slice((*float32)(list.buffer.data), int(frames)*channels)
		clear(samples)
		output.render(samples)
		return 0
	})
	callbackStruct := micAURenderCallbackStruct{callback: callback}
	if err := set(micAUPropertySetRenderCallback, micAUScopeGlobal, 0, unsafe.Pointer(&callbackStruct), uint32(unsafe.Sizeof(callbackStruct))); err != nil {
		return fail(err)
	}
	if status := micAUInitialize(output.unit); status != 0 {
		return fail(fmt.Errorf("AudioUnitInitialize failed: %d", status))
	}
	if status := micAUOutputUnitStart(output.unit); status != 0 {
		return fail(fmt.Errorf("AudioOutputUnitStart failed: %d", status))
	}
	return output, nil
}

func micDefaultOutputObject() uint32 {
	if loadMicCoreAudio() != nil {
		return 0
	}
	output := uint32(0)
	address := micCAAddress{selector: micFourCC("dOut"), scope: micFourCC("glob")}
	size := uint32(4)
	if micCAGetData(1, &address, 0, nil, &size, unsafe.Pointer(&output)) != 0 {
		return 0
	}
	return output
}

func micSetBufferFrames(object, scope, frames uint32) (uint32, bool) {
	if loadMicCoreAudio() != nil || object == 0 {
		return 0, false
	}
	address := micCAAddress{selector: micFourCC("fsiz"), scope: scope}
	old := uint32(0)
	size := uint32(4)
	if micCAGetData(object, &address, 0, nil, &size, unsafe.Pointer(&old)) != 0 || old == frames {
		return 0, false
	}
	if micCASetData(object, &address, 0, nil, 4, unsafe.Pointer(&frames)) != 0 {
		return 0, false
	}
	return old, true
}

func (d *micDarwinAUOutput) Close() error {
	d.close()
	return nil
}

func (d *micDarwinAUOutput) close() {
	if d.closed.Swap(true) {
		return
	}
	if d.unit != 0 {
		micAUOutputUnitStop(d.unit)
		micAUUninitialize(d.unit)
		micAUComponentDispose(d.unit)
		d.unit = 0
	}
	if d.restore {
		address := micCAAddress{selector: micFourCC("fsiz"), scope: micFourCC("outp")}
		micCASetData(d.device, &address, 0, nil, 4, unsafe.Pointer(&d.oldFrames))
		d.restore = false
	}
}
