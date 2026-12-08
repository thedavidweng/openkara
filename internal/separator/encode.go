package separator

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

type StemFormat int

const (
	StemFormatAuto StemFormat = iota
	StemFormatWAV
	StemFormatOGG
)

func StemOutputPath(dir, stem string, format StemFormat) string {
	ext := ".wav"
	if format == StemFormatOGG {
		ext = ".ogg"
	}
	return filepath.Join(dir, stem+ext)
}

type stemSink struct {
	dir, stem string
	format    StemFormat
	file      *os.File
	tmpPath   string
	finalPath string
	wavBytes  uint64
	vorbis    *vorbisStream
	closed    bool
}

func resolveStemFormat(format StemFormat) StemFormat {
	if format == StemFormatAuto {
		if VorbisAvailable() {
			return StemFormatOGG
		}
		return StemFormatWAV
	}
	return format
}

func newStemSink(dir, stem string, format StemFormat) *stemSink {
	resolved := resolveStemFormat(format)
	finalPath := StemOutputPath(dir, stem, resolved)
	return &stemSink{dir: dir, stem: stem, format: resolved, finalPath: finalPath, tmpPath: finalPath + ".tmp"}
}

func (s *stemSink) open() error {
	if s.file != nil {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(s.tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	s.file = f
	if s.format == StemFormatOGG && VorbisAvailable() {
		s.vorbis, err = newVorbisStream(f, SampleRate, Channels)
		if err != nil {
			_ = f.Close()
			_ = os.Remove(s.tmpPath)
			s.file = nil
			return err
		}
		return nil
	}
	return writeWAVHeader(f, 0, SampleRate, Channels)
}

func (s *stemSink) Write(p []float32) error {
	if s.closed {
		return errors.New("stem writer closed")
	}
	if len(p) == 0 {
		return nil
	}
	if len(p)%Channels != 0 {
		return errors.New("stem PCM is not frame-aligned")
	}
	if err := s.open(); err != nil {
		return err
	}
	if s.vorbis != nil {
		return s.vorbis.Write(p)
	}
	buf := make([]byte, 2*8192)
	pos := 0
	for _, v := range p {
		binary.LittleEndian.PutUint16(buf[pos:pos+2], uint16(clamp16(v)))
		pos += 2
		if pos == len(buf) {
			if _, err := s.file.Write(buf); err != nil {
				return err
			}
			pos = 0
		}
	}
	if pos > 0 {
		if _, err := s.file.Write(buf[:pos]); err != nil {
			return err
		}
	}
	s.wavBytes += uint64(len(p) * 2)
	return nil
}

func (s *stemSink) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	if err := s.open(); err != nil {
		return err
	}
	var err error
	if s.vorbis != nil {
		err = s.vorbis.Close()
		s.vorbis = nil
	} else {
		if _, err = s.file.Seek(0, io.SeekStart); err == nil {
			err = writeWAVHeader(s.file, uint32(s.wavBytes), SampleRate, Channels)
		}
	}
	syncErr := error(nil)
	closeErr := error(nil)
	if err == nil {
		syncErr = s.file.Sync()
	}
	closeErr = s.file.Close()
	s.file = nil
	if err == nil {
		err = firstErr(syncErr, closeErr)
	}
	if err != nil {
		_ = os.Remove(s.tmpPath)
		return err
	}
	if err = os.Rename(s.tmpPath, s.finalPath); err != nil {
		_ = os.Remove(s.tmpPath)
		return err
	}
	return nil
}
func (s *stemSink) Discard() {
	s.closed = true
	if s.vorbis != nil {
		s.vorbis.Discard()
		s.vorbis = nil
	}
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
	_ = os.Remove(s.tmpPath)
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func writeWAVHeader(w io.Writer, dataBytes uint32, sampleRate, channels int) error {
	hdr := make([]byte, 44)
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataBytes)
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)
	binary.LittleEndian.PutUint16(hdr[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(sampleRate*channels*2))
	binary.LittleEndian.PutUint16(hdr[32:34], uint16(channels*2))
	binary.LittleEndian.PutUint16(hdr[34:36], 16)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataBytes)
	_, err := w.Write(hdr)
	return err
}

