package separator

import (
	"encoding/binary"
	"errors"
	"fmt"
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
	pcm       []float32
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
	return &stemSink{dir: dir, stem: stem, format: resolveStemFormat(format)}
}
func (s *stemSink) Write(p []float32) error {
	if s.closed {
		return errors.New("stem writer closed")
	}
	s.pcm = append(s.pcm, p...)
	return nil
}
func (s *stemSink) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	if s.format == StemFormatOGG && VorbisAvailable() {
		return writeVorbisFile(StemOutputPath(s.dir, s.stem, s.format), s.pcm, SampleRate, Channels)
	}
	return WriteWAV(StemOutputPath(s.dir, s.stem, s.format), s.pcm, SampleRate, Channels)
}
func (s *stemSink) Discard() { s.closed = true; s.pcm = nil }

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
	hdr := make([]byte, 44)
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], 36+dataBytes)
	copy(hdr[8:12], "WAVEfmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)
	binary.LittleEndian.PutUint16(hdr[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(sampleRate*channels*2))
	binary.LittleEndian.PutUint16(hdr[32:34], uint16(channels*2))
	binary.LittleEndian.PutUint16(hdr[34:36], 16)
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataBytes)
	if _, err = f.Write(hdr); err != nil {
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
		if h, e := purego.Dlopen(n, purego.RTLD_NOW|purego.RTLD_GLOBAL); e == nil {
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
	p, e := purego.Dlsym(h, n)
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
