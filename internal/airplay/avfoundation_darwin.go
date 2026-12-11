package airplay

import (
	"fmt"
	"runtime"
	"structs"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type cmTime struct {
	_         structs.HostLayout
	Value     int64
	Timescale int32
	Flags     uint32
	Epoch     int64
}

type audioStreamFormat struct {
	_                                        structs.HostLayout
	SampleRate                               float64
	FormatID, FormatFlags, BytesPerPacket    uint32
	FramesPerPacket, BytesPerFrame, Channels uint32
	BitsPerChannel, Reserved                 uint32
}

type nativeRect struct {
	_          structs.HostLayout
	X, Y, W, H float64
}

const (
	cmTimeValid         = 1
	pixelFormatBGRA     = 0x42475241
	formatLinearPCM     = 0x6c70636d
	formatMPEG4AAC      = 0x61616320
	formatFloatPacked   = 1 | 8
	writerStatusFailed  = 3
	writerStatusCancel  = 4
	playlistWindow      = 8
	segmentIntervalSecs = 1
)

var avf = struct {
	once sync.Once
	err  error

	msgAppendPixel func(obj objc.ID, sel objc.SEL, pb uintptr, at cmTime) bool
	msgSetTime     func(obj objc.ID, sel objc.SEL, at cmTime)
	msgInitRect    func(obj objc.ID, sel objc.SEL, frame nativeRect) objc.ID
	msgSetRect     func(obj objc.ID, sel objc.SEL, frame nativeRect)

	poolPush func() uintptr
	poolPop  func(pool uintptr)

	cvPoolCreatePixelBuffer func(alloc, pool uintptr, out *uintptr) int32
	cvPixelBufferRelease    func(pb uintptr)
	cvLock                  func(pb uintptr, flags uint64) int32
	cvUnlock                func(pb uintptr, flags uint64) int32
	cvBase                  func(pb uintptr) unsafe.Pointer
	cvStride                func(pb uintptr) uint

	cmAudioFormatCreate func(alloc uintptr, asbd *audioStreamFormat, layoutSize uint, layout uintptr, cookieSize uint, cookie uintptr, extensions uintptr, out *uintptr) int32
	cmBlockCreate       func(alloc, memoryBlock uintptr, length uint, blockAllocator, customBlockSource uintptr, offset, dataLength uint, flags uint32, out *uintptr) int32
	cmBlockReplace      func(src unsafe.Pointer, block uintptr, offset, length uint) int32
	cmAudioSampleCreate func(alloc, data, format uintptr, frames int, pts cmTime, descriptions uintptr, out *uintptr) int32
	cfRelease           func(obj uintptr)
	cfRetain            func(obj uintptr) uintptr

	keys map[string]uintptr
}{keys: map[string]uintptr{}}

func loadAVFoundation() error {
	avf.once.Do(func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				avf.err = fmt.Errorf("airplay: load AVFoundation: %v", recovered)
			}
		}()
		open := func(path string) uintptr {
			handle, err := purego.Dlopen(path, purego.RTLD_GLOBAL|purego.RTLD_NOW)
			if err != nil {
				panic(err)
			}
			return handle
		}
		objcLib := open("/usr/lib/libobjc.A.dylib")
		open("/System/Library/Frameworks/Foundation.framework/Foundation")
		open("/System/Library/Frameworks/UniformTypeIdentifiers.framework/UniformTypeIdentifiers")
		av := open("/System/Library/Frameworks/AVFoundation.framework/AVFoundation")
		open("/System/Library/Frameworks/AVKit.framework/AVKit")
		cv := open("/System/Library/Frameworks/CoreVideo.framework/CoreVideo")
		cm := open("/System/Library/Frameworks/CoreMedia.framework/CoreMedia")
		cf := open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")

		msgSend, err := purego.Dlsym(objcLib, "objc_msgSend")
		if err != nil {
			panic(err)
		}
		purego.RegisterFunc(&avf.msgAppendPixel, msgSend)
		purego.RegisterFunc(&avf.msgSetTime, msgSend)
		purego.RegisterFunc(&avf.msgInitRect, msgSend)
		purego.RegisterFunc(&avf.msgSetRect, msgSend)
		purego.RegisterLibFunc(&avf.poolPush, objcLib, "objc_autoreleasePoolPush")
		purego.RegisterLibFunc(&avf.poolPop, objcLib, "objc_autoreleasePoolPop")
		purego.RegisterLibFunc(&avf.cvPoolCreatePixelBuffer, cv, "CVPixelBufferPoolCreatePixelBuffer")
		purego.RegisterLibFunc(&avf.cvPixelBufferRelease, cv, "CVPixelBufferRelease")
		purego.RegisterLibFunc(&avf.cvLock, cv, "CVPixelBufferLockBaseAddress")
		purego.RegisterLibFunc(&avf.cvUnlock, cv, "CVPixelBufferUnlockBaseAddress")
		purego.RegisterLibFunc(&avf.cvBase, cv, "CVPixelBufferGetBaseAddress")
		purego.RegisterLibFunc(&avf.cvStride, cv, "CVPixelBufferGetBytesPerRow")
		purego.RegisterLibFunc(&avf.cmAudioFormatCreate, cm, "CMAudioFormatDescriptionCreate")
		purego.RegisterLibFunc(&avf.cmBlockCreate, cm, "CMBlockBufferCreateWithMemoryBlock")
		purego.RegisterLibFunc(&avf.cmBlockReplace, cm, "CMBlockBufferReplaceDataBytes")
		purego.RegisterLibFunc(&avf.cmAudioSampleCreate, cm, "CMAudioSampleBufferCreateReadyWithPacketDescriptions")
		purego.RegisterLibFunc(&avf.cfRelease, cf, "CFRelease")
		purego.RegisterLibFunc(&avf.cfRetain, cf, "CFRetain")

		for lib, names := range map[uintptr][]string{
			av: {
				"AVFileTypeMPEG4", "AVFileTypeProfileMPEG4AppleHLS", "AVMediaTypeVideo", "AVMediaTypeAudio",
				"AVVideoCodecKey", "AVVideoCodecTypeH264", "AVVideoWidthKey", "AVVideoHeightKey",
				"AVVideoCompressionPropertiesKey", "AVVideoAverageBitRateKey", "AVVideoExpectedSourceFrameRateKey",
				"AVVideoMaxKeyFrameIntervalKey", "AVVideoProfileLevelKey", "AVVideoProfileLevelH264Main31",
				"AVFormatIDKey", "AVSampleRateKey", "AVNumberOfChannelsKey", "AVEncoderBitRateKey",
			},
			cv: {
				"kCVPixelBufferPixelFormatTypeKey", "kCVPixelBufferWidthKey", "kCVPixelBufferHeightKey",
				"kCVPixelBufferCGImageCompatibilityKey", "kCVPixelBufferCGBitmapContextCompatibilityKey",
			},
		} {
			for _, name := range names {
				symbol, err := purego.Dlsym(lib, name)
				if err != nil || symbol == 0 {
					panic("missing " + name)
				}
				avf.keys[name] = *(*uintptr)(nativePointer(symbol))
			}
		}
		if objc.GetClass("AVAssetWriter") == 0 || objc.GetClass("AVRoutePickerView") == 0 {
			panic("missing AVAssetWriter or AVRoutePickerView")
		}
	})
	return avf.err
}