func clamp16(x float32) int16 {
	if x > 1 {
		x = 1
	}
	if x < -1 {
		x = -1
	}
	return int16(math.Round(float64(x) * 32767))
}
func WriteWAV(path string, pcm []float32, sampleRate, channels int) error {
	if channels <= 0 || len(pcm)%channels != 0 {
		return errors.New("invalid PCM for WAV writer")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(path)
		}
	}()
	dataBytes := uint32(len(pcm) * 2)
	if err = writeWAVHeader(f, dataBytes, sampleRate, channels); err != nil {
		return err
	}
	buf := make([]byte, 2*8192)
	pos := 0
	for _, v := range pcm {
		binary.LittleEndian.PutUint16(buf[pos:pos+2], uint16(clamp16(v)))
		pos += 2
		if pos == len(buf) {
			if _, err = f.Write(buf); err != nil {
				return err
			}
			pos = 0
		}
	}
	if pos > 0 {
		if _, err = f.Write(buf[:pos]); err != nil {
			return err
		}
	}
	if err = f.Close(); err != nil {
		return err
	}
	ok = true
	return nil
}

var vorbisOnce sync.Once
var vorbisOK bool

func VorbisAvailable() bool {
	vorbisOnce.Do(func() { vorbisOK = loadVorbisLibraries() != nil })
	return vorbisOK
}

type nativeLibs struct{ venc, vorb, ogg uintptr }

func nativeNames(base string) []string {
	if runtime.GOOS == "darwin" {
		return []string{"lib" + base + ".dylib", "/opt/homebrew/lib/lib" + base + ".dylib", "/usr/local/lib/lib" + base + ".dylib"}
	}
	if runtime.GOOS == "windows" {
		return []string{base + ".dll", "lib" + base + ".dll"}
	}
	return []string{"lib" + base + ".so", "lib" + base + ".so.0"}
}
func dlopenAny(names []string) uintptr {
	for _, n := range names {
		if h, e := openNativeLibrary(n); e == nil {
			return h
		}
	}
	return 0
}
func loadVorbisLibraries() *nativeLibs {
	if runtime.GOOS == "windows" {
		return nil
	} // WAV remains the portable path on Windows in this build.
	l := &nativeLibs{venc: dlopenAny(nativeNames("vorbisenc")), vorb: dlopenAny(nativeNames("vorbis")), ogg: dlopenAny(nativeNames("ogg"))}
	if l.venc == 0 || l.vorb == 0 || l.ogg == 0 {
		return nil
	}
	return l
}
func sym(h uintptr, n string) uintptr {
	p, e := nativeLibrarySymbol(h, n)
	if e != nil {
		panic("missing vorbis symbol " + n)
	}
	return p
}

// Ogg/Vorbis structs are opaque except for packet/page. Generous aligned
// scratch buffers keep ownership entirely on the Go side; libvorbis only uses
// the prefix of those buffers that its own ABI requires.
type vorbisABI struct {
	venc, vorb, ogg            uintptr
	info, state, block, stream []byte
}

func newVorbisABI() *vorbisABI {
	l := loadVorbisLibraries()
	if l == nil {
		return nil
	}
	return &vorbisABI{venc: l.venc, vorb: l.vorb, ogg: l.ogg, info: make([]byte, 256), state: make([]byte, 8192), block: make([]byte, 4096), stream: make([]byte, 8192)}
}
func (a *vorbisABI) ptr(b []byte) uintptr { return uintptr(unsafe.Pointer(&b[0])) }

type oggPacket struct {
	packet               *byte
	bytes, bos, eos      int64
	granulepos, packetno int64
}
type oggPage struct {
	header    *byte
	headerLen int64
	body      *byte
	bodyLen   int64
}

type vorbisStream struct {
	a        *vorbisABI
	file     *os.File
	info     uintptr
	vd       uintptr
	vb       uintptr
	osptr    uintptr
	comments []byte
	channels int
	cleaned  bool
}

func (v *vorbisStream) call(h uintptr, n string, args ...uintptr) uintptr {
	r, _, _ := purego.SyscallN(sym(h, n), args...)
	return r
}

func (v *vorbisStream) writePage(pg *oggPage) error {
	h := unsafe.Slice(pg.header, pg.headerLen)
	b := unsafe.Slice(pg.body, pg.bodyLen)
	if _, err := v.file.Write(h); err != nil {
		return err
	}
	_, err := v.file.Write(b)
	return err
}

func (v *vorbisStream) packetIn(p *oggPacket) {
	v.call(v.a.ogg, "ogg_stream_packetin", v.osptr, uintptr(unsafe.Pointer(p)))
}

