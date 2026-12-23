[简体中文](./README_CN.md)

<div align="center">

<img src="./build/icon.png" alt="OpenKara app icon" width="160" height="160" />

# OpenKara

**Turn your music library into a karaoke stage.**

An open-source desktop karaoke app powered by on-device AI stem separation and synced lyrics.

[![CI](https://github.com/thedavidweng/OpenKara/actions/workflows/ci.yml/badge.svg)](https://github.com/thedavidweng/OpenKara/actions/workflows/ci.yml)
[![License: AGPL-3.0-only](https://img.shields.io/badge/License-AGPL--3.0--only-blue.svg)](./LICENSE)
![Platform](https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux-lightgrey)

</div>

---

## Demo

<div align="center">

[![OpenKara demo video](https://github.com/user-attachments/assets/33fb3c92-460c-44fb-abf7-19d8ab0977b1)](https://youtu.be/OznVDmp9igk)

</div>

---

## Why I Built This

I love singing karaoke at home, but every existing solution has its own set of problems.

The most mature option is probably [Karafun](https://www.karafun.com/), a paid service that sidesteps copyright by re-recording famous songs. That's neat, but it comes with issues:

1. Their re-recorded instrumentals inevitably sound a little different from the originals
2. Their catalog doesn't always include the niche songs I want to sing
3. I hate subscriptions

Then there's [Apple Music Sing](https://www.apple.com/ca/newsroom/2022/12/apple-introduces-apple-music-sing/), which offers on-device vocal removal for karaoke. Also neat, but Apple Music is yet another subscription, and I hate subscriptions.

To dodge the subscription trap, you could go the more traditional route: something like [OpenKJ](https://github.com/OpenKJ/OpenKJ) for playing CD+G/media+g files. But CD+G files are niche, hard to find, and have to be purchased separately.

That pretty much leaves scouring YouTube for karaoke videos of dubious origin and questionable copyright status. Not exactly a unified experience, and the song I want is missing half the time.

So my no-compromise solution was born: OpenKara uses open-source AI to separate the digital music you already own in unencrypted form, whether it's from CD rips, [Bandcamp](https://bandcamp.com/), [Qobuz](https://www.qobuz.com/), iTunes, or your local library's music service. I know there are plenty of people who, like me, prefer to buy once and own forever. OpenKara turns my existing music library into a karaoke library, so I don't have to pay for KTV, and my catalog is shaped by my own taste, not the mainstream.

## Features

- **Local Audio Import**: Use music you already own. No subscriptions, no repurchases.
- **AI Stem Separation**: Separate vocals and accompaniment on-device.
- **Streaming Playback**: Ring-buffer streaming decode with chunked cache, bandwidth-aware proxy mode for slow networks, and automatic retry with exponential backoff.
- **Streaming Sources**: Install sandboxed music sources from the built-in Source Registry.
- **Multi-Stem Online Preview**: Adjust accompaniment, lead vocals, and backing vocals independently when a source provides separate channels.
- **Pitch & Tempo Controls**: Transpose playback from -6 to +6 semitones and adjust tempo from 0.50x to 1.50x while lyrics follow the song clock.
- **Remote Repositories**: Connect Google Drive, Dropbox, or WebDAV libraries. Refresh, publish, and reauthorize without losing local state.
- **Saved Playlists & Singer Rotation**: Create playlists, assign singers with round-robin queue rotation, and filter the queue by singer.
- **Synced Lyrics**: Load timed lyrics from Online Lyrics Sources, embedded tags, or sidecar `.lrc` files.
- **Duets & Interludes**: Each singer has a color, lines sung at the same time light up together, and a bar shows how long an intro or interlude lasts. In `.lrc` files, an interlude needs a timed blank line.
- **Lyrics Romanization**: Automatic romanization for 13 languages including Mandarin, Cantonese, Japanese, Korean, and more. Per-song language override.
- **CD+G Sidecars**: Render same-name `.cdg` graphics during fullscreen playback when a track includes them.
- **AirPlay Casting**: Cast karaoke playback to AirPlay-compatible devices with audience streaming.
- **Portable Library**: Self-contained library directory that works on NAS, USB drives, and across machines.
- **Cross-Platform**: Available on macOS, Windows, and Linux.
- **4-Stem Mixer**: Individual volume control for vocals, drums, bass, and other instruments. Collapsible accompaniment slider with per-stem breakdown.
- **Dual Separation Modes**: Choose between 2-stem (vocals + accompaniment) or 4-stem (vocals + drums + bass + other). Upgrade individual songs from 2-stem to 4-stem on demand.
- **Efficient Stem Storage**: Separated stems are cached compactly to keep library storage practical.
- **Resumable Separation**: Per-chunk checkpointing means separation resumes from where it left off if the app is closed mid-process.
- **Background Completion Alerts**: A native notification when a separation finishes while OpenKara is in the background, so minutes of inference do not need watching.

## KaraFun Streaming Source

OpenKara 0.21 and later can play the KaraFun catalog through the official `karafun-quickjs` package. You need a desktop build that includes Streaming Sources. Full-length playback also requires an active KaraFun subscription. OpenKara connects to KaraFun directly, so the KaraFun desktop app is not needed.

### Set up and sign in

1. Open **Preferences → Online Sources**. Under **Streaming Sources**, select **Discover**, review the package access, and install **KaraFun**. The official Source Registry is already included.
2. Open **Installed** and enable KaraFun. New installations start disabled.
3. Open KaraFun in the catalog and choose **Sign in**. Scan the QR code, or, in OpenKara 0.29 and later, choose **Sign in with your browser** if you have no phone at hand. Sign in on the KaraFun page with your email and password, then approve the connection. OpenKara restores the session after a restart.

### Browse and sing

Search the KaraFun catalog, or browse **Playlists** and **Liked songs**. Playlists are grouped into your own setlists, charts, featured playlists, and genres. Song lists show the original key, the release year, and which songs are duets. Use the heart to add a song to your KaraFun favorites or remove it, and right-click a song to see similar ones. Your setlists are read-only here.

Press **Play** to start a song and open its lyrics. To return to the list where you left it, select the **KaraFun** button at the top left of the lyrics or press `Esc`. This source does not offer import, so playback creates no library song or playlist. Temporary files are removed when playback ends or source work stops. Songs without full playback rights are refused, including tracks for which KaraFun provides only a trial clip.

### Sing offline

OpenKara 0.29 and later can keep KaraFun songs on your computer, within the limits of your subscription. Select the download button on a song, or **Download all** on a playlist or on **Liked songs**. The **Downloaded** tab lists the songs, shows how many your account can keep, and works without a network. Searching from that tab searches only the downloaded songs.

Downloads are encrypted and stay outside your library and cloud storage. They belong to the KaraFun account that downloaded them. They stop playing when you sign out or the subscription period ends, and play again after you sign in or connect. Signing in with another account or removing the source deletes them. OpenKara reports offline plays to KaraFun the next time it connects, as the KaraFun apps do.

### Vocals, key, and tempo

The **Vocals, key and tempo** button in the playback bar opens one panel for the whole sound of a song:

- **Vocals**: each channel supplied with the song has its own level and mute control: accompaniment, backing vocals, and one or more lead vocals. The lead vocal starts muted. If you turn it up, the next song keeps that level until you quit OpenKara. In a duet, each singer has a separate control and a color in the lyrics and on the seek bar, and lines sung together light up together.
- **Key**: -6 to +6 semitones, shown as the resulting key, such as `A +2`.
- **Tempo**: 0.50x to 1.50x in 0.05x steps. Synchronized lyrics follow.

When key or tempo is changed, the button shows the current value. Loading another song resets both.

## OpenMusic Series

OpenKara is part of the **OpenMusic** series, alongside [OpenLoop](https://github.com/thedavidweng/OpenLoop).

| Project                                              | Purpose                                                                                  | Status               |
| ---------------------------------------------------- | ---------------------------------------------------------------------------------------- | -------------------- |
| OpenKara                                             | Turn local songs into karaoke tracks with on-device AI stem separation and synced lyrics | Active               |
| [OpenLoop](https://github.com/thedavidweng/OpenLoop) | Generate new music locally from prompts, lyrics, and musical parameters                  | Alpha in development |

The shared philosophy is simple: music tools should be local-first, ownership-friendly, transparent, and useful with the media and hardware you already have.

---

## Quick Start

### Install from Release

**On 0.23.1 or earlier?** Upgrade the app manually once. The new app upgrades your library in place when you open it. [Back up before upgrading](./website/faq.md).

For a new installation, download the [latest stable release](https://github.com/thedavidweng/OpenKara/releases/latest) for your platform:

| Platform              | Format                  |
| --------------------- | ----------------------- |
| macOS (Apple Silicon) | `.dmg`                  |
| macOS (Intel)         | `.dmg`                  |
| Windows               | `.exe` (NSIS installer) |
| Linux                 | `.tar.gz` / `.deb` / `.rpm` |

OpenKara requires macOS 14.0 or later on both Apple Silicon and Intel Macs. Earlier macOS versions are no longer supported.

**macOS (Homebrew):**

```bash
brew install thedavidweng/tap/openkara
```

**Windows (winget):**

```bash
winget install thedavidweng.OpenKara
```

Official macOS releases from v0.16.2 are signed with Developer ID and notarized by Apple.

**Windows SmartScreen note:** OpenKara isn't code-signed yet, so Windows may show a "Windows protected your PC" screen on first run. Click **More info**, then **Run anyway** to launch it.

On a fresh install, OpenKara will prompt you to create a Karaoke Library and start downloading the default AI model in the background.

### Build from Source

**Prerequisite:** [mise](https://mise.jdx.dev/), which installs the Go and
Node versions pinned by `mise.toml`. Node and pnpm are needed only for the
website.

```bash
git clone https://github.com/thedavidweng/OpenKara.git
cd OpenKara
mise install
go tool mygo dev
```

To bundle the official desktop OAuth app registrations into a release build, set
`OPENKARA_GOOGLE_DRIVE_OAUTH_CLIENT_JSON` or
`OPENKARA_GOOGLE_DRIVE_OAUTH_CLIENT_JSON_PATH` for Google Drive and
`OPENKARA_DROPBOX_APP_KEY` plus `OPENKARA_DROPBOX_APP_SECRET` for Dropbox
before running `node scripts/prepare-bundled-oauth-client.mjs` and `go tool mygo build`.
Dropbox sign-in uses the fixed loopback callback
`http://localhost:53682/oauth2/callback`; add that exact URI, including the
path, in the Dropbox developer console for the app.
The Dropbox app only needs `files.metadata.read`, `files.content.read`, and
`files.content.write`. Metadata read access is used to detect library files and
remote revisions, content read access downloads remote database/media/stem files,
and content write access creates folders plus uploads or deletes library files.
It does not need `account_info.read` or `files.metadata.write`.
OpenKara treats per-user refresh/access tokens as secrets and stores them in
the OS credential store; for desktop apps, an OAuth `client_secret` shipped in
the app bundle itself still cannot be treated as confidential against the end
user.

### App Icon

The checked-in `build/icon.png`, `build/icon.icns`, and `build/icon.ico` are
the application icons consumed by `mygo.config.ts`.

## AI Models

OpenKara uses custom ONNX builds of [Demucs](https://github.com/adefossez/demucs) models for stem separation. Models are maintained in a separate repository:

**[openkara-models](https://github.com/thedavidweng/openkara-models)**: Reproducible ONNX model conversion pipeline

| Model         | Description                               | Input                           | Output                              | Format          |
| ------------- | ----------------------------------------- | ------------------------------- | ----------------------------------- | --------------- |
| `htdemucs`    | Standard: Hybrid Transformer Demucs       | Stereo audio at 44.1 kHz (7.8s) | 4 stems: drums, bass, other, vocals | ONNX (opset 17) |
| `htdemucs_ft` | High Quality: Fine-tuned 4-model ensemble | Stereo audio at 44.1 kHz (7.8s) | 4 stems: drums, bass, other, vocals | ONNX (opset 17) |

On first launch, OpenKara automatically downloads the standard `openkara-models` asset pinned by the app's embedded catalog snapshot (currently generation 9) into the app data directory. Settings offers an update check that installs newer catalog generations without waiting for an app release. The current standard model is ~199.8 MiB on disk, and the optional high quality model is ~800.1 MiB. Both assets are ONNX Runtime-optimized and carry metadata used for cache invalidation. See the [openkara-models README](https://github.com/thedavidweng/openkara-models#readme) for details on the conversion pipeline.

### Installing a model by hand

The download resumes after a network failure, but a slow or restricted connection can still make it impractical. You can place the file yourself: OpenKara checks the managed model path at startup and adopts whatever is there once its SHA-256 matches the catalog pin.

1. **Settings → About → Model file** shows the exact path your build expects, including the file name for the active variant.
2. Download that file from [openkara-models releases](https://github.com/thedavidweng/openkara-models/releases).
3. Put it at that path and restart OpenKara.

A file whose digest does not match the pin is ignored and the normal download runs instead, so a partial or wrong file cannot corrupt the install.

## Tech Stack

| Layer             | Technology                                                                                | Purpose                                   |
| ----------------- | ----------------------------------------------------------------------------------------- | ----------------------------------------- |
| Desktop framework | [MyGo](https://github.com/egoist/mygo)                                                    | Go native UI, packaging, and updates      |
| Application       | [Go](https://go.dev/)                                                                     | App services and platform integration     |
| Audio             | MyGo audio packages                                                                       | Decode and playback                       |
| AI inference      | [ONNX Runtime](https://github.com/microsoft/onnxruntime), loaded without cgo              | Demucs v4 stem separation                 |
| Lyrics            | [LRCLIB](https://lrclib.net/)                                                             | Open synced lyrics API                    |
| Metadata          | [dhowden/tag](https://github.com/dhowden/tag)                                             | Audio tag reading                         |
| Database          | [SQLite](https://github.com/sqlite/sqlite) via [modernc.org/sqlite](https://gitlab.com/cznic/sqlite) | Song, lyrics, and stems cache |

## Architecture

```mermaid
flowchart TB
  subgraph UI["MyGo native UI"]
    FI["File Import & Library"]
    KP["Karaoke Player / Mixer"]
    PC["Playback Controls"]
  end

  subgraph GO["Go app services"]
    AD["Audio Decode & Playback"]
    AS["AI Stem Separation<br/>(Demucs v4 / ONNX Runtime)"]
    MR["Metadata Reader"]
    LF["Lyrics Fetcher<br/>(LRCLIB + embedded)"]
    PL["Portable Library<br/>(SQLite + media files + stems)"]
  end

  UI --> GO
  FI --> AD
  KP --> AS
  PC --> AD
  AD --> PL
  AS --> PL
  MR --> LF
  LF --> PL
```

## Supported Formats

| Format       | Import | CD+G Graphics                  | Stem Separation |
| ------------ | ------ | ------------------------------ | --------------- |
| MP3          | ✅     | Same-name `.cdg` sidecar       | ✅              |
| FLAC         | ✅     | Same-name `.cdg` sidecar       | ✅              |
| WAV          | ✅     | Same-name `.cdg` sidecar       | ✅              |
| OGG / Vorbis | ✅     | Same-name `.cdg` sidecar       | ✅              |
| AAC / M4A    | ✅     | Same-name `.cdg` sidecar       | ✅              |
| MP3+G ZIP    | ✅     | Embedded audio + `.cdg` bundle | N/A             |

OpenKara imports same-name audio + `.cdg` pairs as managed CD+G tracks, and it can also import MP3+G ZIP archives directly. Standard audio tracks are resampled to 44.1 kHz stereo for the Demucs model. Managed CD+G tracks already contain accompaniment-only audio, so they skip stem separation.

## Portable Library

OpenKara stores all data in a self-contained library directory:

```
MyKaraokeLibrary/
├── .openkara-library       # marker file
├── openkara.db             # SQLite database
├── media/                  # imported standard audio copies
│   └── {hash}.mp3
├── media-g/                # managed CD+G assets
│   ├── {hash}.mp3          # paired audio for CD+G playback
│   ├── {hash}.cdg          # paired CD+G graphics sidecar
│   └── {hash}.zip          # MP3+G ZIP archive when imported as a bundle
└── stems/                  # separated tracks for standard audio imports
    └── {hash}/
        ├── vocals.ogg
        ├── accompaniment.ogg   # 2-stem mode
        ├── drums.ogg           # 4-stem mode
        ├── bass.ogg            # 4-stem mode
        └── other.ogg           # 4-stem mode
```

All paths in the database are relative, including CD+G sidecars and MP3+G ZIP assets, so the whole library can be moved to a NAS, USB drive, or network share and opened by any OpenKara instance on any OS. Per-machine configuration (library location) is stored separately in the app data directory.

## Reporting a Bug

OpenKara writes a rolling log file (info level by default, errors always) so a
problem can be diagnosed after the fact, even when the app was double-clicked
and had no terminal attached. Logs rotate daily and the last 7 days are kept.

When filing an issue, please include your **debug info** and, if relevant,
attach the **log file**:

1. Open **Settings → About** and click **Copy debug info**. Paste the result
   into your report. It lists the app version, build SHA, OS/architecture,
   catalog generation, model and runtime status, execution provider, and the
   log-file path. (On macOS the same export is also available from
   **Help → Copy Debug Info**.)
2. Attach the current log file if the problem is reproducible.

Log file location (`<date>` is the rotation day, e.g. `2026-07-25`):

| Platform | Path                                                           |
| -------- | -------------------------------------------------------------- |
| macOS    | `~/Library/Logs/com.openkara.desktop/openkara.<date>.log`      |
| Windows  | `%LOCALAPPDATA%\com.openkara.desktop\logs\openkara.<date>.log` |
| Linux    | `~/.local/share/com.openkara.desktop/logs/openkara.<date>.log` |

## Roadmap

- **[Changelog](./CHANGELOG.md)**: Completed changes by version
- **[GitHub Project](https://github.com/users/thedavidweng/projects/2/views/1)**: Future work and prioritization

---

## Development

### Prerequisites

- Go (`mise.toml` selects the version used by CI)
- Node.js and pnpm for the website only

### Setup

```bash
mise install
go tool mygo dev
```

The app downloads its separation model into the app data directory on first use.

### Running Tests

```bash
mise run gate                # gofmt, go vet, and race-enabled Go tests
node --run docs:check        # website typecheck, after pnpm install
```

### Building

```bash
go tool mygo build
```

### CI/CD

- Pushes to `main` trigger the CI workflow ([`.github/workflows/ci.yml`](./.github/workflows/ci.yml)): Go checks, tests, and MyGo build smokes on macOS, Windows, and Linux.
- Pushing a version tag (e.g. `v0.9.0`) triggers the release workflow ([`.github/workflows/release.yml`](./.github/workflows/release.yml)): builds and attaches binaries to a GitHub Release.

## Documentation

- [Changelog](./CHANGELOG.md): Shipped changes and version notes
- [IPC Contracts](./docs/references/contracts/): Stable backend-facing interfaces
- [Product Specs](./docs/references/product/): User-facing behavior specs

## Contributing

Contributions are welcome! Please open an issue before starting major changes so we can discuss the approach.

1. Fork the repository
2. Create a feature branch (`git checkout -b feature/my-feature`)
3. Make your changes and ensure `mise run gate` passes
4. Submit a pull request

## Acknowledgments

- [Demucs](https://github.com/adefossez/demucs): AI stem separation model by Meta Research
- [openkara-models](https://github.com/thedavidweng/openkara-models): ONNX model conversion pipeline for OpenKara
- [demucs.onnx](https://github.com/sevagh/demucs.onnx): Reference for STFT/ISTFT to real-valued ONNX conversion
- [LRCLIB](https://lrclib.net): Open synced lyrics API
- [monochrome](https://github.com/monochrome-music/monochrome): Lyrics sync and LRCLIB integration reference
- [amll-ttml-db](https://github.com/amll-dev/amll-ttml-db): Community-maintained word-by-word lyrics database (CC0)
- [AMLL (Apple Music-like Lyrics)](https://github.com/amll-dev/applemusic-like-lyrics): Lyrics rendering techniques (karaoke fill, spring physics, glow effects)
- [YesPlayMusic](https://github.com/qier222/YesPlayMusic): NetEase Cloud Music sign-in, cookie session, and China Client Address
- [Kaset](https://github.com/sozercan/kaset): Public YouTube watch-page WebView playback without guest `/player` stream URLs

## License

[GNU AGPL v3.0 only](./LICENSE): Copyright (c) 2025 David Weng

See [LICENSING.md](LICENSING.md) for historical and third-party licenses.
External contributions require [CLA version 1.0](CLA.md), signed by replying
to the bot in your PR. Contributors retain copyright and permit commercial
and proprietary licensing of accepted contributions.
