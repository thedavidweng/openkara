package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sync"

	mygoaudio "github.com/egoist/mygo/audio"
	gomp3 "github.com/hajimehoshi/go-mp3"
)

const (
	fastMP3ProbeBytes = 64 * 1024
	fastMP3MinBytes   = 64 * 1024
	fastMP3SeekScan   = 16 * 1024
	mp3PCMFrameBytes  = 4
)

var errFastMP3BadFrame = errors.New("mp3: bad frame")

type mpegFrameHeader struct {
	version         int
	bitrateBps      int
	sampleRate      int
	padding         int
	channelMode     int
	samplesPerFrame int
	frameSize       int
	sideInfoSize    int
}

func parseMPEGFrameHeader(b []byte) (mpegFrameHeader, bool) {
	if len(b) < 4 {
		return mpegFrameHeader{}, false
	}
	h := binary.BigEndian.Uint32(b)
	if h&0xffe00000 != 0xffe00000 {
		return mpegFrameHeader{}, false
	}
	version := int((h >> 19) & 3)
	if version == 1 {
		return mpegFrameHeader{}, false
	}
	if int((h>>17)&3) != 1 { // Layer III
		return mpegFrameHeader{}, false
	}
	bitrateIndex := int((h >> 12) & 15)
	rateIndex := int((h >> 10) & 3)
	if bitrateIndex == 0 || bitrateIndex == 15 || rateIndex == 3 {
		return mpegFrameHeader{}, false
	}
	mpeg1 := version == 3
	var bitrateKbps int
	if mpeg1 {
		bitrateKbps = [...]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[bitrateIndex]
	} else {
		bitrateKbps = [...]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[bitrateIndex]
	}
	baseRate := [...]int{44100, 48000, 32000}[rateIndex]
	sampleRate := baseRate
	samplesPerFrame := 1152
	if version == 2 {
		sampleRate /= 2
		samplesPerFrame = 576
	} else if version == 0 {
		sampleRate /= 4
		samplesPerFrame = 576
	}
	padding := int((h >> 9) & 1)
	channelMode := int((h >> 6) & 3)
	frameSize := int((int64(samplesPerFrame) * int64(bitrateKbps*1000)) / (8 * int64(sampleRate)))
	frameSize += padding
	if frameSize < 4 {
		return mpegFrameHeader{}, false
	}
	sideInfo := 32
	if mpeg1 {
		if channelMode == 3 {
			sideInfo = 17
		}
	} else if channelMode == 3 {
		sideInfo = 9
	} else {
		sideInfo = 17
	}
	return mpegFrameHeader{version: version, bitrateBps: bitrateKbps * 1000, sampleRate: sampleRate, padding: padding, channelMode: channelMode, samplesPerFrame: samplesPerFrame, frameSize: frameSize, sideInfoSize: sideInfo}, true
}

func compatibleMPEGFrame(header, reference mpegFrameHeader) bool {
	return header.version == reference.version && header.sampleRate == reference.sampleRate && header.samplesPerFrame == reference.samplesPerFrame
}

func scanMPEGHeader(buf []byte, reference *mpegFrameHeader, confirm bool) (int, mpegFrameHeader, bool) {
	for i := 0; i+4 <= len(buf); i++ {
		header, ok := parseMPEGFrameHeader(buf[i:])
		if !ok {
			continue
		}
		if reference != nil && !compatibleMPEGFrame(header, *reference) {
			continue
		}
		if confirm && reference == nil {
			next := i + header.frameSize
			if next+4 <= len(buf) {
				follow, followOK := parseMPEGFrameHeader(buf[next:])
				if !followOK || !compatibleMPEGFrame(follow, header) {
					continue
				}
			}
		}
		return i, header, true
	}
	return 0, mpegFrameHeader{}, false
}

type mp3StreamInfo struct {
	audioStart      int64
	audioBytes      int64
	totalFrames     int64
	totalMPEGFrames int64
	totalBytes      int64
	uniformFrames   bool
	header          mpegFrameHeader
	firstFrame      int
	vbr             bool
	toc             [100]byte
	hasTOC          bool
}

func synchsafe32(b []byte) int64 {
	return int64(b[0]&0x7f)<<21 | int64(b[1]&0x7f)<<14 | int64(b[2]&0x7f)<<7 | int64(b[3]&0x7f)
}

func analyzeProbeFrames(probe []byte, first int, header mpegFrameHeader) (variableBitrate, uniformFrameSize bool) {
	position := first + header.frameSize
	uniformFrameSize = true
	checked := 0
	for ; checked < 16 && position+4 <= len(probe); checked++ {
		next, ok := parseMPEGFrameHeader(probe[position:])
		if !ok || !compatibleMPEGFrame(next, header) {
			break
		}
		if next.bitrateBps != header.bitrateBps {
			variableBitrate = true
		}
		if next.frameSize != header.frameSize {
			uniformFrameSize = false
		}
		position += next.frameSize
	}
	return variableBitrate, uniformFrameSize && checked >= 4
}

