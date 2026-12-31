# ADR 0070 — Bind One ONNX Runtime C API Version

Date: 2026-12-31
Status: accepted

## Context

OpenKara calls ONNX Runtime without cgo. The C API is a table of function
pointers, and the Go code reads each function by its index. The compiler does
not check an index. A wrong index calls a different function. The code asked for
API 32 first, then for each older version down to 24. A test compared the
indexes with a second copy of the same numbers, so it could not find an error.

We compared the `OrtApi` struct in the headers of versions 1.24 to 1.32. Each
version only adds functions at the end. All functions that OpenKara uses are in
API 24. The last one is `CopyTensors`, at index 386.

## Decision

Request API 24 and no other version. A newer engine still supplies this table.
An older engine returns no table, and the load fails with a clear error.

Compare the indexes with the C header in the engine archive that OpenKara
installs. Then load that engine and run a small model. CI does this on macOS,
Linux and Windows.

Convert a Go pointer to `uintptr` only in the argument list of `ortAPI.call`.
The `go:uintptrescapes` directive keeps the memory alive during the call. Pin
only the tensor memory, because the engine keeps its address after the call
returns.

## Consequences

- An engine update does not change the table that the code reads.
- To use a function that is newer than API 24, increase `ortAPIVersion`. This
  also increases the oldest engine that can load.
- `TestShippedEngine` runs only when `OPENKARA_TEST_ENGINE` is set. CI must set
  it on each desktop system.
- Do not add a test that compares the indexes with numbers in this repository.
