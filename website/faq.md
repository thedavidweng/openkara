---
title: FAQ
description: Answers to common questions about OpenKara.
---

# FAQ

Everything you need to know before you start singing.

## Upgrading from 0.23.1 or earlier

<!-- nav: upgrade Upgrading -->

Only the app needs a one-time manual upgrade from Tauri to MyGo. **Your existing library upgrades automatically in place when the new app opens it.** No conversion tool or reimport is needed. The old in-app updater cannot make the switch. Go straight to the [latest stable release](https://github.com/thedavidweng/OpenKara/releases/latest). If it still shows 0.23.1 or lacks a package for your system, wait.

### 1. Back up before installing

Quit OpenKara on all devices. If your library is in a synced folder, pause syncing in the provider's app on every device. Leave it paused until you finish the checks in step 3.

Keep a separate copy of each complete library, including the hidden `.openkara-library` marker, `openkara.db`, media and stems. Back up cloud libraries at the source, not just the local cache. Also copy the app data folder for your account:

- macOS: `~/Library/Application Support/com.openkara.desktop`
- Windows: `%APPDATA%\com.openkara.desktop`
- Linux: `~/.local/share/com.openkara.desktop` and, if present, `~/.config/com.openkara.desktop`. If you set `XDG_DATA_HOME` or `XDG_CONFIG_HOME`, look under those directories instead.

### 2. Install without uninstalling first

If you used a package manager such as Homebrew or WinGet, upgrade through it when it offers the new build. Don't mix installation methods. For a direct download, use the same user account:

- macOS 14 or later: open the `arm64` (Apple silicon) or `amd64` (Intel) DMG and drag OpenKara into Applications.
- Windows: run the `openkara-setup` installer for `amd64` (x64) or `arm64` and use its default location, not your library.
- Linux: choose the matching `.deb`, `.rpm` or Linux `.tar.gz` for your system. If you used an AppImage, switch to one of these formats.

### 3. Open your existing library

Check the version in Settings → About. An old shortcut may still launch the previous app. If prompted, open the existing library instead of creating a new one. You may need to sign in again.

Let the upgrade finish. OpenKara saves readable embedded covers as artwork files, clears the old cover copies and waveform cache from the database, and compacts the database. Check songs, playlists, covers, lyrics, stems and settings before resuming sync. If something is missing, stop and keep your backup. To go back, restore a separate pre-upgrade copy instead of opening the upgraded database with the old app.

For later updates, use the new in-app updater when available or your original package manager.

## Getting started

<!-- nav: start Getting started -->

### What is OpenKara?

OpenKara is a free desktop app that turns songs you already own into karaoke tracks. It removes vocals, shows lyrics in time with the music, and keeps the work on your computer.

### Do I need technical knowledge to use this?

No. Most people can import music, prepare a song, and start singing without touching advanced settings.

### Which platforms are supported?

macOS, Windows, and Linux.

## Privacy & your music

<!-- nav: privacy Privacy -->

### Does it upload my music?

No. OpenKara processes audio on your computer. It may go online to look up lyrics, but your music files stay on your machine.

### Why does OpenKara keep a copy of the original audio file?

Because separation models improve over time. Keeping the original lets you upgrade to a better model or switch between 2-stem and 4-stem separation without re-importing your music.

### Can I move my library between machines?

Yes. Your karaoke library lives in one folder, so you can move it to a USB drive, NAS, or another computer.

## Features

<!-- nav: features Features -->

### Where do lyrics come from?

OpenKara first looks for timed lyrics online. It can also use lyrics embedded in your audio files or `.lrc` files stored next to the song.

### Does OpenKara support CD+G?

Yes. OpenKara supports same-name audio + `.cdg` pairs as well as MP3+G ZIP files. If one `.cdg` matches multiple selected audio files during import, OpenKara asks which track should use it.

### Can I choose how much to separate?

Yes. The default mode splits a song into vocals and accompaniment. If you want more control, the detailed mode separates drums, bass, and other instruments too. You can upgrade a song later without re-importing it.

### When does OpenKara download the AI model?

OpenKara starts downloading the default model in the background after first launch and library setup. An optional higher-quality model can be downloaded later from Settings.

## Troubleshooting

<!-- nav: trouble Troubleshooting -->

### macOS says the app is damaged or can't be opened. What do I do?

Official macOS releases from v0.16.2 are signed with Developer ID and notarized by Apple. Download the latest macOS release for your architecture from [GitHub Releases](https://github.com/thedavidweng/OpenKara/releases). If that build is blocked, report the exact macOS message and app version.

### Windows says "Windows protected your PC". What do I do?

OpenKara isn't code-signed yet, so Windows SmartScreen warns before running it. Click **More info**, then **Run anyway** to launch OpenKara. You only need to do this the first time you run a new build.

### How do I report a bug or find the logs?

Open **Settings → About** and click **Copy debug info**, then paste the result into your bug report. It includes the app version, build, OS, and the model/runtime status a maintainer needs. On macOS the same export is available from **Help → Copy Debug Info**.

OpenKara also keeps a rolling log file you can attach:

- **macOS:** `~/Library/Logs/com.openkara.desktop/openkara.<date>.log`
- **Windows:** `%LOCALAPPDATA%\com.openkara.desktop\logs\openkara.<date>.log`
- **Linux:** `~/.local/share/com.openkara.desktop/logs/openkara.<date>.log`

`<date>` is the rotation day (for example `2026-07-25`); the debug info above also prints the exact path.

## Need more detail?

<!-- nav: more More -->

- [Project README](https://github.com/thedavidweng/OpenKara/blob/main/README.md)
- [Architecture contracts](https://github.com/thedavidweng/OpenKara/blob/main/docs/references/contracts/)
- [Changelog](https://github.com/thedavidweng/OpenKara/blob/main/CHANGELOG.md)
