package audio

import (
	"errors"
	"fmt"
	"io"
	"os"

	mygoaudio "github.com/egoist/mygo/audio"
)

// PCM is interleaved float32 audio. OpenKara keeps decoded media in this
// representation so original, two-stem and four-stem playback share one mixer.
type PCM struct {
	SampleRate int
	Channels   int
	Samples    []float32
}

func (p PCM) Frames() int {
	if p.Channels <= 0 {
		return 0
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
	out := PCM{SampleRate: p.SampleRate, Channels: 2, Samples: make([]float32, p.Frames()*2)}
	if p.Channels == 1 {
		for frame := 0; frame < p.Frames(); frame++ {
			sample := p.Samples[frame]
			out.Samples[frame*2] = sample
			out.Samples[frame*2+1] = sample
		}
		return out
	}
	const surroundGain = float32(0.70710678)
	for frame := 0; frame < p.Frames(); frame++ {
		base := frame * p.Channels
		left := p.Samples[base]
		right := p.Samples[base+1]
		center := func(index int) {
			if index < p.Channels {
				left += p.Samples[base+index] * surroundGain
				right += p.Samples[base+index] * surroundGain
			}
		}
		addLeft := func(index int) {
			if index < p.Channels {
				left += p.Samples[base+index] * surroundGain
			}
		}
		addRight := func(index int) {
			if index < p.Channels {
				right += p.Samples[base+index] * surroundGain
			}
		}
		switch p.Channels {
		case 3: // FL FR C
			center(2)
		case 4: // FL FR BL BR
			addLeft(2)
			addRight(3)
		case 5: // FL FR C BL BR
			center(2)
			addLeft(3)
			addRight(4)
		default: // FL FR C LFE BL BR [SL SR ...]; LFE is intentionally omitted.
			center(2)
			addLeft(4)
			addRight(5)
			for channel := 6; channel < p.Channels; channel++ {
				if channel%2 == 0 {
					addLeft(channel)
				} else {
					addRight(channel)
				}
			}
		}
		out.Samples[frame*2] = left
		out.Samples[frame*2+1] = right
	}
	return out
}

func (p PCM) frame(frame int) [2]float32 {
	if p.Channels == 1 {
		if frame < 0 || frame >= p.Frames() {
			return [2]float32{}
		}
		v := p.Samples[frame]
		return [2]float32{v, v}
	}
	if frame < 0 || frame >= p.Frames() || frame*2+1 >= len(p.Samples) {
		return [2]float32{}
	}
	return [2]float32{p.Samples[frame*2], p.Samples[frame*2+1]}
}

func validateSameTimeline(reference, other PCM, referenceName, otherName string) error {
	if reference.SampleRate != other.SampleRate {
		return fmt.Errorf("stem timeline mismatch: %s sample rate %d != %s sample rate %d", referenceName, reference.SampleRate, otherName, other.SampleRate)
	}
	if reference.Channels != other.Channels {
		return fmt.Errorf("stem timeline mismatch: %s channels %d != %s channels %d", referenceName, reference.Channels, otherName, other.Channels)
	}
	if reference.Frames() != other.Frames() {
		return fmt.Errorf("stem timeline mismatch: %s frames %d != %s frames %d", referenceName, reference.Frames(), otherName, other.Frames())
	}
	return nil
}

func decodeMyGoDecoder(decoder mygoaudio.Decoder) (PCM, error) {
	channels := decoder.Channels()
	if channels < 1 {
		return PCM{}, errors.New("audio: decoder exposes no channels")
	}
	rate := decoder.SampleRate()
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
		n -= n % decoder.Channels()
		for i := 0; i+channels <= n; i += decoder.Channels() {
			for ch := 0; ch < channels; ch++ {
				samples = append(samples, buf[i+ch])
			}
		}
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
