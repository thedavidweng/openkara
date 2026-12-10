# ADR 0052 — Isolate Tauri behind platform adapters

Date: 2026-12-07
Status: accepted

## Context

OpenKara uses Tauri 2 as its supported desktop shell. The product must keep
that shell and its release behavior. At the same time, shared React code and
Rust domain code must not depend on Tauri as an application architecture.
This makes host replacement and browser reuse less costly. It does not select
GPUI, another native UI framework, a production Web App, or a server transport.

The code already had useful seams. `Backend` described domain operations.
`RuntimeEventSource` described runtime events. The website preview rendered
the real React application. Direct Tauri imports still made ownership unclear.
Some native features are also Tauri features by nature. A wrapper around every
Tauri API would add cost without adding a consumer.

## Decision

Keep Tauri as an implementation dependency. Put it behind explicit platform
composition and small desktop adapters. Do not build a second plugin system,
a general dependency-injection framework, or one-to-one wrappers for every
Tauri API.

Desktop startup explicitly supplies the Tauri backend and platform. Shared
React code talks to the `Backend` and `PlatformHost` ports; selecting no host is
not a reason to fall back to Tauri. The browser preview supplies its own RPC
backend and explicitly leaves unsupported native capabilities absent. Its
Tauri mock is a fixture, not a production browser transport.

Rust domain modules receive plain values, handles, streams and an event-sink
port. The desktop shell owns Tauri lifecycle, IPC and the event implementation.

Native windows, notifications, updates and embedded WebViews are intentionally
desktop-only. Keep deliberate lazy loading for native features such as the
embedded YouTube WebView so the shared static entry graph stays portable.
Transport-neutral RPC commands do not require a Tauri package even where the
directory name is historical.

The [architecture contract test](../../tests/contract/tauri-isolation-boundary.test.ts)
is the source of truth for the direct-import allowances, the shared entry
graphs, `tauriBackend` ownership, and the enforced pure Rust scope.

## Browser vs Native/Server Capability Matrix

This matrix records current evidence and blockers. It does not approve or
design a production Web App, a server, or a new storage engine.

| Capability                                        | Browser-local status                                                                                         | Current blocker or host requirement                                                                                             |
| ------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------- |
| UI                                                | Proven for reuse by `website/src/AppPreview.tsx`                                                             | Production data and host adapters are absent; the preview fixture is not a product backend                                      |
| Lyrics rendering                                  | Browser-local React and TypeScript code in `src/components/Lyrics/` and `src/lib/lyrics-session/`            | Lyrics data, playback position, and synchronization come from the backend                                                       |
| Lyric romanization                                | Browser-local through `src/lib/lyrics-romanizer.ts`, `src/workers/romanize.worker.ts`, and `lyric-romanizer` | The input lyrics still come from backend data                                                                                   |
| Local file selection                              | Browser file selection APIs exist, but `src/platform/browser.ts` has no dialog implementation                | The current import contract uses filesystem paths; browser `File` objects do not expose stable paths                            |
| Web Audio                                         | Browser audio APIs exist, but the application does not use them                                              | Current playback uses Rust decode, mixing, CPAL output, stem control, and AirPlay state                                         |
| Browser storage                                   | The website uses `localStorage` only for site language and theme                                             | The application library uses SQLite, filesystem identity, atomic files, and large binary data; no browser storage engine exists |
| ONNX Runtime separation                           | Not browser-local in current code                                                                            | `src-tauri/src/separator/` loads native ONNX Runtime libraries and model files                                                  |
| Native audio output and AirPlay                   | Not browser-local in current code                                                                            | CPAL output, native device control, and the AirPlay bridge require a native host                                                |
| SQLite library and filesystem access              | Not browser-local in current code                                                                            | `rusqlite`, `LibraryRoot`, absolute paths, and reveal/import behavior require a native or server filesystem                     |
| Streaming Source sandbox, auth, and proxying      | Not browser-local in current code                                                                            | The QuickJS sandbox, host network policy, credentials, and protected resource loading require a trusted native or server host   |
| Native menus, multi-window, and embedded WebViews | Not browser-local                                                                                            | These are OS and Tauri window-system capabilities                                                                               |
| Auto-updater                                      | Not browser-local as an application capability                                                               | The current updater is the Tauri desktop updater; website deployment would be a separate server concern                         |
| Deep links                                        | Not browser-local in current form                                                                            | `openkara://` registration and delivery use the Tauri deep-link plugin and OS integration                                       |

## Consequences

- New shared TypeScript code must use `Backend`, `RuntimeEventSource`,
  `PlatformHost`, or explicit composition. It must not import `@tauri-apps/*`.
- New direct Tauri imports require an explicit desktop-only reason. The
  contract-test allowlist must change in the same review as the import.
- `src/App.tsx` and `website/src/AppPreview.tsx` must keep zero static
  transitive imports of `@tauri-apps/*`. A native-only module must not become
  a static dependency of shared startup.
- New browser preview or test coverage must use typed backend/platform seams
  where possible. The existing Tauri mock fixture must not grow a new fake
  Tauri global API surface.
- A browser or other host may expose fewer capabilities. It must report those
  capabilities explicitly instead of faking native behavior.
- Pure Rust domain modules must receive ordinary inputs and return domain
  results. Tauri handles, command errors, plugin types, and desktop event
  emission belong to the outer shell.
- This decision does not authorize a production Web App, a GPUI migration, a
  server transport, WebAssembly audio migration, or a browser storage engine.
- Future host work should add an adapter for real capabilities and document
  unsupported capabilities. It should not remove desktop behavior to create
  artificial parity.