func parseMP3Stream(probe []byte, audioStart, fileSize int64, hintDurationMS uint64) (mp3StreamInfo, bool) {
	offset, header, ok := scanMPEGHeader(probe, nil, true)
	if !ok {
		return mp3StreamInfo{}, false
	}
	variableBitrate, uniformFrames := analyzeProbeFrames(probe, offset, header)
	info := mp3StreamInfo{audioStart: audioStart, header: header, firstFrame: offset, uniformFrames: uniformFrames}
	if fileSize > audioStart {
		info.audioBytes = fileSize - audioStart
	}
	frameStart := offset
	xingAt := frameStart + 4 + header.sideInfoSize
	if xingAt+8 <= len(probe) && (string(probe[xingAt:xingAt+4]) == "Xing" || string(probe[xingAt:xingAt+4]) == "Info") {
		p := xingAt + 4
		flags := binary.BigEndian.Uint32(probe[p:])
		p += 4
		info.vbr = string(probe[xingAt:xingAt+4]) == "Xing"
		if flags&1 != 0 && p+4 <= len(probe) {
			info.totalMPEGFrames = int64(binary.BigEndian.Uint32(probe[p:]))
			info.totalFrames = info.totalMPEGFrames * int64(header.samplesPerFrame)
			p += 4
		}
		if flags&2 != 0 && p+4 <= len(probe) {
			info.totalBytes = int64(binary.BigEndian.Uint32(probe[p:]))
			p += 4
		}
		if flags&4 != 0 && p+100 <= len(probe) {
			copy(info.toc[:], probe[p:p+100])
			info.hasTOC = true
		}
	}
	vbriAt := frameStart + 36
	if vbriAt+18 <= len(probe) && string(probe[vbriAt:vbriAt+4]) == "VBRI" {
		info.vbr = true
		info.totalBytes = int64(binary.BigEndian.Uint32(probe[vbriAt+10:]))
		frames := int64(binary.BigEndian.Uint32(probe[vbriAt+14:]))
		info.totalMPEGFrames = frames
		info.totalFrames = frames * int64(header.samplesPerFrame)
	}
	if info.totalBytes <= 0 {
		info.totalBytes = info.audioBytes
	}
	if info.totalFrames <= 0 {
		if hintDurationMS > 0 && (variableBitrate || header.bitrateBps <= 0) {
			info.totalFrames = int64(hintDurationMS) * int64(header.sampleRate) / 1000
			info.totalMPEGFrames = info.totalFrames / int64(header.samplesPerFrame)
		} else if info.audioBytes > 0 && header.bitrateBps > 0 {
			info.totalFrames = info.audioBytes * 8 * int64(header.sampleRate) / int64(header.bitrateBps)
			if header.frameSize > 0 {
				info.totalMPEGFrames = info.audioBytes / int64(header.frameSize)
			}
		} else if hintDurationMS > 0 {
			info.totalFrames = int64(hintDurationMS) * int64(header.sampleRate) / 1000
			info.totalMPEGFrames = info.totalFrames / int64(header.samplesPerFrame)
		}
	}
	if info.totalMPEGFrames <= 0 && info.totalFrames > 0 {
		info.totalMPEGFrames = max(int64(1), info.totalFrames/int64(header.samplesPerFrame))
	}
	return info, info.totalFrames > 0
}

type prefixedReader struct {
	prefix []byte
	base   io.Reader
}

func (r *prefixedReader) Read(p []byte) (int, error) {
	if len(r.prefix) > 0 {
		n := copy(p, r.prefix)
		r.prefix = r.prefix[n:]
		return n, nil
	}
	return r.base.Read(p)
}

type nonSeekingReader struct{ io.Reader }

func newFastGoMP3Decoder(reader io.Reader) (decoder *gomp3.Decoder, err error) {
	defer func() {
		if recover() != nil {
			decoder, err = nil, errFastMP3BadFrame
		}
	}()
	return gomp3.NewDecoder(nonSeekingReader{reader})
}

type fastMP3Decoder struct {
	mu      sync.Mutex
	reader  io.ReadSeeker
	info    mp3StreamInfo
	decoder *gomp3.Decoder
	scratch []byte
}

func (d *fastMP3Decoder) SampleRate() int { return d.info.header.sampleRate }
func (d *fastMP3Decoder) Channels() int   { return 2 }
func (d *fastMP3Decoder) Len() int64      { return d.info.totalFrames }

