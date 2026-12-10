# Releasing

OpenKara releases are managed by [release-please]. The `Release Please`
workflow runs on pushes to `main` and maintains a release PR. The release PR
updates `CHANGELOG.md`, `package.json`, `.release-please-manifest.json`, and
the annotated `version` in `mygo.config.ts`.

When the release PR is merged, release-please creates tag `vX.Y.Z` and a draft
GitHub Release. The tag push starts `release.yml`. That workflow:

1. Checks that the tag matches `mygo.config.ts`.
2. Repairs the release-please draft if GitHub left it unbound to the new tag.
3. Injects the Dropbox and Google OAuth client metadata into `build/oauth` so
   those files are bundled as MyGo resources.
4. Builds macOS arm64/amd64 signed and notarized, Windows arm64/amd64 NSIS,
   and Linux arm64/amd64 packages with signed MyGo update manifests; MyGo adds
   deltas once an earlier MyGo full-update archive exists.
5. Builds the temporary Tauri updater bridge for existing Tauri 0.23.x macOS
   installs and uploads its `latest.json`, `.app.tar.gz`, and `.sig` assets.
6. Publishes the draft only after every build succeeds.
7. Renders the WinGet manifest from the published NSIS installer and opens the
   `microsoft/winget-pkgs` pull request when `WINGET_FORK_REPO` and
   `WINGET_PR_TOKEN` are configured.

The human release decision is merging the release PR. The GitHub Release draft
is a staging area for assets, not a second manual gate: `release.yml` publishes
plain version tags automatically after asset verification, consistently with
`draft: true` in `release-please-config.json`. Tags with a prerelease suffix
are published as prereleases and are ignored by `/releases/latest`.

`release.yml` can be dispatched manually. Its `upload` input is off by default,
so a manual run is a build-only dry run and creates no release or tag. Do not
enable it unless the checked-out commit is the intended release tag commit.

## Secrets used by release builds

- `MYGO_UPDATER_PRIVATE_KEY` signs MyGo update manifests.
- `APPLE_CERTIFICATE_P12_BASE64` and `APPLE_CERTIFICATE_PASSWORD` provide the
  Developer ID certificate.
- `APPLE_API_KEY_BASE64`, `APPLE_API_KEY_ID`, and `APPLE_API_ISSUER` configure
  `notarytool` with an App Store Connect API key.
- `TAURI_SIGNING_PRIVATE_KEY` and `TAURI_SIGNING_PRIVATE_KEY_PASSWORD` sign the
  temporary Tauri macOS bridge.
- `OPENKARA_GOOGLE_DRIVE_OAUTH_CLIENT_JSON`, `OPENKARA_DROPBOX_APP_KEY`, and
  `OPENKARA_DROPBOX_APP_SECRET` are bundled as OAuth client metadata.

Windows installers are unsigned because the repository has no Windows
code-signing certificate.

## Tauri updater bridge

Installed Tauri releases poll
`https://github.com/thedavidweng/OpenKara/releases/latest/download/latest.json`.
The bridge keeps that URL in the Tauri format but points only at macOS payloads
produced from the MyGo `.app` bundles. Windows is omitted because Tauri passes
installer flags implemented only by the Tauri NSIS template, and Linux is
omitted because Tauri expects an AppImage while MyGo does not produce one.
Those users must install the Go release manually. Delete
`scripts/build-tauri-bridge.mjs` and the bridge steps in `release.yml` once
Tauri 0.23.x installs are extinct.

## Flathub

The Tauri Flatpak packaging was removed with the Rust application. A follow-up
can reintroduce it as a small MyGo/binary Flatpak manifest: no Node or Cargo
source generation is needed, but the sandbox permissions, desktop/metainfo
files, and Flathub validation need to be designed for the Go app.

[release-please]: https://github.com/googleapis/release-please
