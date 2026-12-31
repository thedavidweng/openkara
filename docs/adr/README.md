# Architecture Decision Records

ADRs record durable decisions. The code cannot explain these decisions alone. Each record is a short markdown file. The file has a date. The file has a number in creation order (`NNNN-kebab-title.md`).

## When to add an ADR

Add a record when a decision is:

- **load-bearing** — changing it breaks correctness, portability, or a frozen contract.
- **non-obvious** — a reader cannot reconstruct the reasoning from the code alone. For example: why a specific `ort` feature flag is pinned, why a cursor is monotonic, why two resampler caches must not be shared.

Do not add an ADR for clear code. Do not add an ADR for release history. Release history lives in `CHANGELOG.md`. Do not add an ADR for frozen IPC interfaces. Frozen IPC interfaces live in `docs/references/contracts/`.

## Format

```markdown
# ADR NNNN — <imperative title>

Date: YYYY-MM-DD
Status: accepted | superseded by NNNN | deprecated

## Context

<one paragraph: the problem and the forces that make it non-obvious>

## Decision

<one paragraph: what we chose>

## Consequences

<bullet list: what this forces on future code, and what it rules out>
```

## Writing rules

Write new ADRs in ASD-STE100 Simplified English. See `docs/agents/engineering.md`
for the rules. Use short sentences. Use active voice. Use one topic per
sentence. Use one word for one meaning.

Do not rewrite accepted ADRs. To supersede one: write a new ADR, then change
only the old ADR’s `Status` line (for example to `superseded by NNNN`). Leave
every other line of the old ADR untouched. Do not delete accepted records.

## Index

