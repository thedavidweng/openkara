# ADR 0071 — Check the GPU on the Loudest Window

Date: 2026-12-31
Status: accepted

## Context

ADR 0046 compares WebGPU output with CPU output before a GPU separates a song.
The change from Rust to Go lost this check, and no test failed. ADR 0046 also
does not say which window to compare. Many songs start with silence. Silence
gives small output values, so a broken GPU can pass.

## Decision

Keep ADR 0046 and its limit of 0.001. Divide the song into windows that do not
overlap, and compare the one with the most energy. Do not accept a GPU on
silence.

Save a result only when it describes the GPU. Save nothing when the adapter is
unknown, the audio is silent, the user cancels before both inferences end, or an
update replaces the model while the sessions open. A later update has no
effect, because the result stays with the digest of the model that was checked.

## Measurements

We ran the check on 2026-12-31 on a macOS CI machine with a virtual Apple M1
GPU, the HTDemucs spectral-core model and one synthetic window. The maximum
absolute error was 0.000168. The first check took 25.3 s, which includes the
time to open both sessions.

ADR 0046 has the results from physical GPUs: 0.000789 on Apple M3, 0.000795 on
GTX 965M, and 1.513075 on the broken HD 530 driver.

The Windows CI machine has no WebGPU device. It used the CPU and reported the
reason. We did not run the Go version of the check on a physical Windows GPU.

## Consequences

- `gpu_gate_test.go` must cover a wrong value, a non-finite value and each case
  that saves nothing. A future rewrite must keep these tests.
- The first separation after a driver, engine, plugin or model change takes
  longer.
- The limit is close to the results of good GPUs. A new model can need a new
  measurement of the limit.
