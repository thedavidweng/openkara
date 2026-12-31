# ADR 0069 — Use a Pure Go FFT Outside macOS

Date: 2026-12-31
Status: accepted

## Context

The spectral-core models take a spectrum as input and return a spectrum. The
host does the forward and the inverse transform for each window. macOS has an
optimized FFT in the Accelerate framework. Windows and Linux have no system
FFT. A library such as FFTW needs one more native file for each target, and
its GPL license adds a term to each distribution. The application already used
a pure Go FFT there, but no record gave its cost.

## Decision

Use Accelerate on macOS. Use the radix-4 FFT in `internal/separator` on all
other targets, and on macOS when Accelerate does not load. Do not add a native
FFT library.

## Measurements

We measured on 2026-12-31 with Go 1.27, ONNX Runtime 1.32.0 and the HTDemucs
spectral-core model. One window is 343,980 stereo frames (7.8 s).

`go test ./internal/separator -run '^$' -bench STFT -benchtime 2s` gives the
time of the transform alone, for one window:

| Processor                      | FFT        | Forward | Inverse |
| ------------------------------ | ---------- | ------- | ------- |
| Intel Core i5-8279U, macOS     | Accelerate | 3.4 ms  | 3.5 ms  |
| Intel Core i5-8279U, macOS     | Go         | 11.8 ms | 14.5 ms |
| AMD EPYC 9V74, Linux CI        | Go         | 8.8 ms  | 10.6 ms |
| Intel Xeon 8573C, Windows CI   | Go         | 11.7 ms | 14.5 ms |

A full separation of 60 s of synthetic audio (16 windows) with CPU inference
gives these times for one window. They come from the `separation timings` log
line. The inverse column includes the composition of the stems.

| Processor           | FFT        | Stems | Inference | Forward | Inverse |
| ------------------- | ---------- | ----- | --------- | ------- | ------- |
| Intel Core i5-8279U | Accelerate | 2     | 2799 ms   | 7 ms    | 32 ms   |
| Intel Core i5-8279U | Accelerate | 4     | 2354 ms   | 12 ms   | 18 ms   |
| Intel Core i5-8279U | Go         | 2     | 2058 ms   | 21 ms   | 51 ms   |
| Intel Core i5-8279U | Go         | 4     | 1994 ms   | 38 ms   | 59 ms   |
| AMD EPYC 9V74       | Go         | 2     | 2390 ms   | 35 ms   | 75 ms   |
| AMD EPYC 9V74       | Go         | 4     | 2376 ms   | 53 ms   | 97 ms   |
| Intel Xeon 8573C    | Go         | 2     | 3441 ms   | 65 ms   | 110 ms  |
| Intel Xeon 8573C    | Go         | 4     | 3810 ms   | 86 ms   | 147 ms  |

The transforms take longer here than in the first table, where nothing else
runs. Each value is from one run. The inference time on one machine changed by more
than 25% between runs, and the FFT does not cause that change. Do not use these
tables to compare total times.

## Consequences

- The Go FFT takes 3.4 to 4.2 times as long as Accelerate on the same machine.
- The forward transform with the Go FFT is less than 2.5% of the inference time
  on a CPU. A faster FFT cannot give a visible improvement there.
- The pipeline runs the inverse transform at the same time as the next
  inference. In each run, composition waited for inference during almost the full
  inference time, and inference did not wait for an output buffer.
- The forward transform runs in series with inference. Its share increases on a
  fast GPU. We did not measure a Windows GPU. Measure one before you change this
  decision.
- No FFT library ships with the application, and all targets build without cgo.
