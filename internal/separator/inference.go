package separator

import (
	"context"
	"fmt"
	"sync"

	"github.com/thedavidweng/openkara/internal/model"
)

var SpectralSourceOrder = []string{"drums", "bass", "other", "vocals"}

func VerifySpectralInterface(inputs, outputs []TensorSpec) (segmentFrames, spectralFrames int, err error) {
	if len(inputs) != 2 || len(outputs) != 2 || inputs[0].Name != "spectral" || inputs[1].Name != "mix" || outputs[0].Name != "spectral_out" || outputs[1].Name != "time_out" {
		return 0, 0, fmt.Errorf("spectral-core tensor names must be [spectral mix] -> [spectral_out time_out]")
	}
	if len(inputs[0].Dims) != 5 || len(inputs[1].Dims) != 3 || len(outputs[0].Dims) != 6 || len(outputs[1].Dims) != 4 {
		return 0, 0, fmt.Errorf("spectral-core tensor ranks do not match the contract")
	}
	sd, md := inputs[0].Dims, inputs[1].Dims
	if sd[0] != 1 || sd[1] != Channels || sd[2] != 2 || sd[3] != ContractFreqs || md[0] != 1 || md[1] != Channels {
		return 0, 0, fmt.Errorf("spectral-core input shapes do not match the contract")
	}
	segmentFrames = int(md[2])
	sf := int(sd[4])
	if segmentFrames <= 0 || sf <= 0 || sf != ForwardFrames(segmentFrames) {
		return 0, 0, fmt.Errorf("spectral frame count does not match mix segment length")
	}
	expectedS := []int64{1, int64(len(SpectralSourceOrder)), Channels, 2, ContractFreqs, int64(sf)}
	expectedT := []int64{1, int64(len(SpectralSourceOrder)), Channels, int64(segmentFrames)}
	for i := range expectedS {
		if outputs[0].Dims[i] != expectedS[i] {
			return 0, 0, fmt.Errorf("spectral_out shape does not match contract")
		}
	}
	for i := range expectedT {
		if outputs[1].Dims[i] != expectedT[i] {
			return 0, 0, fmt.Errorf("time_out shape does not match contract")
		}
	}
	return segmentFrames, sf, nil
}

func planarToInterleavedInto(dst, planar []float32, segment, channels, frames int) []float32 {
	need := frames * channels
	if cap(dst) < need {
		dst = make([]float32, need)
	} else {
		dst = dst[:need]
	}
	for f := 0; f < frames; f++ {
		for c := 0; c < channels; c++ {
			dst[f*channels+c] = planar[c*segment+f]
		}
	}
	return dst
}

type separationResult struct {
	Paths  map[string]string
	Frames int
}

