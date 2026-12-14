package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"sync"

	mygoaudio "github.com/egoist/mygo/audio"
	mygovorbis "github.com/egoist/mygo/audio/vorbis"
)

const (
	oggHeaderScanLimit = 256 * 1024
	oggMaxPageBytes    = 65307
	oggProbeWindow     = 64 * 1024
	oggBisectStopSpan  = 128 * 1024
)

type oggPageMeta struct {
	offset        int64
	size          int64
	headerType    byte
	granule       int64
	serial        uint32
	packetCount   int
	needsContinue bool
}

func parseOggPageHeaderAt(buf []byte, baseOffset int64) (oggPageMeta, bool) {
	if len(buf) < 27 || buf[0] != 'O' || buf[1] != 'g' || buf[2] != 'g' || buf[3] != 'S' || buf[4] != 0 {
		return oggPageMeta{}, false
	}
	segCount := int(buf[26])
	if len(buf) < 27+segCount {
		return oggPageMeta{}, false
	}
	bodySize := int64(0)
	packets := 0
	for i := 0; i < segCount; i++ {
		seg := int(buf[27+i])
		bodySize += int64(seg)
		if seg < 0xFF {
			packets++
		}
	}
	needsContinue := segCount > 0 && buf[27+segCount-1] == 0xFF
	return oggPageMeta{
		offset:        baseOffset,
		size:          int64(27+segCount) + bodySize,
		headerType:    buf[5],
		granule:       int64(binary.LittleEndian.Uint64(buf[6:14])),
		serial:        binary.LittleEndian.Uint32(buf[14:18]),
		packetCount:   packets,
		needsContinue: needsContinue,
	}, true
}

func readOggPageMeta(r io.ReadSeeker, offset int64) (oggPageMeta, bool) {
	if _, err := r.Seek(offset, io.SeekStart); err != nil {
		return oggPageMeta{}, false
	}
	var head [27 + 255]byte
	n, err := io.ReadFull(r, head[:27])
	if err != nil || n < 27 {
		return oggPageMeta{}, false
	}
	if head[0] != 'O' || head[1] != 'g' || head[2] != 'g' || head[3] != 'S' || head[4] != 0 {
		return oggPageMeta{}, false
	}
	segCount := int(head[26])
	if segCount > 0 {
		if _, err := io.ReadFull(r, head[27:27+segCount]); err != nil {
			return oggPageMeta{}, false
		}
	}
	return parseOggPageHeaderAt(head[:27+segCount], offset)
}

func findNextValidOggPage(r io.ReadSeeker, start, limit int64, serial uint32, fileSize int64) (oggPageMeta, bool) {
	if start >= limit {
		return oggPageMeta{}, false
	}
	want := min(int64(oggProbeWindow), limit-start)
	if want < 27 {
		return oggPageMeta{}, false
	}
	if _, err := r.Seek(start, io.SeekStart); err != nil {
		return oggPageMeta{}, false
	}
	buf := make([]byte, want)
	n, err := io.ReadFull(r, buf)
	if err != nil && err != io.ErrUnexpectedEOF {
		return oggPageMeta{}, false
	}
	buf = buf[:n]
	for i := 0; i+27 <= len(buf); {
		idx := bytes.Index(buf[i:], []byte("OggS"))
		if idx < 0 {
			return oggPageMeta{}, false
		}
		pos := i + idx
		page, ok := parseOggPageHeaderAt(buf[pos:], start+int64(pos))
		if ok && page.serial == serial && page.size >= 27 && page.offset+page.size <= fileSize {
			// Verify either EOF or a second OggS capture pattern immediately after
			// this page so random "OggS" bytes inside Vorbis payload never fool us.
			nextOff := page.offset + page.size
			if nextOff == fileSize {
				return page, true
			}
			if int64(pos)+page.size+4 <= int64(len(buf)) {
				if string(buf[int64(pos)+page.size:int64(pos)+page.size+4]) == "OggS" {
					return page, true
				}
			} else if _, nextOK := readOggPageMeta(r, nextOff); nextOK {
				return page, true
			}
		}
		i = pos + 1
	}
	return oggPageMeta{}, false
}

// oggSeekWindow exposes cached Vorbis header pages at [0, len(headers))
// followed immediately by the underlying stream starting at baseStart. This
// lets stock jfreymuth/oggvorbis seek sample-accurately across only 1-3 local
// pages instead of scanning every Ogg page linearly from byte 0.
type oggSeekWindow struct {
	headers   []byte
	base      io.ReadSeeker
	baseStart int64
	fileSize  int64
	pos       int64
}

