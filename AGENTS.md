# OpenKara

Cross-platform karaoke app written in Go with a MyGo native UI and local AI stem separation.

- Run `mise run gate` before push; never use `--no-verify` or `HK=0`. The gate checks `gofmt`, `go vet ./...`, and `go test -race -count=1 ./...`.
- Implementation code is authoritative for behavior.
- Build app artifacts with `go tool mygo build`; `mygo.config.ts` is the app version source, and release-please keeps it and `package.json` in sync.
- `website/` is the only remaining TypeScript UI. It shares the root `package.json`, `pnpm-lock.yaml`, and `pnpm-workspace.yaml`; keep the `docs:*` scripts working when changing website dependencies.
- Dependency bumps: `vite-plus` pins its own `vite` core. When it changes, set the `vite` alias (`npm:@voidzero-dev/vite-plus-core@…`) in `pnpm-workspace.yaml` to the version in `vite-plus`'s own `dependencies`, or `vp` may refuse to start.
