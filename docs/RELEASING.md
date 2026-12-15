# Releasing

OpenKara releases are managed by [release-please]. The `Release Please`
workflow runs on pushes to `main` and maintains a release PR. The release PR
updates `CHANGELOG.md`, `package.json`, `.release-please-manifest.json`, and
the annotated `version` in `mygo.config.ts`.

When the release PR is merged, release-please creates tag `vX.Y.Z` and a draft
GitHub Release. The tag push starts `release.yml`. That workflow:

1. Checks that the tag matches `mygo.config.ts`.
2. Repairs the release-please draft if GitHub left it unbound to the new tag.
   Adds [installation notes](../.github/release-notes-installation.md) with the
   [one-time upgrade guide](../website/faq.md) if the draft lacks that section.
3. Injects the Dropbox and Google OAuth client metadata into `build/oauth` so
   those files are bundled as MyGo resources.
4. Builds signed and notarized macOS apps, Windows NSIS installers and Linux
   packages for arm64 and amd64. MyGo signs the update archives and records the
   signatures in per-target manifests. It can add deltas from earlier archives.
5. Publishes the draft only after every build passes its artifact checks,
   including the release version and signature length in each manifest.
6. Renders the WinGet manifest from the published NSIS installer and opens the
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

- `MYGO_UPDATER_PRIVATE_KEY` signs MyGo update archives.
- `APPLE_CERTIFICATE_P12_BASE64` and `APPLE_CERTIFICATE_PASSWORD` provide the
  Developer ID certificate.
- `APPLE_API_KEY_BASE64`, `APPLE_API_KEY_ID`, and `APPLE_API_ISSUER` configure
  `notarytool` with an App Store Connect API key.
- `OPENKARA_GOOGLE_DRIVE_OAUTH_CLIENT_JSON`, `OPENKARA_DROPBOX_APP_KEY`, and
  `OPENKARA_DROPBOX_APP_SECRET` are bundled as OAuth client metadata.

Windows installers are unsigned because the repository has no Windows
code-signing certificate.

## Flathub

The Tauri Flatpak packaging was removed with the Rust application. A follow-up
can reintroduce it as a small MyGo/binary Flatpak manifest: no Node or Cargo
source generation is needed, but the sandbox permissions, desktop/metainfo
files, and Flathub validation need to be designed for the Go app.

[release-please]: https://github.com/googleapis/release-please