func (d *fastMP3Decoder) Read(dst []float32) (n int, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	defer func() {
		if recover() != nil {
			n, err = 0, errFastMP3BadFrame
		}
	}()
	byteCount := len(dst) / 2 * mp3PCMFrameBytes
	if byteCount == 0 {
		return 0, nil
	}
	if cap(d.scratch) < byteCount {
		d.scratch = make([]byte, byteCount)
	}
	buf := d.scratch[:byteCount]
	got, readErr := io.ReadFull(d.decoder, buf)
	got -= got % mp3PCMFrameBytes
	for i := 0; i < got/2; i++ {
		dst[i] = float32(int16(binary.LittleEndian.Uint16(buf[2*i:]))) / (1 << 15)
	}
	if got > 0 {
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return got / 2, readErr
		}
		return got / 2, nil
	}
	if readErr == io.ErrUnexpectedEOF {
		readErr = io.EOF
	}
	return 0, readErr
}

func (d *fastMP3Decoder) compressedOffset(frame int64) int64 {
	info := d.info
	if frame <= 0 {
		return info.audioStart
	}
	if info.hasTOC && info.totalFrames > 0 && info.totalBytes > 0 {
		percent := float64(frame) * 100 / float64(info.totalFrames)
		if percent >= 100 {
			return info.audioStart + info.totalBytes
		}
		index := int(percent)
		fraction := percent - float64(index)
		start := float64(info.toc[index])
		end := 256.0
		if index+1 < 100 {
			end = float64(info.toc[index+1])
		}
		byteFraction := (start + (end-start)*fraction) / 256
		return info.audioStart + int64(byteFraction*float64(info.totalBytes))
	}
	if info.vbr && info.totalFrames > 0 && info.totalBytes > 0 {
		return info.audioStart + int64(float64(frame)/float64(info.totalFrames)*float64(info.totalBytes))
	}
	if info.uniformFrames {
		return info.audioStart + frame*int64(info.header.frameSize)/int64(info.header.samplesPerFrame)
	}
	return info.audioStart + int64(float64(frame)*float64(info.header.bitrateBps)/(8*float64(info.header.sampleRate)))
}

func (d *fastMP3Decoder) pcmFrameAtCompressedOffset(offset int64) int64 {
	info := d.info
	if offset <= info.audioStart {
		return 0
	}
	relative := offset - info.audioStart
	if info.hasTOC && info.totalBytes > 0 && info.totalFrames > 0 {
		scaled := float64(relative) * 256 / float64(info.totalBytes)
		for i := 0; i < 100; i++ {
			next := 256.0
			if i+1 < 100 {
				next = float64(info.toc[i+1])
			}
			value := float64(info.toc[i])
			if scaled < value {
				break
			}
			if i == 99 || scaled <= next {
				span := next - value
				fraction := 0.0
				if span > 0 {
					fraction = (scaled - value) / span
				}
				percent := float64(i) + fraction
				return int64(percent / 100 * float64(info.totalFrames))
			}
		}
		return info.totalFrames
	}
	if info.vbr && info.totalBytes > 0 && info.totalFrames > 0 {
		return int64(float64(relative) / float64(info.totalBytes) * float64(info.totalFrames))
	}
	averageFrameBytes := float64(info.header.samplesPerFrame) * float64(info.header.bitrateBps) / (8 * float64(info.header.sampleRate))
	if info.uniformFrames {
		averageFrameBytes = float64(info.header.frameSize)
	}
	mpegIndex := int64(float64(relative)/averageFrameBytes + 0.5)
	return mpegIndex * int64(info.header.samplesPerFrame)
}

func (d *fastMP3Decoder) scanFrameStart(start int64) (int64, error) {
	if _, err := d.reader.Seek(start, io.SeekStart); err != nil {
		return 0, err
	}
	buf := make([]byte, fastMP3SeekScan+4)
	n, err := io.ReadFull(d.reader, buf)
	if err != nil && err != io.ErrUnexpectedEOF {
		return 0, err
	}
	offset, _, ok := scanMPEGHeader(buf[:n], &d.info.header, false)
	if !ok {
		return 0, errFastMP3BadFrame
	}
	return start + int64(offset), nil
}