- [0001 — ADR format and scope](./0001-adr-format-and-scope.md)
- [0002 — PlaybackCoordinator serializes the control plane](./0002-playback-coordinator-serializes-control-plane.md)
- [0003 — IPC types are snake_case end-to-end](./0003-ipc-types-are-snake-case-end-to-end.md)
- [0004 — transport_generation is the monotonic transport identity](./0004-transport-generation-is-monotonic.md)
- [0005 — Realtime audio callback is lock-free](./0005-realtime-audio-callback-is-lock-free.md)
- [0006 — Multi-stem streaming uses all-or-nothing buffering](./0006-multi-stem-streaming-all-or-nothing-buffering.md)
- [0007 — Opaque generation newtypes prevent cross-space comparison](./0007-opaque-generation-newtypes.md)
- [0008 — Waveform cache is per (song_id, bucket_count), single-flight](./0008-waveform-cache-composite-key-single-flight.md)
- [0009 — Demucs stem order is vocals, drums, bass, other](./0009-demucs-stem-order.md)
- [0010 — Library sort is mixed-script, locale-aware, case-insensitive](./0010-library-sort-mixed-script.md)
- [0011 — Remote library mirror is database-first, files-lazy](./0011-remote-library-mirror-database-first.md)
- [0012 — CDG seek resets both timelines, transport_generation preserves renderer](./0012-cdg-seek-resets-both-timelines.md)
- [0013 — Use standards as product quality baselines](./0013-use-standards-as-product-quality-baselines.md)
- [0014 — Route product standards by changed surface](./0014-route-product-standards-by-changed-surface.md)
- [0015 — Lyrics acquisition uses a multi-source fallback chain](./0015-lyrics-acquisition-multi-source-fallback-chain.md) (superseded by 0026)
- [0016 — Source separation runs locally with ONNX Runtime](./0016-source-separation-runs-locally-with-onnx-runtime.md)
- [0017 — Release evidence binds publication to tested bytes](./0017-release-evidence-binds-publication-to-tested-bytes.md)
- [0018 — Remote Repository modules own complete lifecycles](./0018-remote-repository-module-ownership.md)
- [0019 — Execution provider selection uses host capability](./0019-execution-provider-selection-uses-host-capability.md)
- [0020 — Validate execution provider compatibility before separation](./0020-validate-execution-provider-compatibility.md)
- [0021 — App language is sticky after choice](./0021-app-language-is-sticky-after-choice.md)
- [0022 — Windows runtime load uses the install directory](./0022-windows-runtime-load-uses-install-directory.md)
- [0023 — Windows runtime falls back to CPU on load timeout](./0023-windows-runtime-falls-back-to-cpu-on-load-timeout.md)
- [0024 — Windows runtime load strategy](./0024-windows-runtime-load-strategy.md)
- [0025 — Windows runtimes link the MSVC CRT statically](./0025-windows-runtimes-link-msvc-crt-statically.md)
- [0026 — Put AMLL first among Online Lyrics Sources](./0026-put-amll-first-among-online-lyrics-sources.md) (superseded by 0065)
- [0027 — Upgrade Line-timed Lyrics from an Online Lyrics Source only on a confident AMLL match](./0027-upgrade-online-line-timed-lyrics-only-on-a-confident-amll-match.md) (superseded by 0065)
- [0028 — Do not depend on AGPL AMLL player packages](./0028-do-not-depend-on-agpl-amll-player-packages.md)
- [0029 — Centered lyrics use an in-house focus stage](./0029-centered-lyrics-use-in-house-focus-stage.md)
- [0030 — Focus stage owns line slots, word roman, and emphasis](./0030-focus-stage-owns-slots-word-roman-and-emphasis.md)
- [0031 — DirectML graph fusion opt-out](./0031-directml-graph-fusion-opt-out.md)
- [0032 — AGPL application license](./0032-agpl-license.md)
- [0033 — Keep Online Sources distinct from Remote Providers](./0033-keep-online-sources-distinct-from-remote-providers.md)
- [0034 — End Streaming Import at the shared import path](./0034-end-streaming-import-at-the-shared-import-path.md)
- [0035 — Send a China Client Address and do not ship UNM](./0035-send-a-china-client-address-and-do-not-ship-unm.md)
- [0036 — Play YouTube from the public watch page](./0036-play-youtube-from-the-public-watch-page.md)
- [0037 — Open NetEase sign-in in an isolated window](./0037-open-netease-sign-in-in-an-isolated-window.md)
- [0038 — Preview NetEase tracks by streaming without a library song](./0038-preview-netease-tracks-by-streaming-without-a-library-song.md)
- [0039 — Install Streaming Sources as independent trusted packages](./0039-install-streaming-sources-as-independent-trusted-packages.md) (superseded by 0041)
- [0040 — Rebase song-scoped outbox changes on publish](./0040-rebase-song-scoped-changes-on-publish.md) (amended by 0045)
- [0041 — Run Streaming Sources as sandboxed packages from user-added registries](./0041-run-streaming-sources-as-sandboxed-packages-from-user-added-registries.md)
- [0042 — Extract a Tauri-free Remote Repository core crate](./0042-extract-remote-repository-core-crate.md)
- [0043 — One license declaration for every product surface](./0043-one-license-declaration-for-every-product-surface.md)
- [0044 — Compile Streaming Sources out with a default-on Cargo feature](./0044-compile-streaming-sources-out-with-a-default-on-cargo-feature.md)
- [0045 — Verify the rebase base and limit Keep Local to the approved conflict](./0045-verify-the-rebase-base-and-limit-keep-local-to-the-approved-conflict.md)
- [0046 — Validate WebGPU output before separation](./0046-validate-webgpu-output-before-separation.md)
- [0047 — Include the official Source Registry and update its sources automatically](./0047-include-the-official-source-registry-and-update-its-sources-automatically.md)
- [0048 — Match a playable version on another source with user confirmation](./0048-match-a-playable-version-on-another-source-with-user-confirmation.md)
- [0049 — Let a Streaming Source supply lyrics for its own tracks](./0049-let-a-streaming-source-supply-lyrics-for-its-own-tracks.md) (amended by 0065)
- [0050 — Build controls from shadcn/ui on Base UI](./0050-build-controls-from-shadcn-ui-on-base-ui.md)
- [0051 — Stream multitrack preview stems from chunked containers](./0051-stream-multitrack-preview-stems-from-chunked-containers.md)
- [0052 — Isolate Tauri behind platform adapters](./0052-isolate-tauri-behind-platform-adapters.md)
- [0054 — AirPlay mirrors the audience stage in one continuous stream](./0054-airplay-live-stream-mirrors-audience-stage.md)
- [0055 — Start online songs with the lead vocal muted](./0055-start-online-songs-with-the-lead-vocal-muted.md)
- [0056 — Sing-along cues belong to the lyrics stage](./0056-sing-along-cues-belong-to-the-lyrics-stage.md)
- [0057 — Keep offline songs under the terms of the service](./0057-keep-offline-songs-under-the-terms-of-the-service.md)
- [0058 — Hold phone requests until they are separated](./0058-hold-phone-requests-until-separated.md)
- [0059 — The host chooses what guests may use](./0059-host-chooses-what-guests-may-use.md)
- [0060 — Offer lyrics styles that let singers read ahead](./0060-offer-lyrics-styles-that-let-singers-read-ahead.md)
- [0061 — Add registries from GitHub and from this computer](./0061-add-registries-from-github-and-from-this-computer.md)
- [0062 — List community sources by GitHub topic](./0062-list-community-sources-by-github-topic.md)
- [0063 — Share the core with a mobile edition in its own repository](./0063-share-the-core-with-a-mobile-edition-in-its-own-repository.md)
- [0064 — Merge library changes by item and keep the newest](./0064-merge-library-changes-by-item-and-keep-the-newest.md)
- [0065 — Choose lyrics by timing level and keep every result](./0065-choose-lyrics-by-timing-level-and-keep-every-result.md)
- [0066 — Tag songs with every language they use](./0066-tag-songs-with-every-language-they-use.md)
- [0067 — Time words on the device with optional models](./0067-time-words-on-the-device-with-optional-models.md)
- [0068 — Run Streaming Sources on moejs](./0068-run-streaming-sources-on-moejs.md)
- [0069 — Use a Pure Go FFT Outside macOS](./0069-use-a-pure-go-fft-outside-macos.md)
- [0070 — Bind One ONNX Runtime C API Version](./0070-bind-one-onnx-runtime-c-api-version.md)
- [0071 — Check the GPU on the Loudest Window](./0071-check-the-gpu-on-the-loudest-window.md)