func (v *vorbisStream) flushBlocks() error {
	var page oggPage
	for v.call(v.a.vorb, "vorbis_analysis_blockout", v.vd, v.vb) == 1 {
		v.call(v.a.vorb, "vorbis_analysis", v.vb, v.vd)
		v.call(v.a.vorb, "vorbis_bitrate_addblock", v.vb)
		var op oggPacket
		for v.call(v.a.vorb, "vorbis_bitrate_flushpacket", v.vd, uintptr(unsafe.Pointer(&op))) != 0 {
			v.packetIn(&op)
			for v.call(v.a.ogg, "ogg_stream_pageout", v.osptr, uintptr(unsafe.Pointer(&page))) != 0 {
				if err := v.writePage(&page); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func newVorbisStream(f *os.File, rate, channels int) (*vorbisStream, error) {
	a := newVorbisABI()
	if a == nil {
		return nil, errors.New("vorbis encoder is unavailable")
	}
	v := &vorbisStream{a: a, file: f, channels: channels, comments: make([]byte, 2048)}
	v.info = a.ptr(a.info)
	v.vd = a.ptr(a.state)
	v.vb = a.ptr(a.block)
	v.osptr = a.ptr(a.stream)
	v.call(a.vorb, "vorbis_info_init", v.info)
	if int32(v.call(a.venc, "vorbis_encode_init", v.info, uintptr(channels), uintptr(rate), 0, uintptr(160000), 0)) != 0 {
		return nil, errors.New("vorbis_encode_init failed")
	}
	if int32(v.call(a.vorb, "vorbis_analysis_init", v.vd, v.info)) != 0 {
		return nil, errors.New("vorbis_analysis_init failed")
	}
	v.call(a.vorb, "vorbis_block_init", v.vd, v.vb)
	serial := uint32(rand.New(rand.NewSource(time.Now().UnixNano())).Int31())
	if int32(v.call(a.ogg, "ogg_stream_init", v.osptr, uintptr(serial))) != 0 {
		return nil, errors.New("ogg_stream_init failed")
	}
	v.call(a.vorb, "vorbis_comment_init", uintptr(unsafe.Pointer(&v.comments[0])))
	var hdr, hcomm, hcode oggPacket
	v.call(a.vorb, "vorbis_analysis_headerout", v.vd, uintptr(unsafe.Pointer(&v.comments[0])), uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&hcomm)), uintptr(unsafe.Pointer(&hcode)))
	v.packetIn(&hdr)
	v.packetIn(&hcomm)
	v.packetIn(&hcode)
	var page oggPage
	for v.call(a.ogg, "ogg_stream_flush", v.osptr, uintptr(unsafe.Pointer(&page))) != 0 {
		if err := v.writePage(&page); err != nil {
			v.Discard()
			return nil, err
		}
	}
	return v, nil
}

func (v *vorbisStream) Write(pcm []float32) error {
	frames := len(pcm) / v.channels
	for pos := 0; pos < frames; {
		n := min(1024, frames-pos)
		arrptr := v.call(v.a.vorb, "vorbis_analysis_buffer", v.vd, uintptr(n))
		chans := unsafe.Slice((**float32)(ptrFromUintptr(arrptr)), v.channels)
		for ch := 0; ch < v.channels; ch++ {
			dst := unsafe.Slice(chans[ch], n)
			for i := 0; i < n; i++ {
				dst[i] = pcm[(pos+i)*v.channels+ch]
			}
		}
		v.call(v.a.vorb, "vorbis_analysis_wrote", v.vd, uintptr(n))
		if err := v.flushBlocks(); err != nil {
			return err
		}
		pos += n
	}
	return nil
}

func (v *vorbisStream) cleanup() {
	if v.cleaned {
		return
	}
	v.cleaned = true
	v.call(v.a.ogg, "ogg_stream_clear", v.osptr)
	v.call(v.a.vorb, "vorbis_comment_clear", uintptr(unsafe.Pointer(&v.comments[0])))
	v.call(v.a.vorb, "vorbis_block_clear", v.vb)
	v.call(v.a.vorb, "vorbis_dsp_clear", v.vd)
	v.call(v.a.vorb, "vorbis_info_clear", v.info)
}

func (v *vorbisStream) Close() error {
	defer v.cleanup()
	v.call(v.a.vorb, "vorbis_analysis_wrote", v.vd, 0)
	if err := v.flushBlocks(); err != nil {
		return err
	}
	var page oggPage
	for v.call(v.a.ogg, "ogg_stream_flush", v.osptr, uintptr(unsafe.Pointer(&page))) != 0 {
		if err := v.writePage(&page); err != nil {
			return err
		}
	}
	return nil
}

func (v *vorbisStream) Discard() { v.cleanup() }

func writeVorbisFile(path string, pcm []float32, rate, channels int) error {
	a := newVorbisABI()
	if a == nil {
		return WriteWAV(path, pcm, rate, channels)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(path)
		}
	}()
	info := a.ptr(a.info)
	vd := a.ptr(a.state)
	vb := a.ptr(a.block)
	osptr := a.ptr(a.stream)
	call := func(h uintptr, n string, args ...uintptr) uintptr {
		r, _, _ := purego.SyscallN(sym(h, n), args...)
		return r
	}
	call(a.vorb, "vorbis_info_init", info)
	if int32(call(a.venc, "vorbis_encode_init", info, uintptr(channels), uintptr(rate), 0, uintptr(160000), 0)) != 0 {
		return WriteWAV(path, pcm, rate, channels)
	}
	if int32(call(a.vorb, "vorbis_analysis_init", vd, info)) != 0 {
		return errors.New("vorbis_analysis_init failed")
	}
	call(a.vorb, "vorbis_block_init", vd, vb)
	serial := uint32(rand.New(rand.NewSource(time.Now().UnixNano())).Int31())
	if int32(call(a.ogg, "ogg_stream_init", osptr, uintptr(serial))) != 0 {
		return errors.New("ogg_stream_init failed")
	}
	vc := make([]byte, 2048)
	call(a.vorb, "vorbis_comment_init", uintptr(unsafe.Pointer(&vc[0])))
	var hdr, hcomm, hcode oggPacket
	call(a.vorb, "vorbis_analysis_headerout", vd, uintptr(unsafe.Pointer(&vc[0])), uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&hcomm)), uintptr(unsafe.Pointer(&hcode)))
	writePage := func(pg *oggPage) error {
		h := unsafe.Slice(pg.header, pg.headerLen)
		b := unsafe.Slice(pg.body, pg.bodyLen)
		if _, e := f.Write(h); e != nil {
			return e
		}
		_, e := f.Write(b)
		return e
	}
	packetIn := func(p *oggPacket) { call(a.ogg, "ogg_stream_packetin", osptr, uintptr(unsafe.Pointer(p))) }
	var page oggPage
	packetIn(&hdr)
	packetIn(&hcomm)
	packetIn(&hcode)
	for call(a.ogg, "ogg_stream_flush", osptr, uintptr(unsafe.Pointer(&page))) != 0 {
		if err := writePage(&page); err != nil {
			return err
		}
	}
	frames := len(pcm) / channels
	pos := 0
	flushBlocks := func() error {
		for call(a.vorb, "vorbis_analysis_blockout", vd, vb) == 1 {
			call(a.vorb, "vorbis_analysis", vb, vd)
			call(a.vorb, "vorbis_bitrate_addblock", vb)
			var op oggPacket
			for call(a.vorb, "vorbis_bitrate_flushpacket", vd, uintptr(unsafe.Pointer(&op))) != 0 {
				packetIn(&op)
				for call(a.ogg, "ogg_stream_pageout", osptr, uintptr(unsafe.Pointer(&page))) != 0 {
					if err := writePage(&page); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	for pos < frames {
		n := min(1024, frames-pos)
		arrptr := call(a.vorb, "vorbis_analysis_buffer", vd, uintptr(n))
		chans := unsafe.Slice((**float32)(ptrFromUintptr(arrptr)), channels)
		for ch := 0; ch < channels; ch++ {
			dst := unsafe.Slice(chans[ch], n)
			for i := 0; i < n; i++ {
				dst[i] = pcm[(pos+i)*channels+ch]
			}
		}
		call(a.vorb, "vorbis_analysis_wrote", vd, uintptr(n))
		if err := flushBlocks(); err != nil {
			return err
		}
		pos += n
	}
	call(a.vorb, "vorbis_analysis_wrote", vd, 0)
	if err := flushBlocks(); err != nil {
		return err
	}
	for call(a.ogg, "ogg_stream_flush", osptr, uintptr(unsafe.Pointer(&page))) != 0 {
		if err := writePage(&page); err != nil {
			return err
		}
	}
	call(a.ogg, "ogg_stream_clear", osptr)
	call(a.vorb, "vorbis_comment_clear", uintptr(unsafe.Pointer(&vc[0])))
	call(a.vorb, "vorbis_block_clear", vb)
	call(a.vorb, "vorbis_dsp_clear", vd)
	call(a.vorb, "vorbis_info_clear", info)
	if err := f.Close(); err != nil {
		return err
	}
	ok = true
	if st, e := os.Stat(path); e != nil || st.Size() == 0 {
		return errors.New("vorbis output was not written")
	}
	return nil
}

var _ = fmt.Sprintf
