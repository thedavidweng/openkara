# OpenKara

Cross-platform karaoke app written in Go with a MyGo native UI and local AI stem separation.

- Run `mise run gate` before push; never use `--no-verify` or `HK=0`. The gate checks `gofmt`, `go vet ./...`, and `go test -race -count=1 ./...`. CI also uses the phone page and the website demo in a real browser; run the first locally with `OPENKARA_TEST_BROWSER=1 go test ./internal/phone -run TestGuestBrowser`.
- Implementation code is authoritative for behavior.
- Build app artifacts with `go tool mygo build`; `mygo.config.ts` is the app version source, and release-please keeps it and `package.json` in sync.
- Before changing `website/`, its dependencies in the root `package.json`, the demo, `main_js.go` or anything the browser preview builds, read [website/AGENTS.md](website/AGENTS.md).
- Accessibility is part of every UI change (ADR 0013 and 0014): give controls a role, a name and their state, keep them reachable by keyboard, and run `accesstest.Check` (`internal/accesstest`) on new views. Text colors come from the theme, whose contrast `internal/ui/uikit/contrast_test.go` checks.
- Browser builds use ncruces/go-sqlite3 instead of modernc.org/sqlite, skip native-only pieces (ONNX Runtime, keychain, YouTube window, startup downloads), and leave out the romanizer dictionary to cut download size. Keep `go build ./...` and `GOOS=js GOARCH=wasm go build .` working.
