# OpenKara

Cross-platform Tauri 2 karaoke app with React/TypeScript UI and local AI stem separation.

- Package manager: `pnpm`. Run `mise run gate` before push; never use `--no-verify` or `HK=0`.
- Implementation code is authoritative for behavior.
- Dependency bumps: `vite-plus` pins its own `vite` core and `vitest`. When it changes, set the `vite` alias (`npm:@voidzero-dev/vite-plus-core@…`) and `vitest`/`@vitest/coverage-v8` in `pnpm-workspace.yaml` to the versions in `vite-plus`'s own `dependencies`, or `vp` refuses to start.
- Tauri: npm `@tauri-apps/api` / `@tauri-apps/plugin-*` must stay on the same minor as the Rust `tauri*` crates. Dependabot ignores Tauri minor/major bumps on both sides; do them in one manual sync PR across Cargo and npm.