var avfSelectors sync.Map

func selector(name string) objc.SEL {
	if cached, ok := avfSelectors.Load(name); ok {
		return cached.(objc.SEL)
	}
	registered := objc.RegisterName(name)
	avfSelectors.Store(name, registered)
	return registered
}

func avSend(obj objc.ID, name string, args ...any) objc.ID { return obj.Send(selector(name), args...) }
func avClass(name string) objc.ID                          { return objc.ID(objc.GetClass(name)) }
func avKey(name string) objc.ID                            { return objc.ID(avf.keys[name]) }
func nsString(s string) objc.ID                            { return avSend(avClass("NSString"), "stringWithUTF8String:", s) }
func nsInt(n int64) objc.ID                                { return avSend(avClass("NSNumber"), "numberWithLongLong:", n) }
func nsBool(v bool) objc.ID                                { return avSend(avClass("NSNumber"), "numberWithBool:", v) }

func nsDict(kv ...objc.ID) objc.ID {
	count := len(kv) / 2
	keys, values := make([]objc.ID, count), make([]objc.ID, count)
	for i := range count {
		keys[i], values[i] = kv[2*i], kv[2*i+1]
	}
	return avSend(avClass("NSDictionary"), "dictionaryWithObjects:forKeys:count:", unsafe.Pointer(&values[0]), unsafe.Pointer(&keys[0]), uint(count))
}

func nativePointer(address uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&address))
}

func goString(str objc.ID) string {
	if str == 0 {
		return ""
	}
	pointer := uintptr(avSend(str, "UTF8String"))
	if pointer == 0 {
		return ""
	}
	length := 0
	for *(*byte)(nativePointer(pointer + uintptr(length))) != 0 {
		length++
	}
	return string(unsafe.Slice((*byte)(nativePointer(pointer)), length))
}

func pooled(fn func() error) error {
	if avf.poolPush == nil {
		return fn()
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := avf.poolPush()
	defer avf.poolPop(pool)
	return fn()
}

func releaseObject(obj *objc.ID) {
	if *obj != 0 {
		avSend(*obj, "release")
		*obj = 0
	}
}
