package audio

import (
	"errors"
	"io"
	"os"

	mygoaudio "github.com/egoist/mygo/audio"
)

// PCM is interleaved float32 audio. DeclaredFrames carries stream metadata
// when Samples is intentionally empty.
type PCM struct {
	SampleRate     int
	Channels       int
	Samples        []float32
	DeclaredFrames int64
}

func (p PCM) Frames() int {
	if p.Channels <= 0 {
		return 0
	}
	if len(p.Samples) == 0 && p.DeclaredFrames > 0 {
		return int(p.DeclaredFrames)
	}
	return len(p.Samples) / p.Channels
}

func (p PCM) DurationMS() uint64 {
	if p.SampleRate <= 0 {
		return 0
	}
	return uint64(p.Frames()) * 1000 / uint64(p.SampleRate)
}

func (p PCM) Validate() error {
	if p.SampleRate <= 0 {
		return errors.New("audio: sample rate must be positive")
	}
	if p.Channels <= 0 {
		return errors.New("audio: channel count must be positive")
	}
	if len(p.Samples)%p.Channels != 0 {
		return errors.New("audio: PCM samples are not frame-aligned")
	}
	return nil
}

func (p PCM) Stereo() PCM {
	if p.Channels == 2 {
		return p
	}
	if len(p.Samples) == 0 {
		return PCM{SampleRate: p.SampleRate, Channels: 2, DeclaredFrames: p.DeclaredFrames}
	}
	out := PCM{SampleRate: p.SampleRate, Channels: 2, Samples: make([]float32, p.Frames()*2)}
	for frame := 0; frame < p.Frames(); frame++ {
		mixed := stereoFrameFromSamples(p.Samples[frame*p.Channels : (frame+1)*p.Channels])
		out.Samples[frame*2], out.Samples[frame*2+1] = mixed[0], mixed[1]
	}
	return out
}

func decodeMyGoDecoder(decoder mygoaudio.Decoder) (PCM, error) {
	channels, rate := decoder.Channels(), decoder.SampleRate()
	if channels < 1 {
		return PCM{}, errors.New("audio: decoder exposes no channels")
	}
	if rate <= 0 {
		return PCM{}, errors.New("audio: decoder exposes no positive sample rate")
	}
	buf := make([]float32, 8192/channels*channels)
	samples := make([]float32, 0)
	if length := decoder.Len(); length > 0 && length < 1<<28 {
		samples = make([]float32, 0, int(length)*channels)
	}
	for {
		n, err := decoder.Read(buf)
		n -= n % channels
		samples = append(samples, buf[:n]...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return PCM{}, err
		}
		if n == 0 {
			return PCM{}, io.ErrNoProgress
		}
	}
	pcm := PCM{SampleRate: rate, Channels: channels, Samples: samples}
	if err := pcm.Validate(); err != nil {
		return PCM{}, err
	}
	return pcm, nil
}

func DecodeReadSeeker(reader io.ReadSeeker) (PCM, string, error) {
	decoder, format, err := mygoaudio.NewDecoder(reader)
	if err != nil {
		return PCM{}, format, err
	}
	pcm, err := decodeMyGoDecoder(decoder)
	return pcm, format, err
}

func DecodeFile(path string) (PCM, error) {
	file, err := os.Open(path)
	if err != nil {
		return PCM{}, err
	}
	defer file.Close()
	pcm, _, err := DecodeReadSeeker(file)
	return pcm, err
}
