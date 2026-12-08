package library

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/dhowden/tag"
)

type mediaMetadata struct {
	Title, Artist, Album *string
	DurationMS           int64
	CoverArt             []byte
	Lyrics               string
	Format               string
	SampleRate           *uint32
	Channels             *uint16
	BitRate              *uint32
}

func sptr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func SHA256File(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	_, e = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), e
}
func SHA256Bytes(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func MediaGHash(audio, cdg []byte) string {
	h := sha256.New()
	h.Write([]byte("audio\x00"))
	h.Write(audio)
	h.Write([]byte("cdg\x00"))
	h.Write(cdg)
	return hex.EncodeToString(h.Sum(nil))
}

func readMetadata(path string) (mediaMetadata, error) {
	f, err := os.Open(path)
	if err != nil {
		return mediaMetadata{}, err
	}
	defer f.Close()
	return readMetadataReader(f, strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), "."), path)
}
func readMetadataBytes(b []byte, ext string) (mediaMetadata, error) {
	return readMetadataReader(bytes.NewReader(b), ext, "")
}
func readMetadataReader(r io.ReadSeeker, ext, path string) (mediaMetadata, error) {
	m := mediaMetadata{Format: ext}
	if ext == "" {
		m.Format = "bin"
	}
	if md, err := tag.ReadFrom(r); err == nil {
		m.Title, m.Artist, m.Album = sptr(md.Title()), sptr(md.Artist()), sptr(md.Album())
		if pic := md.Picture(); pic != nil {
			m.CoverArt = pic.Data
		}
		m.Lyrics = md.Lyrics()
	}
	if ext == "wav" || ext == "wave" {
		if _, err := r.Seek(0, io.SeekStart); err == nil {
			d, sr, ch, br := wavProbe(r)
			m.DurationMS = d
			if sr > 0 {
				m.SampleRate = &sr
			}
			if ch > 0 {
				m.Channels = &ch
			}
			if br > 0 {
				m.BitRate = &br
			}
		}
	}
	if m.DurationMS == 0 {
		probeCompressedDuration(r, ext, &m)
	}
	if path != "" {
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			br := uint32(st.Size() * 8 * 1000 / max64(m.DurationMS, 1))
			if m.DurationMS > 0 {
				m.BitRate = &br
			}
		}
	}
	return m, nil
}
func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
func wavProbe(r io.ReadSeeker) (durationMS int64, sampleRate uint32, channels uint16, bitRate uint32) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil || string(hdr[:4]) != "RIFF" || string(hdr[8:]) != "WAVE" {
		return
	}
	var dataSize uint32
	for {
		var ch [8]byte
		if _, err := io.ReadFull(r, ch[:]); err != nil {
			return
		}
		size := binary.LittleEndian.Uint32(ch[4:])
		if string(ch[:4]) == "fmt " && size >= 16 {
			b := make([]byte, size)
			if _, err := io.ReadFull(r, b); err != nil {
				return
			}
			channels = binary.LittleEndian.Uint16(b[2:])
			sampleRate = binary.LittleEndian.Uint32(b[4:])
			bitRate = binary.LittleEndian.Uint32(b[8:]) * 8
		} else if string(ch[:4]) == "data" {
			dataSize = size
			if _, err := r.Seek(int64(size+size%2), io.SeekCurrent); err != nil {
				return
			}
		} else {
			if _, err := r.Seek(int64(size+size%2), io.SeekCurrent); err != nil {
				return
			}
		}
		if dataSize > 0 && sampleRate > 0 && channels > 0 {
			break
		}
	}
	if bitRate > 0 {
		durationMS = int64(uint64(dataSize) * 8 * 1000 / uint64(bitRate))
	}
	return
}
func extOf(path string) string {
	e := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	if e == "" {
		return "bin"
	}
	return e
}

