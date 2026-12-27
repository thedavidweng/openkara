package separator

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"sync"
	"time"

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

func planarToInterleavedInto(dst, planar []float32, segment, frames int) []float32 {
	need := frames * Channels
	if cap(dst) < need {
		dst = make([]float32, need)
	} else {
		dst = dst[:need]
	}
	for f := 0; f < frames; f++ {
		dst[f*2], dst[f*2+1] = planar[f], planar[segment+f]
	}
	return dst
}

const pipelineDepth = 2

type pipelineOutput struct {
	data map[string][]float32
}

type pipelineJob struct {
	chunkIndex int
	start      int
	frames     int
	outputs    *pipelineOutput
}

type inferenceTimings struct {
	fill      time.Duration
	forward   time.Duration
	inference time.Duration
	wait      time.Duration
	err       error
}

type compositionTimings struct {
	compose    time.Duration
	overlapAdd time.Duration
	write      time.Duration
	wait       time.Duration
}

func perWindowMS(d time.Duration, windows int) float64 {
	if windows == 0 {
		return 0
	}
	return float64(d) / float64(time.Millisecond) / float64(windows)
}

func logSeparationTimings(mode model.StemMode, audioSeconds float64, windows int, total time.Duration, inference inferenceTimings, composition compositionTimings) {
	totalSeconds := total.Seconds()
	realtime := 0.0
	if totalSeconds > 0 {
		realtime = audioSeconds / totalSeconds
	}
	log.Printf("openkara: separation timings stem_mode=%s audio_s=%.1f total_s=%.2f realtime_x=%.1f windows=%d ms_per_window=%.0f inference_ms=%.0f forward_stft_ms=%.0f fill_ms=%.0f inference_wait_ms=%.0f compose_istft_ms=%.0f overlap_add_ms=%.0f stem_write_ms=%.0f compose_wait_ms=%.0f",
		mode, audioSeconds, totalSeconds, realtime, windows, perWindowMS(total, windows), perWindowMS(inference.inference, windows), perWindowMS(inference.forward, windows), perWindowMS(inference.fill, windows), perWindowMS(inference.wait, windows), perWindowMS(composition.compose, windows), perWindowMS(composition.overlapAdd, windows), perWindowMS(composition.write, windows), perWindowMS(composition.wait, windows))
}

