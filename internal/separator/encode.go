package separator

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
)

type StemFormat int

const (
	StemFormatAuto StemFormat = iota
	StemFormatWAV
)

func resolveStemFormat(StemFormat) StemFormat              { return StemFormatWAV }
func StemOutputPath(dir, stem string, _ StemFormat) string { return filepath.Join(dir, stem+".wav") }

type stemSink struct {
	finalPath, tmpPath string
	rate, channels     int
	file               *os.File
	wavBytes           uint64
	closed             bool
}

func newWAVSink(finalPath string, rate, channels int) *stemSink {
	return &stemSink{finalPath: finalPath, tmpPath: finalPath + ".tmp", rate: rate, channels: channels}
}
func newStemSink(dir, stem string, format StemFormat) *stemSink {
	return newWAVSink(StemOutputPath(dir, stem, format), SampleRate, Channels)
}
func (s *stemSink) open() error {
	if s.file != nil {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(s.finalPath), 0o755)
	f, err := os.OpenFile(s.tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	s.file = f
	return writeWAVHeader(f, 0, s.rate, s.channels)
}
func writePCM16(w io.Writer, pcm []float32) error {
	buf := make([]byte, 2*8192)
	pos := 0
	for _, v := range pcm {
		binary.LittleEndian.PutUint16(buf[pos:pos+2], uint16(clamp16(v)))
		pos += 2
		if pos == len(buf) {
			if _, err := w.Write(buf); err != nil {
				return err
			}
			pos = 0
		}
	}
	if pos == 0 {
		return nil
	}
	_, err := w.Write(buf[:pos])
	return err
}
func (s *stemSink) Write(p []float32) error {
	if s.closed {
		return errors.New("stem writer closed")
	}
	if len(p) == 0 {
		return nil
	}
	if len(p)%s.channels != 0 {
		return errors.New("stem PCM is not frame-aligned")
	}
	if err := s.open(); err != nil {
		return err
	}
	if err := writePCM16(s.file, p); err != nil {
		return err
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
	_, err := s.file.Seek(0, io.SeekStart)
	if err == nil {
		err = writeWAVHeader(s.file, uint32(s.wavBytes), s.rate, s.channels)
	}
	if err == nil {
		err = s.file.Sync()
	}
	if closeErr := s.file.Close(); err == nil {
		err = closeErr
	}
	s.file = nil
	if err == nil {
		err = os.Rename(s.tmpPath, s.finalPath)
	}
	if err != nil {
		_ = os.Remove(s.tmpPath)
	}
	return err
}
func (s *stemSink) Discard() {
	s.closed = true
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
	_ = os.Remove(s.tmpPath)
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
	} else if x < -1 {
		x = -1
	}
	return int16(math.Round(float64(x) * 32767))
}
func WriteWAV(path string, pcm []float32, sampleRate, channels int) error {
	if channels <= 0 || len(pcm)%channels != 0 {
		return errors.New("invalid PCM for WAV writer")
	}
	sink := newWAVSink(path, sampleRate, channels)
	if err := sink.Write(pcm); err != nil {
		sink.Discard()
		return err
	}
	return sink.Close()
}
