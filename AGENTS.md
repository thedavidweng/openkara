# OpenKara

Cross-platform karaoke app written in Go with a MyGo native UI and local AI stem separation.

- Run `mise run gate` before push; never use `--no-verify` or `HK=0`. The gate checks `gofmt`, `go vet ./...`, and `go test -race -count=1 ./...`.
- Implementation code is authoritative for behavior.
- Build app artifacts with `go tool mygo build`; `mygo.config.ts` is the app version source, and release-please keeps it and `package.json` in sync.
- `website/` is the only remaining TypeScript UI. It shares the root `package.json`, `pnpm-lock.yaml`, and `pnpm-workspace.yaml`; keep the `docs:*` scripts working when changing website dependencies.
- The website demo (`website/src/AppPreview.tsx`) is the real app compiled to WebAssembly (`main_js.go`, built by `scripts/build-website-preview.sh` into `website/dist/preview/` during the Pages deploy) running on the sample library in `website/preview/sample/`. It starts loading right after the landing page mounts, not on scroll, and the poster (`website/public/img/preview/*.webp`) stays on top until the app reports its first frame, so scrolling never shows a loading state. The demo runs in the Tactile interface style. The Pages deploy shoots the posters from the preview it just built (`scripts/website-posters.mjs`, One Last Kiss paused at 1:03), so UI changes reach the site without manual steps; the committed posters only serve local development, refresh them with `node --run docs:posters` after building the site and the preview. The demo plays while in view, pauses when scrolled away, stays paused under `prefers-reduced-motion`, and the site must not link to YouTube videos.
- Browser builds use ncruces/go-sqlite3 instead of modernc.org/sqlite, skip native-only pieces (ONNX Runtime, keychain, YouTube window, startup downloads), and leave out the romanizer dictionary to cut download size. Keep `go build ./...` and `GOOS=js GOARCH=wasm go build -tags mygo_noinspector .` working.
- Dependency bumps: `vite-plus` pins its own `vite` core. When it changes, set the `vite` alias (`npm:@voidzero-dev/vite-plus-core@…`) in `pnpm-workspace.yaml` to the version in `vite-plus`'s own `dependencies`, or `vp` may refuse to start.