func probeCompressedDuration(r io.ReadSeeker, ext string, m *mediaMetadata) {
	_, _ = r.Seek(0, io.SeekStart)
	switch ext {
	case "mp3":
		d, sr, ch, br := mp3Probe(r)
		m.DurationMS = d
		if sr != 0 {
			m.SampleRate = &sr
		}
		if ch != 0 {
			m.Channels = &ch
		}
		if br != 0 {
			m.BitRate = &br
		}
	case "aiff", "aif":
		d, sr, ch, br := aiffProbe(r)
		m.DurationMS = d
		if sr != 0 {
			m.SampleRate = &sr
		}
		if ch != 0 {
			m.Channels = &ch
		}
		if br != 0 {
			m.BitRate = &br
		}
	case "m4a", "aac":
		m.DurationMS = mp4DurationProbe(r)
	case "ogg", "opus":
		m.DurationMS = oggDurationProbe(r, ext == "opus")
	case "flac":
		d, sr, ch, br := flacProbe(r)
		m.DurationMS = d
		if sr != 0 {
			m.SampleRate = &sr
		}
		if ch != 0 {
			m.Channels = &ch
		}
		if br != 0 {
			m.BitRate = &br
		}
	}
}

func mp3Probe(r io.ReadSeeker) (durationMS int64, sampleRate uint32, channels uint16, bitRate uint32) {
	data, err := io.ReadAll(r)
	if err != nil || len(data) < 4 {
		return
	}
	start := 0
	if len(data) >= 10 && string(data[:3]) == "ID3" {
		size := int(data[6]&0x7f)<<21 | int(data[7]&0x7f)<<14 | int(data[8]&0x7f)<<7 | int(data[9]&0x7f)
		start = 10 + size
	}
	bitrates := [2][3][16]uint32{
		{{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}, {0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 0}, {0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}},
		{{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256, 0}, {0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}, {0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}},
	}
	rates := [4][3]uint32{{11025, 12000, 8000}, {0, 0, 0}, {22050, 24000, 16000}, {44100, 48000, 32000}}
	var frames, samples int64
	var bitSum uint64
	for i := start; i+4 <= len(data); {
		h := binary.BigEndian.Uint32(data[i:])
		if h&0xffe00000 != 0xffe00000 {
			i++
			continue
		}
		ver := int((h >> 19) & 3)
		layerBits := int((h >> 17) & 3)
		bi := int((h >> 12) & 15)
		sri := int((h >> 10) & 3)
		pad := int((h >> 9) & 1)
		if ver == 1 || layerBits == 0 || bi == 0 || bi == 15 || sri == 3 {
			i++
			continue
		}
		layer := 4 - layerBits
		vidx := 0
		if ver == 3 {
			vidx = 0
		} else {
			vidx = 1
		}
		br := bitrates[vidx][layer-1][bi] * 1000
		sr := rates[ver][sri]
		if ver != 3 && layer == 1 {
			sr = rates[ver][sri]
		}
		if br == 0 || sr == 0 {
			i++
			continue
		}
		var frameLen, spf int
		if layer == 1 {
			frameLen = (12*int(br)/int(sr) + pad) * 4
			spf = 384
		} else {
			coef := 144
			spf = 1152
			if ver != 3 && layer == 3 {
				coef = 72
				spf = 576
			}
			frameLen = coef*int(br)/int(sr) + pad
		}
		if frameLen < 4 {
			i++
			continue
		}
		if sampleRate == 0 {
			sampleRate = sr
			if ((h >> 6) & 3) == 3 {
				channels = 1
			} else {
				channels = 2
			}
		}
		bitSum += uint64(br)
		frames++
		samples += int64(spf)
		i += frameLen
	}
	if frames > 0 && sampleRate > 0 {
		durationMS = samples * 1000 / int64(sampleRate)
		bitRate = uint32(bitSum / uint64(frames))
	}
	return
}

func flacProbe(r io.ReadSeeker) (durationMS int64, sampleRate uint32, channels uint16, bitRate uint32) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil || string(hdr[:]) != "fLaC" {
		return
	}
	for {
		var h [4]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return
		}
		typ := h[0] & 0x7f
		n := int(h[1])<<16 | int(h[2])<<8 | int(h[3])
		if typ != 0 || n < 34 {
			_, _ = r.Seek(int64(n), io.SeekCurrent)
		} else {
			b := make([]byte, n)
			if _, err := io.ReadFull(r, b); err != nil {
				return
			}
			x := binary.BigEndian.Uint64(append([]byte{0, 0}, b[10:18]...))
			sampleRate = uint32((x >> 44) & 0xfffff)
			channels = uint16(((x >> 41) & 7) + 1)
			total := x & 0xfffffffff
			if sampleRate > 0 {
				durationMS = int64(total * 1000 / uint64(sampleRate))
			}
			return
		}
		if h[0]&0x80 != 0 {
			return
		}
	}
}

