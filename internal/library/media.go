package library

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/dhowden/tag"
	mygoaudio "github.com/egoist/mygo/audio"
	_ "github.com/egoist/mygo/audio/aac"
	_ "github.com/egoist/mygo/audio/flac"
	_ "github.com/egoist/mygo/audio/mp3"
	_ "github.com/egoist/mygo/audio/mp4"
	_ "github.com/egoist/mygo/audio/vorbis"
	"github.com/thedavidweng/openkara/internal/legacytext"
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
	return readMetadataReader(f, strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), "."))
}
func readMetadataBytes(b []byte, ext string) (mediaMetadata, error) {
	return readMetadataReader(bytes.NewReader(b), ext)
}
func readMetadataReader(r io.ReadSeeker, ext string) (mediaMetadata, error) {
	m := mediaMetadata{Format: ext}
	if ext == "" {
		m.Format = "bin"
	}
	if md, err := tag.ReadFrom(r); err == nil {
		text := func(value string) string { return value }
		if strings.HasPrefix(string(md.Format()), "ID3") {
			text = legacytext.Tag
		}
		m.Title, m.Artist, m.Album = sptr(text(md.Title())), sptr(text(md.Artist())), sptr(text(md.Album()))
		if pic := md.Picture(); pic != nil {
			m.CoverArt = pic.Data
		}
		m.Lyrics = text(md.Lyrics())
	}
	probeCompressedDuration(r, ext, &m)
	if size, err := r.Seek(0, io.SeekEnd); err == nil && size > 0 && m.DurationMS > 0 {
		br := uint32(uint64(size) * 8 * 1000 / uint64(m.DurationMS))
		m.BitRate = &br
	}
	return m, nil
}
func extOf(path string) string {
	e := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	if e == "" {
		return "bin"
	}
	return e
}

func probeCompressedDuration(r io.ReadSeeker, ext string, m *mediaMetadata) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return
	}
	if ext == "wav" || ext == "wave" {
		duration, sampleRate, channels, bitRate := wavProbe(r)
		if duration > 0 {
			m.DurationMS = duration
			if sampleRate > 0 {
				m.SampleRate = &sampleRate
			}
			if channels > 0 {
				m.Channels = &channels
			}
			if bitRate > 0 {
				m.BitRate = &bitRate
			}
			return
		}
		_, _ = r.Seek(0, io.SeekStart)
	}
	if dec, _, err := mygoaudio.NewDecoder(r); err == nil {
		if sr := uint32(dec.SampleRate()); sr > 0 {
			m.SampleRate = &sr
			if length := dec.Len(); length > 0 {
				m.DurationMS = length * 1000 / int64(sr)
			}
		}
		if ch := uint16(dec.Channels()); ch > 0 {
			m.Channels = &ch
		}
	}
	if m.DurationMS > 0 {
		return
	}
	_, _ = r.Seek(0, io.SeekStart)
	switch ext {
	case "aiff", "aif":
		m.DurationMS, m.SampleRate, m.Channels, m.BitRate = aiffProbe(r)
	case "m4a", "aac":
		m.DurationMS = mp4DurationProbe(r)
	case "ogg", "opus":
		m.DurationMS = oggDurationProbe(r, ext == "opus")
	}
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
		} else {
			if string(ch[:4]) == "data" {
				dataSize = size
			}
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

// The probes below are small fallbacks for formats mygo does not register
// (AIFF/Opus) and for damaged or minimal containers its decoder rejects.
func aiffProbe(r io.ReadSeeker) (durationMS int64, sampleRate *uint32, channels *uint16, bitRate *uint32) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil || string(hdr[:4]) != "FORM" || (string(hdr[8:]) != "AIFF" && string(hdr[8:]) != "AIFC") {
		return
	}
	for {
		var ch [8]byte
		if _, err := io.ReadFull(r, ch[:]); err != nil {
			return
		}
		size := int64(binary.BigEndian.Uint32(ch[4:]))
		if string(ch[:4]) != "COMM" || size < 18 {
			_, _ = r.Seek(size+size%2, io.SeekCurrent)
			continue
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(r, b); err != nil {
			return
		}
		sr := uint32(readExtended80(b[8:18]))
		frames := binary.BigEndian.Uint32(b[2:])
		if sr > 0 {
			chanv, bitv := binary.BigEndian.Uint16(b), sr*uint32(binary.BigEndian.Uint16(b))*uint32(binary.BigEndian.Uint16(b[6:]))
			sampleRate, channels, bitRate = &sr, &chanv, &bitv
			durationMS = int64(frames) * 1000 / int64(sr)
		}
		return
	}
}
func readExtended80(b []byte) float64 {
	if len(b) < 10 {
		return 0
	}
	expo, mant := int(binary.BigEndian.Uint16(b)&0x7fff), binary.BigEndian.Uint64(b[2:10])
	if expo == 0 || mant == 0 {
		return 0
	}
	return math.Ldexp(float64(mant), expo-16383-63)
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
		if b[i+4] == 0 {
			ts, dur := binary.BigEndian.Uint32(b[i+16:]), binary.BigEndian.Uint32(b[i+20:])
			if ts > 0 {
				return int64(dur) * 1000 / int64(ts)
			}
		} else if b[i+4] == 1 {
			ts, dur := binary.BigEndian.Uint32(b[i+24:]), binary.BigEndian.Uint64(b[i+28:])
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
	rate := uint64(48000)
	if !opus {
		if i := bytes.Index(b, []byte{1, 'v', 'o', 'r', 'b', 'i', 's'}); i >= 0 && i+16 <= len(b) {
			if v := binary.LittleEndian.Uint32(b[i+12:]); v > 0 {
				rate = uint64(v)
			}
		}
	}
	return int64(granule * 1000 / rate)
}
