# ADR 0063 — Share the core with a mobile edition in its own repository

Date: 2026-12-28
Status: accepted

## Context

OpenKara needs a mobile edition that can host a karaoke session without a
computer. A fix in playback, lyrics or remote libraries must reach both
editions without a second implementation. The mobile edition needs its own
license, release schedule and store builds. Go refuses imports of `internal/`
packages from a module whose path is outside the parent path. A test on this
date showed that a module named `github.com/thedavidweng/openkara/mobile`
can import them from another repository, and that one named
`github.com/thedavidweng/openkara-mobile` cannot.

## Decision

Keep the shared code in this repository. The mobile edition lives in its own
repository, uses the module path `github.com/thedavidweng/openkara/mobile`, and
requires a released version of this module.

Shared: the backend services, the lyrics stage and the basic controls. Each
edition owns its navigation, screens and choice of services.

Three couplings must go first, with no change in desktop behavior:

- `library` imports `separator` for the stem store types.
- `app.NewRuntime` always builds every service.
- `ui/state.Store` mixes playback and lyrics state with desktop windows,
  separation and source state.

## Consequences

- Shared packages stay in `internal/`, so other projects get no public API to
  depend on.
- Do not rename the mobile module to match its repository name. The build stops.
- CI here must also build the mobile edition, because a change to a shared
  package can break it.
- New shared code must not import desktop windows or the desktop state.