func aiffProbe(r io.ReadSeeker) (durationMS int64, sampleRate uint32, channels uint16, bitRate uint32) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil || string(hdr[:4]) != "FORM" || string(hdr[8:]) != "AIFF" && string(hdr[8:]) != "AIFC" {
		return
	}
	for {
		var ch [8]byte
		if _, err := io.ReadFull(r, ch[:]); err != nil {
			return
		}
		size := int64(binary.BigEndian.Uint32(ch[4:]))
		if string(ch[:4]) == "COMM" && size >= 18 {
			b := make([]byte, size)
			if _, err := io.ReadFull(r, b); err != nil {
				return
			}
			channels = binary.BigEndian.Uint16(b[0:])
			frames := binary.BigEndian.Uint32(b[2:])
			bits := binary.BigEndian.Uint16(b[6:])
			sampleRate = uint32(readExtended80(b[8:18]))
			if sampleRate > 0 {
				durationMS = int64(frames) * 1000 / int64(sampleRate)
				bitRate = sampleRate * uint32(channels) * uint32(bits)
			}
			return
		}
		_, _ = r.Seek(size+size%2, io.SeekCurrent)
	}
}
func readExtended80(b []byte) float64 {
	if len(b) < 10 {
		return 0
	}
	expo := int(binary.BigEndian.Uint16(b[:2]) & 0x7fff)
	mant := binary.BigEndian.Uint64(b[2:10])
	if expo == 0 || mant == 0 {
		return 0
	}
	return float64(mant) * mathPow2(expo-16383-63)
}
func mathPow2(n int) float64 {
	if n >= 0 {
		return float64(uint64(1) << uint(min(n, 62)))
	}
	return 1 / float64(uint64(1)<<uint(min(-n, 62)))
}
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func mp4DurationProbe(r io.ReadSeeker) int64 {
	b, err := io.ReadAll(r)
	if err != nil {
		return 0
	}
	for i := 0; i+36 < len(b); i++ {
		if string(b[i:i+4]) != "mvhd" {
			continue
		}
		version := b[i+4]
		if version == 0 {
			ts := binary.BigEndian.Uint32(b[i+16:])
			dur := binary.BigEndian.Uint32(b[i+20:])
			if ts > 0 {
				return int64(dur) * 1000 / int64(ts)
			}
		} else if version == 1 && i+36 <= len(b) {
			ts := binary.BigEndian.Uint32(b[i+24:])
			dur := binary.BigEndian.Uint64(b[i+28:])
			if ts > 0 {
				return int64(dur * 1000 / uint64(ts))
			}
		}
	}
	return 0
}
func oggDurationProbe(r io.ReadSeeker, opus bool) int64 {
	b, err := io.ReadAll(r)
	if err != nil {
		return 0
	}
	var granule uint64
	for pos := 0; pos+27 <= len(b); {
		rel := bytes.Index(b[pos:], []byte("OggS"))
		if rel < 0 {
			break
		}
		start := pos + rel
		if start+27 > len(b) {
			break
		}
		segments := int(b[start+26])
		headerLen := 27 + segments
		if start+headerLen > len(b) {
			break
		}
		payloadLen := 0
		for _, segment := range b[start+27 : start+headerLen] {
			payloadLen += int(segment)
		}
		if start+headerLen+payloadLen > len(b) {
			break
		}
		if g := binary.LittleEndian.Uint64(b[start+6:]); g != ^uint64(0) {
			granule = g
		}
		pos = start + headerLen + payloadLen
	}
	if granule == 0 {
		return 0
	}
	rate := uint64(48000)
	if !opus {
		// The Vorbis identification header stores its sample rate little-endian
		// twelve bytes after the seven-byte signature.
		if i := bytes.Index(b, []byte{1, 'v', 'o', 'r', 'b', 'i', 's'}); i >= 0 && i+16 <= len(b) {
			if v := binary.LittleEndian.Uint32(b[i+12:]); v > 0 {
				rate = uint64(v)
			}
		}
	}
	return int64(granule * 1000 / rate)
}
