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

The TypeScript boundary is:

- `src/lib/backend/types.ts` defines the domain-facing `Backend` port.
- `src/lib/backend/default-backend.ts` forwards to an explicitly configured
  backend and fails when startup did not configure one.
- `src/lib/backend/rpc-backend.ts` builds the backend from an `InvokeCommand`
  function. It does not import Tauri.
- `src/runtime/event-source.ts` defines typed runtime events.
- `src/platform/types.ts` defines `PlatformHost` capabilities.
- `src/main.tsx` is the desktop composition. It selects `tauriBackend` and
  `tauriPlatform` explicitly.
- `website/src/AppPreview.tsx` is the browser preview composition. It selects
  a browser platform and an RPC backend explicitly. The preview uses the
  existing Tauri mock internals as a test fixture. This is not production
  browser support.

The Rust boundary is:

- `src-tauri/src/app_events.rs` defines `AppEventSink` and `EventEmitter`.
  Domain code receives this port and does not know the desktop event system.
- `src-tauri/src/async_util.rs` owns the Tokio bridge needed by domain code.
- `src-tauri/src/audio/`, `cache/`, `remote/`, `separator/`, `services/`,
  `catalog/plugin.rs`, and `catalog/reveal.rs` are the enforced pure domain
  set. They must not reference `tauri::` or `tauri_plugin_`.
- `src-tauri/src/commands/`, `lib.rs`, `app_runtime.rs`, `app_menu.rs`,
  `window_shell.rs`, `source_registry_link.rs`, and `catalog/artwork.rs` are
  the outer Tauri shell.

`tests/contract/tauri-isolation-boundary.test.ts` is the automated gate.
It checks direct TypeScript imports, `tauriBackend` ownership, the static
shared-entry import graph, and the pure Rust domain set.

## Inventory & Platform Boundaries

The paths in this inventory are code evidence. Direct Tauri use in these
desktop modules is intentional. Each module supplies a capability that Tauri
itself provides, or composes that capability for the desktop host.

### TypeScript composition

- `src/lib/backend/tauri-backend.ts` binds `tauriInvoke` to
  `createRpcBackend`. It is the only owner of the exported `tauriBackend`.
- `src/main.tsx` installs that backend and the Tauri platform. Shared startup
  does not silently select Tauri.
- `website/src/AppPreview.tsx` installs a browser platform and an independent
  RPC backend. It proves UI reuse. It does not prove production Web App
  readiness.
- `src/platform/browser.ts` supplies explicit absent capabilities with `null`.
  It does not fake native support.
- `src/platform/context.tsx` uses the browser platform as the neutral default.
  Desktop startup replaces it explicitly.

### Intentional desktop-only TypeScript modules

| Module                                 | Direct Tauri capability                                                                          |
| -------------------------------------- | ------------------------------------------------------------------------------------------------ |
| `src/platform/tauri/platform.ts`       | File URLs, dialogs, window state, drag-and-drop, fullscreen windows, monitors, menus, and events |
| `src/platform/tauri/event-source.ts`   | Typed runtime events through Tauri `listen`                                                      |
| `src/platform/tauri/updater.ts`        | Update check, download, install, relaunch, and update events                                     |
| `src/lib/tauri/invoke.ts`              | The single typed IPC transport bridge                                                            |
| `src/lib/fullscreen-player.ts`         | Monitor enumeration and the secondary fullscreen window                                          |
| `src/lib/native-context-menu.ts`       | Native popup menus                                                                               |
| `src/lib/notifications.ts`             | Native notification permission and delivery                                                      |
| `src/playback/youtube-watch-native.ts` | Embedded WebView creation, placement, reparenting, and control                                   |
| `src/runtime/window-shell-runtime.ts`  | Native titlebar menu resources                                                                   |

`src/playback/youtube-transport.ts` loads `youtube-watch-native.ts` with a
dynamic import. This keeps the native embedded-WebView implementation outside
the shared static entry graph. The feature remains desktop-only.

The command factories in `src/lib/tauri/*.ts` are transport-neutral RPC client
code despite their directory name. Only `src/lib/tauri/invoke.ts` imports a
Tauri package. `createRpcBackend` can use the same factories with another
`InvokeCommand` transport.

### Rust modules

The pure domain set uses ordinary Rust inputs, domain errors, SQLite handles,
paths, streams, or `EventEmitter`. It must not use command attributes,
`AppHandle`, `State`, plugin types, or Tauri event emission. The automated
gate covers:

- `src-tauri/src/audio/`
- `src-tauri/src/cache/`
- `src-tauri/src/remote/`
- `src-tauri/src/separator/`
- `src-tauri/src/services/`
- `src-tauri/src/app_events.rs`
- `src-tauri/src/async_util.rs`
- `src-tauri/src/catalog/plugin.rs`
- `src-tauri/src/catalog/reveal.rs`

The outer shell keeps direct Tauri use for these reasons:

- `src-tauri/src/commands/` adapts IPC commands to domain operations.
- `src-tauri/src/lib.rs` registers plugins, commands, URI schemes, updater,
  single-instance behavior, window state, and deep links.
- `src-tauri/src/app_runtime.rs` composes application state, paths, windows,
  workers, and the Tauri implementation of `AppEventSink`.
- `src-tauri/src/app_menu.rs` builds the native application menu.
- `src-tauri/src/window_shell.rs` configures native window chrome, including
  the macOS bridge.
- `src-tauri/src/source_registry_link.rs` validates and receives
  `openkara://` deep links.
- `src-tauri/src/catalog/artwork.rs` serves source artwork through the
  desktop `source-art` URI scheme.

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