func skipMP3PCMFrames(decoder *gomp3.Decoder, frames int64) error {
	if frames <= 0 {
		return nil
	}
	remaining := frames * mp3PCMFrameBytes
	buf := make([]byte, 32*1024)
	for remaining > 0 {
		want := int64(len(buf))
		if remaining < want {
			want = remaining
		}
		n, err := decoder.Read(buf[:want])
		remaining -= int64(n)
		if err != nil {
			if err == io.EOF && remaining <= 0 {
				return nil
			}
			return err
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	return nil
}

func (d *fastMP3Decoder) SetPosition(frame int64) (err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	defer func() {
		if recover() != nil {
			err = errFastMP3BadFrame
		}
	}()
	frame = max(frame, 0)
	if d.info.totalFrames > 0 {
		frame = min(frame, d.info.totalFrames)
	}
	target := d.compressedOffset(frame)
	// MP3 frames use a bit reservoir. Start about two compressed frames early,
	// then discard the exact number of decoded PCM frames.
	averageFrameBytes := float64(d.info.header.samplesPerFrame) * float64(d.info.header.bitrateBps) / (8 * float64(d.info.header.sampleRate))
	if d.info.uniformFrames {
		averageFrameBytes = float64(d.info.header.frameSize)
	}
	preroll := int64(3*averageFrameBytes) + 3
	candidate := max(d.info.audioStart, target-preroll)
	syncPosition, err := d.scanFrameStart(candidate)
	if err != nil {
		return err
	}
	if _, err = d.reader.Seek(syncPosition, io.SeekStart); err != nil {
		return err
	}
	decoder, err := newFastGoMP3Decoder(d.reader)
	if err != nil {
		return err
	}
	positionFrame := d.pcmFrameAtCompressedOffset(syncPosition)
	skip := frame - positionFrame
	if skip < 0 {
		skip = 0
	}
	// A valid inverse TOC/CBR estimate leaves only a few MPEG frames of preroll.
	// If corrupt metadata says otherwise, do not decode half the file synchronously.
	skip = min(skip, int64(8*d.info.header.samplesPerFrame))
	if err := skipMP3PCMFrames(decoder, skip); err != nil && err != io.EOF {
		return err
	}
	d.decoder = decoder
	return nil
}

func openFastMP3Decoder(reader io.ReadSeeker, start int64, head [16]byte, hintDurationMS uint64) (mygoaudio.Decoder, error) {
	audioStart := start
	if string(head[:3]) == "ID3" {
		audioStart = start + 10 + synchsafe32(head[6:10])
		if head[3] == 4 && head[5]&0x10 != 0 {
			audioStart += 10
		}
	}
	if _, err := reader.Seek(audioStart, io.SeekStart); err != nil {
		return nil, err
	}
	probe := make([]byte, fastMP3ProbeBytes)
	n, err := io.ReadFull(reader, probe)
	if err != nil || n < fastMP3MinBytes {
		return nil, errors.New("audio: stream too small for fast MP3 probe")
	}
	probeEnd, _ := reader.Seek(0, io.SeekCurrent)
	fileSize := int64(-1)
	if end, seekErr := reader.Seek(0, io.SeekEnd); seekErr == nil {
		fileSize = end
		_, _ = reader.Seek(probeEnd, io.SeekStart)
	}
	info, ok := parseMP3Stream(probe, audioStart, fileSize, hintDurationMS)
	if !ok {
		return nil, errors.New("audio: stream is not MPEG layer III")
	}
	prefixStart := info.firstFrame
	prefix := append([]byte(nil), probe[prefixStart:n]...)
	decoder, err := newFastGoMP3Decoder(&prefixedReader{prefix: prefix, base: reader})
	if err != nil {
		return nil, err
	}
	if decoder.SampleRate() != info.header.sampleRate {
		return nil, errors.New("audio: MP3 sample rate mismatch")
	}
	return &fastMP3Decoder{reader: reader, info: info, decoder: decoder}, nil
}

// openAudioDecoder opens MP3 streams without go-mp3's seeker-triggered full-file
// scan and Ogg Vorbis streams with O(log N) page-bisection seeking. Other formats
// and tiny streams use the normal registered decoders.
func openAudioDecoder(reader io.ReadSeeker, remote bool, hintDurationMS uint64) (mygoaudio.Decoder, string, error) {
	start, err := reader.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, "", err
	}
	useFast := remote
	if !useFast {
		if current, seekErr := reader.Seek(0, io.SeekCurrent); seekErr == nil {
			if end, endErr := reader.Seek(0, io.SeekEnd); endErr == nil {
				useFast = end-start > 256*1024
				_, _ = reader.Seek(current, io.SeekStart)
			}
		}
	}
	if useFast {
		var head [16]byte
		n, headErr := io.ReadFull(reader, head[:])
		if headErr == nil || (headErr == io.ErrUnexpectedEOF && n >= 4) {
			if string(head[:4]) == "OggS" {
				if decoder, fastErr := openFastOggVorbisDecoder(reader, start); fastErr == nil {
					return decoder, "vorbis", nil
				}
			} else if decoder, fastErr := openFastMP3Decoder(reader, start, head, hintDurationMS); fastErr == nil {
				return decoder, "mp3", nil
			}
		}
	}
	if _, err := reader.Seek(start, io.SeekStart); err != nil {
		return nil, "", err
	}
	return mygoaudio.NewDecoder(reader)
}

func isRemoteReader(reader io.ReadSeeker) bool {
	switch reader.(type) {
	case *os.File, *bytes.Reader:
		return false
	default:
		return true
	}
}
