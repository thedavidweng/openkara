package separator

import (
	"context"
	"fmt"

	"github.com/thedavidweng/openkara/internal/model"
)

var SpectralInputNames = []string{"spectral", "mix"}
var SpectralOutputNames = []string{"spectral_out", "time_out"}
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

func planarToInterleaved(planar []float32, segment, channels, frames int) []float32 {
	out := make([]float32, frames*channels)
	for f := 0; f < frames; f++ {
		for c := 0; c < channels; c++ {
			out[f*channels+c] = planar[c*segment+f]
		}
	}
	return out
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
	plans := NewSpectralPlans()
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
	planar := make([]float32, Channels*segment)
	spectralStride := Channels * 2 * ContractFreqs * ForwardFrames(segment)
	timeStride := Channels * segment
	for chunkIndex := 0; chunkIndex < chunks; chunkIndex++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start := chunkIndex * hop
		frames := min(segment, total-start)
		planarWindow(planar, pcm.Samples, Channels, segment, start, frames)
		spec, err := plans.Spec(planar, Channels, segment)
		if err != nil {
			return nil, err
		}
		outputs, err := backend.Run(ctx, map[string][]float32{"spectral": spec, "mix": append([]float32(nil), planar...)})
		if err != nil {
			return nil, err
		}
		sout, tout := outputs["spectral_out"], outputs["time_out"]
		if len(sout) != len(SpectralSourceOrder)*spectralStride || len(tout) != len(SpectralSourceOrder)*timeStride {
			return nil, fmt.Errorf("backend output sizes do not match verified spectral-core interface")
		}
		if mode == model.StemModeFour {
			for s := 0; s < 4; s++ {
				wave, err := plans.ISpec(sout[s*spectralStride:(s+1)*spectralStride], Channels, segment)
				if err != nil {
					return nil, err
				}
				for i := range wave {
					wave[i] += tout[s*timeStride+i]
				}
				inter := planarToInterleaved(wave, segment, Channels, frames)
				if err := rings[s].AddChunk(start, frames, inter, window, writers[s].Write); err != nil {
					return nil, err
				}
				if err := rings[s].FlushFinalized(start, writers[s].Write); err != nil {
					return nil, err
				}
			}
		} else {
			// Source order is drums,bass,other,vocals. Vocals compose directly;
			// accompaniment sums the other three in both linear domains before
			// one inverse transform.
			vocalWave, err := plans.ISpec(sout[3*spectralStride:4*spectralStride], Channels, segment)
			if err != nil {
				return nil, err
			}
			for i := range vocalWave {
				vocalWave[i] += tout[3*timeStride+i]
			}
			premixS := make([]float32, spectralStride)
			premixT := make([]float32, timeStride)
			for s := 0; s < 3; s++ {
				for i, v := range sout[s*spectralStride : (s+1)*spectralStride] {
					premixS[i] += v
				}
				for i, v := range tout[s*timeStride : (s+1)*timeStride] {
					premixT[i] += v
				}
			}
			accWave, err := plans.ISpec(premixS, Channels, segment)
			if err != nil {
				return nil, err
			}
			for i := range accWave {
				accWave[i] += premixT[i]
			}
			vocalI := planarToInterleaved(vocalWave, segment, Channels, frames)
			accI := planarToInterleaved(accWave, segment, Channels, frames)
			if err := rings[0].AddChunk(start, frames, vocalI, window, writers[0].Write); err != nil {
				return nil, err
			}
			if err := rings[0].FlushFinalized(start, writers[0].Write); err != nil {
				return nil, err
			}
			if err := rings[1].AddChunk(start, frames, accI, window, writers[1].Write); err != nil {
				return nil, err
			}
			if err := rings[1].FlushFinalized(start, writers[1].Write); err != nil {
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
