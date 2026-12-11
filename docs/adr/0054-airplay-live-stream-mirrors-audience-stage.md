# ADR 0054 — AirPlay mirrors the audience stage in one continuous stream

Date: 2026-12-11
Status: accepted

## Context

AirPlay needs sound and video on a receiver. The receiver must show the same audience lyrics stage as the audience window. The old bridge started a new HLS stream for common playback operations. Each new stream made the receiver attach again, lose its place, repeat a line, or run too fast. MyGo can draw a native UI view without a window, but its video renderer is made for a finite video. AVFoundation can write live HLS only through a segmented-output delegate, and OpenKara must use purego instead of cgo.

## Decision

OpenKara renders the existing audience playback stage once, offscreen, at 1280×720 and 30 frames each second. It uses `render.Frames` with one worker. The frame callback controls the rate. The stage reads a passive mirror of the UI store. The mirror receives complete snapshots of the live store. It has no service callbacks, so it cannot erase or reload the state given to it. Pause and seek are data in one continuous stream. A pause makes silent audio and a frozen picture. A seek makes the picture and the sound jump at the next stream timestamp. The audio tap is cleared on a transport discontinuity, but the stream continues. All sound is resampled to 44.1 kHz stereo before AAC encoding.

On macOS, OpenKara writes HLS with `AVAssetWriter`, VideoToolbox H.264, AAC, and a purego Objective-C delegate. The stream root holds one initialization segment, a window of one-second media segments, and `audience-video.m3u8`. The stream starts when the native route picker first appears. There is no separate output power switch: the picker is the control, as on the old bridge, and audience mode selects content rather than power. The first stream has generation one. The generation increases when a stable external route becomes active and when the output format changes. It does not increase for pause, resume, seek, volume, lyric presentation, or audience mode changes. Route changes use a debounce and a re-arm delay, so a fast false-true flap cannot make a generation burst. `AVRoutePickerView` is the only route-selection UI. It is placed over the app button and uses the same `AVPlayer` as the HLS output.

## Consequences

- Do not restart the writer or replace the player item for ordinary playback operations. Represent them in the media timeline.
- Do not create a second lyrics renderer for AirPlay. Change the shared audience stage if its appearance must change.
- The mirror store is read-only presentation state. Do not connect its service callbacks or mutate it outside the frame-boundary snapshot application.
- The offscreen renderer cannot draw the pixels of the separate YouTube webview. AirPlay shows the shared stage surface and its empty state for YouTube until a video texture path exists.
- The fixed output format prevents format-change restarts in normal use. A future format change must start a new generation.
- macOS owns this output. Other platforms keep the AirPlay control hidden.