func separatePCM(ctx context.Context, backend InferenceBackend, input PCM, mode model.StemMode, outDir string, progress func(float32)) error {
	pcm, err := NormalizePCM(input)
	if err != nil {
		return err
	}
	if pcm.Frames() == 0 {
		return fmt.Errorf("input audio is empty")
	}
	inSpecs, outSpecs := backend.TensorSpecs()
	segment, _, err := VerifySpectralInterface(inSpecs, outSpecs)
	if err != nil {
		return err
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
		writers[i] = newStemSink(outDir, n)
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
	waveBuf := make([][]float32, 4)
	interBuf := make([][]float32, 4)
	stemPlans := make([]*SpectralPlans, 4)
	for i := 0; i < 4; i++ {
		waveBuf[i] = make([]float32, timeStride)
		interBuf[i] = make([]float32, timeStride)
		stemPlans[i] = NewSpectralPlans()
	}
	premixS := make([]float32, spectralStride)
	premixT := make([]float32, timeStride)
	errs := make([]error, 4)

	freeOutputs := make(chan *pipelineOutput, pipelineDepth)
	for i := 0; i < pipelineDepth; i++ {
		freeOutputs <- &pipelineOutput{data: map[string][]float32{"spectral_out": nil, "time_out": nil}}
	}
	jobs := make(chan pipelineJob)
	stopInference := make(chan struct{})
	inferenceDone := make(chan inferenceTimings, 1)
	runStart := time.Now()

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var timings inferenceTimings
		defer func() {
			close(jobs)
			inferenceDone <- timings
		}()
		specPlan := NewSpectralPlans()
		mixBuf := make([]float32, timeStride)
		specBuf := make([]float32, spectralStride)
		inputs := map[string][]float32{"spectral": specBuf, "mix": mixBuf}
		for chunkIndex := 0; chunkIndex < chunks; chunkIndex++ {
			if err := ctx.Err(); err != nil {
				timings.err = err
				return
			}
			waitStart := time.Now()
			var outputs *pipelineOutput
			select {
			case outputs = <-freeOutputs:
			case <-stopInference:
				timings.wait += time.Since(waitStart)
				return
			case <-ctx.Done():
				timings.wait += time.Since(waitStart)
				timings.err = ctx.Err()
				return
			}
			timings.wait += time.Since(waitStart)

			start := chunkIndex * hop
			frames := min(segment, total-start)
			fillStart := time.Now()
			planarWindow(mixBuf, pcm.Samples, segment, start, frames)
			timings.fill += time.Since(fillStart)

			forwardStart := time.Now()
			var err error
			specBuf, err = specPlan.SpecInto(specBuf, mixBuf, Channels, segment)
			timings.forward += time.Since(forwardStart)
			if err != nil {
				timings.err = err
				return
			}
			inputs["spectral"] = specBuf

			inferenceStart := time.Now()
			err = backend.Run(ctx, inputs, outputs.data)
			timings.inference += time.Since(inferenceStart)
			if err != nil {
				timings.err = err
				return
			}

			job := pipelineJob{chunkIndex: chunkIndex, start: start, frames: frames, outputs: outputs}
			select {
			case jobs <- job:
			case <-stopInference:
				return
			case <-ctx.Done():
				timings.err = ctx.Err()
				return
			}
		}
	}()

	var composition compositionTimings
	var composeErr error
	composedWindows := 0
	composeAndFeed := func(job pipelineJob) error {
		sout, tout := job.outputs.data["spectral_out"], job.outputs.data["time_out"]
		if len(sout) != len(SpectralSourceOrder)*spectralStride || len(tout) != len(SpectralSourceOrder)*timeStride {
			return fmt.Errorf("backend output sizes do not match verified spectral-core interface")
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
			interBuf[s] = planarToInterleavedInto(interBuf[s], wave, segment, job.frames)
		}
		var order []int
		composeStart := time.Now()
		if mode == model.StemModeFour {
			order = []int{0, 1, 2, 3}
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
		} else {
			// Source order is drums,bass,other,vocals. Vocals compose directly;
			// accompaniment sums the other three in both linear domains before
			// one inverse transform.
			order = []int{0, 1}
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
		}
		composition.compose += time.Since(composeStart)
		for _, s := range order {
			if errs[s] != nil {
				return errs[s]
			}
		}
		for _, s := range order {
			overlapStart := time.Now()
			err := rings[s].AddChunk(job.start, job.frames, interBuf[s], window, writers[s].Write)
			composition.overlapAdd += time.Since(overlapStart)
			if err != nil {
				return err
			}
			writeStart := time.Now()
			err = rings[s].FlushFinalized(job.start, writers[s].Write)
			composition.write += time.Since(writeStart)
			if err != nil {
				return err
			}
		}
		return nil
	}

	for {
		waitStart := time.Now()
		job, ok := <-jobs
		composition.wait += time.Since(waitStart)
		if !ok {
			break
		}
		if err := ctx.Err(); err != nil {
			composeErr = err
			break
		}
		if err := composeAndFeed(job); err != nil {
			composeErr = err
			break
		}
		composedWindows++
		if progress != nil {
			progress(float32(job.chunkIndex+1) / float32(chunks))
		}
		freeOutputs <- job.outputs
	}
	close(stopInference)
	inference := <-inferenceDone
	if composeErr != nil {
		return composeErr
	}
	if inference.err != nil {
		return inference.err
	}

	writeStart := time.Now()
	for i, r := range rings {
		if err := r.FlushAll(writers[i].Write); err != nil {
			return err
		}
	}
	closeErrs := make([]error, len(writers))
	var closeWG sync.WaitGroup
	for i, w := range writers {
		closeWG.Add(1)
		go func() {
			defer closeWG.Done()
			closeErrs[i] = w.Close()
		}()
	}
	closeWG.Wait()
	for _, err := range closeErrs {
		if err != nil {
			return err
		}
	}
	composition.write += time.Since(writeStart)
	closed = true
	logSeparationTimings(mode, float64(total)/float64(max(pcm.SampleRateHz, 1)), composedWindows, time.Since(runStart), inference, composition)
	return nil
}
