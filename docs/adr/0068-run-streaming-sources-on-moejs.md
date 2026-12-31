# ADR 0068 — Run Streaming Sources on moejs

Date: 2026-12-31
Status: accepted

## Context

ADR 0039 ran each source in a managed Node process. ADR 0041 moved sources to
QuickJS, inside the Rust host process. The application is now written in Go. A
C engine needs cgo or a second runtime such as WebAssembly, and OpenKara
cross-compiles without cgo. moejs is a third-party JavaScript engine in pure
Go, published by the MoeForge project under Apache-2.0. OpenKara does not
maintain it.

## Decision

Supersede the engine choice of ADR 0041. Run each source on its own moejs
runtime and event loop. Keep every other rule of ADR 0041: the host API is the
only capability, `eval` and `Function` stay off, and a source that passes a
deadline or its memory limit stops.

moejs has a fixed limit of 4096 nested calls and no stack size option. A call
past the limit throws a `RangeError`. This replaces the stack limit of ADR 0041,
and it fails only that call.

A cancelled call returns to its caller at once, but it keeps its concurrency
slot until the module code settles. Only a call that does not settle before
its deadline stops the source.

## Consequences

- No engine library ships with the application, and all targets use one engine.
- Go shares one heap between the host and the sources. The memory limit is the
  engine's own count, not an operating system boundary.
- An engine update is a dependency update. `internal/sourcehost` tests must
  prove the deadlines, the memory limit and the call limit again.
- The source protocol does not change. Packages keep the runtime kind
  `openkara-js`.