func (w *oggSeekWindow) logicalSize() int64 {
	return int64(len(w.headers)) + (w.fileSize - w.baseStart)
}

func (w *oggSeekWindow) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = w.pos + offset
	case io.SeekEnd:
		next = w.logicalSize() + offset
	default:
		return 0, errors.New("ogg: invalid seek whence")
	}
	if next < 0 {
		return 0, errors.New("ogg: negative seek position")
	}
	w.pos = next
	return next, nil
}

func (w *oggSeekWindow) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	headerLen := int64(len(w.headers))
	if w.pos < headerLen {
		n := copy(p, w.headers[w.pos:])
		w.pos += int64(n)
		return n, nil
	}
	realOff := w.baseStart + (w.pos - headerLen)
	if realOff >= w.fileSize {
		return 0, io.EOF
	}
	if _, err := w.base.Seek(realOff, io.SeekStart); err != nil {
		return 0, err
	}
	n, err := w.base.Read(p)
	w.pos += int64(n)
	return n, err
}

type fastOggVorbisDecoder struct {
	mu          sync.Mutex
	reader      io.ReadSeeker
	headerBytes []byte
	start       int64
	dataStart   int64
	fileSize    int64
	serial      uint32
	sampleRate  int
	channels    int
	totalFrames int64
	decoder     mygoaudio.Decoder
}

func (d *fastOggVorbisDecoder) SampleRate() int { return d.sampleRate }
func (d *fastOggVorbisDecoder) Channels() int   { return d.channels }
func (d *fastOggVorbisDecoder) Len() int64      { return d.totalFrames }

func (d *fastOggVorbisDecoder) Read(dst []float32) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.decoder.Read(dst)
}

func (d *fastOggVorbisDecoder) findWindowStart(target int64) (int64, bool) {
	loOff, hiOff := d.dataStart, d.fileSize
	loGran, hiGran := int64(0), d.totalFrames
	bestCleanOff := d.dataStart
	bestCleanGran := int64(0)
	sameSide := 0
	lastDir := 0

	for iter := 0; iter < 16 && hiOff-loOff > oggBisectStopSpan; iter++ {
		span := hiOff - loOff
		guess := loOff + span/2
		if hiGran > loGran && target > loGran && target < hiGran {
			interp := loOff + int64(float64(span)*float64(target-loGran)/float64(hiGran-loGran))
			// Clamp near-boundary interpolation instead of discarding it and jumping
			// to the midpoint (which would fetch an uncached middle block when the
			// first estimate overshoots target by a single Ogg page). Back off
			// exponentially if VBR skew causes repeated hits on the same side.
			step := min(int64(32*1024)<<min(sameSide, 4), span/2)
			guess = max(loOff+step, min(hiOff-step, interp))
		}
		page, ok := findNextValidOggPage(d.reader, guess, hiOff, d.serial, d.fileSize)
		if !ok {
			// No page header in [guess, hiOff); narrow upper bound.
			hiOff = guess
			if lastDir == -1 {
				sameSide++
			} else {
				lastDir, sameSide = -1, 1
			}
			continue
		}
		// Walk forward at most a few pages if this page has granule == -1
		// (a huge packet spanning pages).
		probe := page
		for steps := 0; steps < 8 && probe.granule < 0 && probe.offset+probe.size < hiOff; steps++ {
			next, nextOK := readOggPageMeta(d.reader, probe.offset+probe.size)
			if !nextOK || next.serial != d.serial {
				break
			}
			probe = next
		}
		if probe.granule < 0 {
			hiOff = page.offset
			if lastDir == -1 {
				sameSide++
			} else {
				lastDir, sameSide = -1, 1
			}
			continue
		}
		if probe.granule <= target {
			loOff = probe.offset
			loGran = probe.granule
			if lastDir == 1 {
				sameSide++
			} else {
				lastDir, sameSide = 1, 0
			}
			if page.headerType&0x01 == 0 && probe.granule >= bestCleanGran {
				bestCleanOff = page.offset
				bestCleanGran = probe.granule
			}
			// Within ~3s of target is already inside the current 256 KiB block;
			// stop remote bisecting and finish with a zero-RTT local scan.
			if d.sampleRate > 0 && target-probe.granule <= int64(d.sampleRate)*3 {
				break
			}
		} else {
			if page.offset <= loOff {
				break
			}
			hiOff = page.offset
			hiGran = probe.granule
			if lastDir == -1 {
				sameSide++
			} else {
				lastDir, sameSide = -1, 0
			}
		}
	}

	// Local scan across the narrowed <=128 KiB span (already in RAM cache) to
	// find the last non-continued page with granule <= target, keeping one
	// preceding clean page when available so SetPosition has a priming packet.
	scanStart := bestCleanOff
	if loOff > scanStart {
		scanStart = loOff
	}
	page, ok := findNextValidOggPage(d.reader, scanStart, d.fileSize, d.serial, d.fileSize)
	if !ok {
		return bestCleanOff, bestCleanOff > d.dataStart
	}
	windowStart := bestCleanOff
	prevClean := bestCleanOff
	for off := page.offset; off < d.fileSize; {
		cur, curOK := readOggPageMeta(d.reader, off)
		if !curOK || cur.serial != d.serial {
			break
		}
		if cur.granule > target {
			break
		}
		if cur.headerType&0x01 == 0 && cur.packetCount > 0 && cur.granule >= 0 {
			windowStart = prevClean
			prevClean = cur.offset
		}
		if cur.size <= 0 {
			break
		}
		off += cur.size
	}
	if prevClean > windowStart && prevClean > d.dataStart {
		// Using prevClean itself is safe because oggvorbis.SetPosition reads
		// prevClean's last packet to prime the MDCT window before decoding
		// the page containing target.
		windowStart = prevClean
	}
	if windowStart < d.dataStart {
		windowStart = d.dataStart
	}
	return windowStart, true
}

