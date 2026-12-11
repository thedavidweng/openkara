package airplay

import (
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

const segmentTypeInitialization = 1

type hlsSegment struct {
	sequence int
	duration float64
	filename string
}

type hlsWriter struct {
	writer, videoInput, audioInput, adaptor, delegate objc.ID
	pool, audioFormat                                 uintptr
	root, playlistURL                                 string
	generation                                        uint64
	videoFrames, audioFrames                          int64
	wroteVideo, wroteAudio                            atomic.Bool
	closed                                            atomic.Bool
	onReady                                           func()

	mu           sync.Mutex
	initialized  bool
	segments     []hlsSegment
	nextSequence int
}

var segmentDelegate = struct {
	once  sync.Once
	class objc.Class
	err   error
}{}

var segmentWriters sync.Map // map[uintptr]*hlsWriter, keyed by the delegate object

func registerSegmentDelegate() (objc.Class, error) {
	segmentDelegate.once.Do(func() {
		protocol := objc.GetProtocol("AVAssetWriterDelegate")
		protocols := []*objc.Protocol{}
		if protocol != nil {
			protocols = append(protocols, protocol)
		}
		segmentDelegate.class, segmentDelegate.err = objc.RegisterClass(
			"OpenKaraAirPlaySegmentDelegate",
			objc.GetClass("NSObject"),
			protocols,
			nil,
			[]objc.MethodDef{{
				Cmd: selector("assetWriter:didOutputSegmentData:segmentType:segmentReport:"),
				Fn:  outputSegmentCallback,
			}},
		)
	})
	return segmentDelegate.class, segmentDelegate.err
}

func outputSegmentCallback(self objc.ID, _ objc.SEL, _ objc.ID, data objc.ID, segmentType int, report objc.ID) {
	value, ok := segmentWriters.Load(uintptr(self))
	if !ok {
		return
	}
	writer := value.(*hlsWriter)
	writer.outputSegment(segmentType, copyNSData(data), segmentDuration(report))
}

func copyNSData(data objc.ID) []byte {
	if data == 0 {
		return nil
	}
	length := int(objc.Send[uint](data, selector("length")))
	if length == 0 {
		return nil
	}
	pointer := uintptr(avSend(data, "bytes"))
	if pointer == 0 {
		return nil
	}
	return append([]byte(nil), unsafe.Slice((*byte)(nativePointer(pointer)), length)...)
}

func segmentDuration(report objc.ID) float64 {
	duration := float64(segmentIntervalSecs)
	if report == 0 {
		return duration
	}
	reports := avSend(report, "trackReports")
	if reports == 0 {
		return duration
	}
	count := objc.Send[uint](reports, selector("count"))
	for i := uint(0); i < count; i++ {
		track := avSend(reports, "objectAtIndex:", i)
		at := objc.Send[cmTime](track, selector("duration"))
		if at.Flags&cmTimeValid == 0 || at.Timescale <= 0 {
			continue
		}
		seconds := float64(at.Value) / float64(at.Timescale)
		if seconds > duration && seconds < 10 {
			duration = seconds
		}
	}
	return duration
}

func newHLSWriter(root, playlistURL string, generation uint64, onReady func()) (writerOut *hlsWriter, err error) {
	if err := loadAVFoundation(); err != nil {
		return nil, err
	}
	writer := &hlsWriter{root: root, playlistURL: playlistURL, generation: generation, onReady: onReady}
	defer func() {
		if err != nil {
			writer.close()
		}
	}()
	err = pooled(func() error {
		delegateClass, err := registerSegmentDelegate()
		if err != nil {
			return err
		}
		writer.delegate = avSend(avSend(objc.ID(delegateClass), "alloc"), "init")
		if writer.delegate == 0 {
			return fmt.Errorf("airplay: cannot create segment delegate")
		}
		contentType := avSend(avClass("UTType"), "typeWithIdentifier:", avKey("AVFileTypeMPEG4"))
		writer.writer = avSend(avSend(avClass("AVAssetWriter"), "alloc"), "initWithContentType:", contentType)
		if writer.writer == 0 {
			return fmt.Errorf("airplay: cannot create AVAssetWriter")
		}
		avSend(writer.writer, "setDelegate:", writer.delegate)
		avSend(writer.writer, "setShouldOptimizeForNetworkUse:", true)
		avf.msgSetTime(writer.writer, selector("setPreferredOutputSegmentInterval:"), cmTime{Value: segmentIntervalSecs, Timescale: 1, Flags: cmTimeValid})
		avf.msgSetTime(writer.writer, selector("setInitialSegmentStartTime:"), cmTime{Timescale: 1, Flags: cmTimeValid})
		avSend(writer.writer, "setOutputFileTypeProfile:", avKey("AVFileTypeProfileMPEG4AppleHLS"))

		compression := nsDict(
			avKey("AVVideoAverageBitRateKey"), nsInt(4*1024*1024),
			avKey("AVVideoExpectedSourceFrameRateKey"), nsInt(VideoFPS),
			avKey("AVVideoMaxKeyFrameIntervalKey"), nsInt(VideoFPS*segmentIntervalSecs),
			avKey("AVVideoProfileLevelKey"), avKey("AVVideoProfileLevelH264Main31"),
		)
		videoSettings := nsDict(
			avKey("AVVideoCodecKey"), avKey("AVVideoCodecTypeH264"),
			avKey("AVVideoWidthKey"), nsInt(VideoWidth),
			avKey("AVVideoHeightKey"), nsInt(VideoHeight),
			avKey("AVVideoCompressionPropertiesKey"), compression,
		)
		writer.videoInput = avSend(avClass("AVAssetWriterInput"), "assetWriterInputWithMediaType:outputSettings:", avKey("AVMediaTypeVideo"), videoSettings)
		if writer.videoInput == 0 {
			return fmt.Errorf("airplay: cannot create video input")
		}
		avSend(writer.videoInput, "retain")
		avSend(writer.videoInput, "setExpectsMediaDataInRealTime:", true)
		pixelAttributes := nsDict(
			avKey("kCVPixelBufferPixelFormatTypeKey"), nsInt(pixelFormatBGRA),
			avKey("kCVPixelBufferWidthKey"), nsInt(VideoWidth),
			avKey("kCVPixelBufferHeightKey"), nsInt(VideoHeight),
			avKey("kCVPixelBufferCGImageCompatibilityKey"), nsBool(true),
			avKey("kCVPixelBufferCGBitmapContextCompatibilityKey"), nsBool(true),
		)
		writer.adaptor = avSend(avClass("AVAssetWriterInputPixelBufferAdaptor"), "assetWriterInputPixelBufferAdaptorWithAssetWriterInput:sourcePixelBufferAttributes:", writer.videoInput, pixelAttributes)
		if writer.adaptor == 0 {
			return fmt.Errorf("airplay: cannot create pixel buffer adaptor")
		}
		avSend(writer.adaptor, "retain")
		if !objc.Send[bool](writer.writer, selector("canAddInput:"), writer.videoInput) {
			return fmt.Errorf("airplay: writer refuses the video input")
		}
		avSend(writer.writer, "addInput:", writer.videoInput)

		audioSettings := nsDict(
			avKey("AVFormatIDKey"), nsInt(formatMPEG4AAC),
			avKey("AVSampleRateKey"), nsInt(outputSampleRate),
			avKey("AVNumberOfChannelsKey"), nsInt(2),
			avKey("AVEncoderBitRateKey"), nsInt(192000),
		)
		writer.audioInput = avSend(avClass("AVAssetWriterInput"), "assetWriterInputWithMediaType:outputSettings:", avKey("AVMediaTypeAudio"), audioSettings)
		if writer.audioInput == 0 {
			return fmt.Errorf("airplay: cannot create audio input")
		}
		avSend(writer.audioInput, "retain")
		avSend(writer.audioInput, "setExpectsMediaDataInRealTime:", true)
		if !objc.Send[bool](writer.writer, selector("canAddInput:"), writer.audioInput) {
			return fmt.Errorf("airplay: writer refuses the audio input")
		}
		avSend(writer.writer, "addInput:", writer.audioInput)

		format := audioStreamFormat{
			SampleRate: outputSampleRate, FormatID: formatLinearPCM, FormatFlags: formatFloatPacked,
			BytesPerPacket: 8, FramesPerPacket: 1, BytesPerFrame: 8, Channels: 2, BitsPerChannel: 32,
		}
		if status := avf.cmAudioFormatCreate(0, &format, 0, 0, 0, 0, 0, &writer.audioFormat); status != 0 || writer.audioFormat == 0 {
			return fmt.Errorf("airplay: cannot create audio format: %d", status)
		}
		segmentWriters.Store(uintptr(writer.delegate), writer)
		if !objc.Send[bool](writer.writer, selector("startWriting")) {
			return writerFailure(writer.writer, "cannot start the HLS writer")
		}
		avf.msgSetTime(writer.writer, selector("startSessionAtSourceTime:"), cmTime{Timescale: 1, Flags: cmTimeValid})
		writer.pool = uintptr(avSend(writer.adaptor, "pixelBufferPool"))
		if writer.pool == 0 {
			return fmt.Errorf("airplay: writer has no pixel buffer pool")
		}
		avf.cfRetain(writer.pool)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return writer, nil
}

func writerFailure(writer objc.ID, what string) error {
	description := "unknown error"
	if nativeError := avSend(writer, "error"); nativeError != 0 {
		if text := goString(avSend(nativeError, "localizedDescription")); text != "" {
			description = text
		}
	}
	return fmt.Errorf("airplay: %s: %s", what, description)
}

func (w *hlsWriter) initializationFilename() string {
	return fmt.Sprintf("audience-video-init-%d.mp4", w.generation)
}

func (w *hlsWriter) segmentFilename(sequence int) string {
	return fmt.Sprintf("audience-video-segment-%d-%d.m4s", w.generation, sequence)
}

func (w *hlsWriter) outputSegment(segmentType int, data []byte, duration float64) {
	if len(data) == 0 {
		return
	}
	ready := false
	w.mu.Lock()
	if w.closed.Load() {
		w.mu.Unlock()
		return
	}
	if segmentType == segmentTypeInitialization {
		if writeFileAtomic(filepath.Join(w.root, w.initializationFilename()), data) == nil {
			w.initialized = true
			w.writePlaylistLocked()
		}
	} else {
		entry := hlsSegment{sequence: w.nextSequence, duration: duration, filename: w.segmentFilename(w.nextSequence)}
		w.nextSequence++
		if writeFileAtomic(filepath.Join(w.root, entry.filename), data) == nil {
			w.segments = append(w.segments, entry)
			for len(w.segments) > playlistWindow {
				old := w.segments[0]
				w.segments = w.segments[1:]
				_ = os.Remove(filepath.Join(w.root, old.filename))
			}
			w.writePlaylistLocked()
		}
	}
	ready = w.readyLocked()
	w.mu.Unlock()
	if ready && w.onReady != nil {
		go w.onReady()
	}
}

func writeFileAtomic(path string, data []byte) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, data, 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func (w *hlsWriter) writePlaylistLocked() {
	if !w.initialized {
		return
	}
	maxDuration := float64(segmentIntervalSecs)
	mediaSequence := 0
	if len(w.segments) != 0 {
		mediaSequence = w.segments[0].sequence
	}
	var playlist strings.Builder
	playlist.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-INDEPENDENT-SEGMENTS\n")
	for _, segment := range w.segments {
		maxDuration = math.Max(maxDuration, segment.duration)
	}
	fmt.Fprintf(&playlist, "#EXT-X-TARGETDURATION:%d\n", int(math.Ceil(maxDuration)))
	fmt.Fprintf(&playlist, "#EXT-X-MEDIA-SEQUENCE:%d\n", mediaSequence)
	fmt.Fprintf(&playlist, "#EXT-X-MAP:URI=\"%s\"\n", w.initializationFilename())
	for _, segment := range w.segments {
		fmt.Fprintf(&playlist, "#EXTINF:%.3f,\n%s\n", segment.duration, segment.filename)
	}
	_ = writeFileAtomic(filepath.Join(w.root, "audience-video.m3u8"), []byte(playlist.String()))
}

func (w *hlsWriter) readyLocked() bool {
	return w.initialized && len(w.segments) > 0 && w.wroteVideo.Load() && w.wroteAudio.Load()
}

func (w *hlsWriter) writeTick(img *image.RGBA, pcm []float32) error {
	if w.closed.Load() {
		return fmt.Errorf("airplay: HLS writer is closed")
	}
	if !objc.Send[bool](w.videoInput, selector("isReadyForMoreMediaData")) || !objc.Send[bool](w.audioInput, selector("isReadyForMoreMediaData")) {
		return nil
	}
	if err := w.appendVideo(img); err != nil {
		return err
	}
	if err := w.appendAudio(pcm); err != nil {
		return err
	}
	if status := objc.Send[int](w.writer, selector("status")); status == writerStatusFailed || status == writerStatusCancel {
		return writerFailure(w.writer, "HLS writing failed")
	}
	return nil
}

func (w *hlsWriter) appendVideo(img *image.RGBA) error {
	if img == nil || img.Rect.Dx() != VideoWidth || img.Rect.Dy() != VideoHeight {
		return fmt.Errorf("airplay: unexpected video frame size")
	}
	var pixelBuffer uintptr
	if status := avf.cvPoolCreatePixelBuffer(0, w.pool, &pixelBuffer); status != 0 || pixelBuffer == 0 {
		return fmt.Errorf("airplay: cannot allocate a pixel buffer: %d", status)
	}
	defer avf.cvPixelBufferRelease(pixelBuffer)
	if status := avf.cvLock(pixelBuffer, 0); status != 0 {
		return fmt.Errorf("airplay: cannot lock a pixel buffer: %d", status)
	}
	base, stride := avf.cvBase(pixelBuffer), int(avf.cvStride(pixelBuffer))
	rowBytes := VideoWidth * 4
	for y := range VideoHeight {
		source := img.Pix[y*img.Stride : y*img.Stride+rowBytes]
		target := unsafe.Slice((*byte)(unsafe.Add(base, y*stride)), rowBytes)
		for x := 0; x < rowBytes; x += 4 {
			target[x] = source[x+2]
			target[x+1] = source[x+1]
			target[x+2] = source[x]
			target[x+3] = source[x+3]
		}
	}
	avf.cvUnlock(pixelBuffer, 0)
	presentation := cmTime{Value: w.videoFrames, Timescale: VideoFPS, Flags: cmTimeValid}
	if !avf.msgAppendPixel(w.adaptor, selector("appendPixelBuffer:withPresentationTime:"), pixelBuffer, presentation) {
		return writerFailure(w.writer, "cannot append a video frame")
	}
	w.videoFrames++
	w.wroteVideo.Store(true)
	return nil
}

func (w *hlsWriter) appendAudio(pcm []float32) error {
	frames := len(pcm) / 2
	if frames == 0 {
		return nil
	}
	size := uint(len(pcm) * 4)
	var block uintptr
	if status := avf.cmBlockCreate(0, 0, size, 0, 0, 0, size, 1, &block); status != 0 || block == 0 {
		return fmt.Errorf("airplay: cannot allocate an audio block: %d", status)
	}
	defer avf.cfRelease(block)
	if status := avf.cmBlockReplace(unsafe.Pointer(&pcm[0]), block, 0, size); status != 0 {
		return fmt.Errorf("airplay: cannot copy audio samples: %d", status)
	}
	var sampleBuffer uintptr
	presentation := cmTime{Value: w.audioFrames, Timescale: outputSampleRate, Flags: cmTimeValid}
	if status := avf.cmAudioSampleCreate(0, block, w.audioFormat, frames, presentation, 0, &sampleBuffer); status != 0 || sampleBuffer == 0 {
		return fmt.Errorf("airplay: cannot create an audio sample buffer: %d", status)
	}
	defer avf.cfRelease(sampleBuffer)
	if !objc.Send[bool](w.audioInput, selector("appendSampleBuffer:"), objc.ID(sampleBuffer)) {
		return writerFailure(w.writer, "cannot append audio")
	}
	w.audioFrames += int64(frames)
	w.wroteAudio.Store(true)
	return nil
}

func (w *hlsWriter) close() {
	w.mu.Lock()
	alreadyClosed := w.closed.Swap(true)
	w.mu.Unlock()
	if alreadyClosed {
		return
	}
	if w.delegate != 0 {
		segmentWriters.Delete(uintptr(w.delegate))
	}
	_ = pooled(func() error {
		if w.writer != 0 {
			avSend(w.writer, "cancelWriting")
		}
		releaseObject(&w.videoInput)
		releaseObject(&w.audioInput)
		releaseObject(&w.adaptor)
		releaseObject(&w.delegate)
		releaseObject(&w.writer)
		if w.pool != 0 {
			avf.cfRelease(w.pool)
			w.pool = 0
		}
		if w.audioFormat != 0 {
			avf.cfRelease(w.audioFormat)
			w.audioFormat = 0
		}
		return nil
	})
}
