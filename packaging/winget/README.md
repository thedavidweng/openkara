# WinGet Packaging

This directory stores the repo-local source of truth for OpenKara's WinGet
submission metadata.

Final manifests are rendered by `scripts/render-winget-manifests.mjs` from the
`openkara-setup-<version>-amd64.exe` NSIS installer in the published GitHub
Release. Installer URLs use
`https://github.com/thedavidweng/OpenKara/releases/download/<tag>/<asset>`.

Bootstrap requirements for PR automation:

- A fork of `microsoft/winget-pkgs`
- A token with push access to that fork
- Repo variable `WINGET_FORK_REPO`, for example `thedavidweng/winget-pkgs`
- Repo secret `WINGET_PR_TOKEN`

After `release.yml` publishes a stable release, its winget job renders the
manifests and opens a pull request against `microsoft/winget-pkgs` when the fork
and token are configured.
