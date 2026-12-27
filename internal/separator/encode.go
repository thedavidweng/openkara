package separator

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"

	gxaudio "github.com/faide/goxiph/audio"
	"github.com/faide/goxiph/vorbis"
	"github.com/faide/goxiph/vorbiscomment"
)

func StemOutputPath(dir, stem string) string { return filepath.Join(dir, stem+".ogg") }

type stemSink struct {
	finalPath, tmpPath string
	rate, channels     int
	file               *os.File
	wavBytes           uint64
	closed             bool
	scratch            []byte
}

func newWAVSink(finalPath string, rate, channels int) *stemSink {
	return &stemSink{finalPath: finalPath, tmpPath: finalPath + ".tmp", rate: rate, channels: channels}
}
func newStemSink(dir, stem string) *stemSink {
	return newWAVSink(StemOutputPath(dir, stem), SampleRate, Channels)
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
func (s *stemSink) writePCM16(pcm []float32) error {
	if cap(s.scratch) < 2*8192 {
		s.scratch = make([]byte, 2*8192)
	} else {
		s.scratch = s.scratch[:2*8192]
	}
	buf := s.scratch
	pos := 0
	for _, v := range pcm {
		binary.LittleEndian.PutUint16(buf[pos:pos+2], uint16(clamp16(v)))
		pos += 2
		if pos == len(buf) {
			if _, err := s.file.Write(buf); err != nil {
				return err
			}
			pos = 0
		}
	}
	if pos == 0 {
		return nil
	}
	_, err := s.file.Write(buf[:pos])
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
	if err := s.writePCM16(p); err != nil {
		return err
	}
	s.wavBytes += uint64(len(p) * 2)
	return nil
}

func wavDiscard(r io.Reader, n uint64) error {
	_, err := io.CopyN(io.Discard, r, int64(n))
	return err
}

func readWAVPCM16Planar(path string) (sampleRate, channels int, planar [][]float32, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 256*1024)
	var riff [12]byte
	if _, err := io.ReadFull(r, riff[:]); err != nil {
		return 0, 0, nil, err
	}
	if string(riff[0:4]) != "RIFF" || string(riff[8:12]) != "WAVE" {
		return 0, 0, nil, errors.New("wav: missing RIFF/WAVE header")
	}
	haveFormat := false
	for {
		var hdr [8]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return 0, 0, nil, errors.New("wav: missing data chunk")
		}
		size := uint64(binary.LittleEndian.Uint32(hdr[4:8]))
		switch string(hdr[0:4]) {
		case "fmt ":
			if size < 16 {
				return 0, 0, nil, errors.New("wav: short fmt chunk")
			}
			var format [16]byte
			if _, err := io.ReadFull(r, format[:]); err != nil {
				return 0, 0, nil, err
			}
			if binary.LittleEndian.Uint16(format[0:2]) != 1 || binary.LittleEndian.Uint16(format[14:16]) != 16 {
				return 0, 0, nil, errors.New("wav: not 16-bit PCM")
			}
			channels = int(binary.LittleEndian.Uint16(format[2:4]))
			sampleRate = int(binary.LittleEndian.Uint32(format[4:8]))
			if channels <= 0 || sampleRate <= 0 {
				return 0, 0, nil, errors.New("wav: invalid format")
			}
			haveFormat = true
			if err := wavDiscard(r, size-16+(size&1)); err != nil {
				return 0, 0, nil, err
			}
		case "data":
			if !haveFormat {
				return 0, 0, nil, errors.New("wav: data before fmt chunk")
			}
			frameSize := channels * 2
			if size%uint64(frameSize) != 0 {
				return 0, 0, nil, errors.New("wav: PCM data is not frame-aligned")
			}
			frames64 := size / uint64(frameSize)
			if frames64 > uint64(int(^uint(0)>>1)) {
				return 0, 0, nil, errors.New("wav: PCM data is too large")
			}
			frames := int(frames64)
			planar = make([][]float32, channels)
			for channel := range planar {
				planar[channel] = make([]float32, frames)
			}
			chunkSize := 64 * 1024
			chunkSize -= chunkSize % frameSize
			if chunkSize == 0 {
				chunkSize = frameSize
			}
			buf := make([]byte, chunkSize)
			remaining := size
			frameBase := 0
			for remaining > 0 {
				n := len(buf)
				if remaining < uint64(n) {
					n = int(remaining)
				}
				if _, err := io.ReadFull(r, buf[:n]); err != nil {
					return 0, 0, nil, err
				}
				framesIn := n / frameSize
				if channels == Channels {
					left, right := planar[0], planar[1]
					for frame := 0; frame < framesIn; frame++ {
						base := frame * frameSize
						dst := frameBase + frame
						left[dst] = float32(int16(binary.LittleEndian.Uint16(buf[base:]))) / (1 << 15)
						right[dst] = float32(int16(binary.LittleEndian.Uint16(buf[base+2:]))) / (1 << 15)
					}
				} else {
					for frame := 0; frame < framesIn; frame++ {
						base := frame * frameSize
						dst := frameBase + frame
						for channel := 0; channel < channels; channel++ {
							planar[channel][dst] = float32(int16(binary.LittleEndian.Uint16(buf[base+channel*2:]))) / (1 << 15)
						}
					}
				}
				frameBase += framesIn
				remaining -= uint64(n)
			}
			return sampleRate, channels, planar, nil
		default:
			if err := wavDiscard(r, size+(size&1)); err != nil {
				return 0, 0, nil, err
			}
		}
	}
}

// encodeOggFromWAV transcodes the streaming PCM16 scratch file to the final
// Vorbis artifact. The encoder is whole-stream/two-pass; keeping the scratch
// file avoids holding every stem in memory while inference is still running.
func encodeOggFromWAV(wavPath, outPath string) error {
	sampleRate, channels, planar, err := readWAVPCM16Planar(wavPath)
	if err != nil {
		return err
	}
	encoder, err := vorbis.NewEncoder(gxaudio.Format{SampleRate: sampleRate, Channels: channels}, vorbiscomment.Tags{}, vorbis.EncoderOptions{Quality: 9})
	if err != nil {
		return err
	}
	encodeTmp := outPath + ".encode.tmp"
	_ = os.Remove(encodeTmp)
	out, err := os.OpenFile(encodeTmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	buffered := bufio.NewWriterSize(out, 256*1024)
	encodeErr := encoder.Encode(buffered, planar, 1)
	var flushErr, syncErr error
	if encodeErr == nil {
		flushErr = buffered.Flush()
	}
	if encodeErr == nil && flushErr == nil {
		syncErr = out.Sync()
	}
	closeErr := out.Close()
	if encodeErr != nil {
		_ = os.Remove(encodeTmp)
		return encodeErr
	}
	if flushErr != nil {
		_ = os.Remove(encodeTmp)
		return flushErr
	}
	if syncErr != nil {
		_ = os.Remove(encodeTmp)
		return syncErr
	}
	if closeErr != nil {
		_ = os.Remove(encodeTmp)
		return closeErr
	}
	if err := os.Rename(encodeTmp, outPath); err != nil {
		_ = os.Remove(encodeTmp)
		return err
	}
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
		err = encodeOggFromWAV(s.tmpPath, s.finalPath)
	}
	if err == nil {
		_ = os.Remove(s.tmpPath)
	} else {
		_ = os.Remove(s.tmpPath)
		_ = os.Remove(s.finalPath + ".encode.tmp")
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
	_ = os.Remove(s.finalPath + ".encode.tmp")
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
	y := x * 32767
	if y < 0 {
		return int16(y - 0.5)
	}
	return int16(y + 0.5)
}