func (d *fastOggVorbisDecoder) SetPosition(frame int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	frame = max(frame, 0)
	if d.totalFrames > 0 {
		frame = min(frame, d.totalFrames)
	}
	resetToBase := func(target int64) error {
		if _, err := d.reader.Seek(d.start, io.SeekStart); err != nil {
			return err
		}
		baseDec, err := mygovorbis.NewDecoder(d.reader)
		if err != nil {
			return err
		}
		if target > 0 {
			if err := baseDec.SetPosition(target); err != nil {
				return err
			}
		}
		d.decoder = baseDec
		return nil
	}
	if frame == 0 || d.fileSize <= d.dataStart+512*1024 || d.totalFrames <= 0 {
		return resetToBase(frame)
	}
	windowStart, ok := d.findWindowStart(frame)
	if !ok || windowStart <= d.dataStart {
		return resetToBase(frame)
	}
	window := &oggSeekWindow{
		headers:   d.headerBytes,
		base:      d.reader,
		baseStart: windowStart,
		fileSize:  d.fileSize,
	}
	nextDec, err := mygovorbis.NewDecoder(window)
	if err != nil {
		return resetToBase(frame)
	}
	if err := nextDec.SetPosition(frame); err != nil {
		return resetToBase(frame)
	}
	d.decoder = nextDec
	return nil
}

func openFastOggVorbisDecoder(reader io.ReadSeeker, start int64) (mygoaudio.Decoder, error) {
	fileSize, err := reader.Seek(0, io.SeekEnd)
	if err != nil || fileSize <= start+512*1024 {
		return nil, errors.New("audio: stream too small for fast ogg seek")
	}
	// Parse the 3 Vorbis header packets (ID, comment, setup) starting at start.
	off := start
	packets := 0
	var serial uint32
	for packets < 3 && off-start < oggHeaderScanLimit && off < fileSize {
		page, ok := readOggPageMeta(reader, off)
		if !ok {
			return nil, errors.New("audio: invalid ogg header page")
		}
		if off == start {
			if page.headerType&0x02 == 0 {
				return nil, errors.New("audio: ogg page 0 missing BOS flag")
			}
			serial = page.serial
		} else if page.serial != serial {
			return nil, errors.New("audio: chained ogg streams unsupported by fast seek")
		}
		packets += page.packetCount
		off += page.size
	}
	if packets < 3 || off >= fileSize {
		return nil, errors.New("audio: incomplete vorbis headers")
	}
	dataStart := off
	if _, err := reader.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	headerBytes := make([]byte, dataStart-start)
	if _, err := io.ReadFull(reader, headerBytes); err != nil {
		return nil, err
	}
	if _, err := reader.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	baseDec, err := mygovorbis.NewDecoder(reader)
	if err != nil {
		return nil, err
	}
	if baseDec.Len() <= 0 {
		return nil, errors.New("audio: ogg length unknown")
	}
	return &fastOggVorbisDecoder{
		reader:      reader,
		headerBytes: headerBytes,
		start:       start,
		dataStart:   dataStart,
		fileSize:    fileSize,
		serial:      serial,
		sampleRate:  baseDec.SampleRate(),
		channels:    baseDec.Channels(),
		totalFrames: baseDec.Len(),
		decoder:     baseDec,
	}, nil
}