func separatePCM(ctx context.Context, backend InferenceBackend, input PCM, mode model.StemMode, outDir string, format StemFormat, progress func(float32)) (*separationResult, error) {
	pcm, err := NormalizePCM(input)
	if err != nil {
		return nil, err
	}
	if pcm.Frames() == 0 {
		return nil, fmt.Errorf("input audio is empty")
	}
	inSpecs, outSpecs := backend.TensorSpecs()
	segment, _, err := VerifySpectralInterface(inSpecs, outSpecs)
	if err != nil {
		return nil, err
	}
	total := pcm.Frames()
	hop, chunks := ChunkSchedule(total, segment)
	window := OLAHannWindow(segment)
	stemNames := []string{"drums", "bass", "other", "vocals"}
	if mode == model.StemModeTwo {
		stemNames = []string{"vocals", "accompaniment"}
	}
	rings := make([]*OlaRing, len(stemNames))
	writers := make([]*stemSink, len(stemNames))
	for i, n := range stemNames {
		rings[i] = NewOlaRing(Channels, segment, hop, total)
		writers[i] = newStemSink(outDir, n, format)
	}
	closed := false
	defer func() {
		if !closed {
			for _, w := range writers {
				w.Discard()
			}
		}
	}()
	spectralStride := Channels * 2 * ContractFreqs * ForwardFrames(segment)
	timeStride := Channels * segment
	mixBuf := make([]float32, timeStride)
	specBuf := make([]float32, spectralStride)
	waveBuf := make([][]float32, 4)
	interBuf := make([][]float32, 4)
	stemPlans := make([]*SpectralPlans, 4)
	for i := 0; i < 4; i++ {
		waveBuf[i] = make([]float32, timeStride)
		interBuf[i] = make([]float32, timeStride)
		stemPlans[i] = NewSpectralPlans()
	}
	specPlan := NewSpectralPlans()
	premixS := make([]float32, spectralStride)
	premixT := make([]float32, timeStride)
	inputs := map[string][]float32{"spectral": specBuf, "mix": mixBuf}
	errs := make([]error, 4)

	for chunkIndex := 0; chunkIndex < chunks; chunkIndex++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start := chunkIndex * hop
		frames := min(segment, total-start)
		planarWindow(mixBuf, pcm.Samples, Channels, segment, start, frames)
		var err error
		specBuf, err = specPlan.SpecInto(specBuf, mixBuf, Channels, segment)
		if err != nil {
			return nil, err
		}
		outputs, err := backend.Run(ctx, inputs)
		if err != nil {
			return nil, err
		}
		sout, tout := outputs["spectral_out"], outputs["time_out"]
		if len(sout) != len(SpectralSourceOrder)*spectralStride || len(tout) != len(SpectralSourceOrder)*timeStride {
			return nil, fmt.Errorf("backend output sizes do not match verified spectral-core interface")
		}

		reconstruct := func(s int, spectral, timed []float32) {
			wave, err := stemPlans[s].ISpecInto(waveBuf[s], spectral, Channels, segment)
			if err != nil {
				errs[s] = err
				return
			}
			waveBuf[s] = wave
			for i := range wave {
				wave[i] += timed[i]
			}
			interBuf[s] = planarToInterleavedInto(interBuf[s], wave, segment, Channels, frames)
		}
		flush := func(order []int) error {
			for _, s := range order {
				if errs[s] != nil {
					return errs[s]
				}
			}
			for _, s := range order {
				if err := rings[s].AddChunk(start, frames, interBuf[s], window, writers[s].Write); err != nil {
					return err
				}
				if err := rings[s].FlushFinalized(start, writers[s].Write); err != nil {
					return err
				}
			}
			return nil
		}

		if mode == model.StemModeFour {
			var wg sync.WaitGroup
			for s := 1; s < 4; s++ {
				wg.Add(1)
				go func(s int) {
					defer wg.Done()
					reconstruct(s, sout[s*spectralStride:(s+1)*spectralStride], tout[s*timeStride:(s+1)*timeStride])
				}(s)
			}
			reconstruct(0, sout[:spectralStride], tout[:timeStride])
			wg.Wait()
			if err := flush([]int{0, 1, 2, 3}); err != nil {
				return nil, err
			}
		} else {
			// Source order is drums,bass,other,vocals. Vocals compose directly;
			// accompaniment sums the other three in both linear domains before
			// one inverse transform.
			clear(premixS)
			clear(premixT)
			for s := 0; s < 3; s++ {
				for i, v := range sout[s*spectralStride : (s+1)*spectralStride] {
					premixS[i] += v
				}
				for i, v := range tout[s*timeStride : (s+1)*timeStride] {
					premixT[i] += v
				}
			}
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				reconstruct(0, sout[3*spectralStride:4*spectralStride], tout[3*timeStride:4*timeStride])
			}()
			reconstruct(1, premixS, premixT)
			wg.Wait()
			if err := flush([]int{0, 1}); err != nil {
				return nil, err
			}
		}
		if progress != nil {
			progress(float32(chunkIndex+1) / float32(chunks))
		}
	}
	for i, r := range rings {
		if err := r.FlushAll(writers[i].Write); err != nil {
			return nil, err
		}
	}
	paths := map[string]string{}
	for i, w := range writers {
		if err := w.Close(); err != nil {
			return nil, err
		}
		paths[stemNames[i]] = StemOutputPath(outDir, stemNames[i], format)
	}
	closed = true
	return &separationResult{Paths: paths, Frames: total}, nil
}
