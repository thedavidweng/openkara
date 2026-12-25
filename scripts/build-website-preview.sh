#!/usr/bin/env bash
# Builds the website preview: the OpenKara app compiled to WebAssembly plus the
# sample library it shows. Output goes to website/dist/preview, after
# "docs:build" has produced website/dist.
set -euo pipefail
cd "$(dirname "$0")/.."

out=website/dist/preview
mkdir -p "$out"
cp website/preview/index.html website/preview/worker.js website/preview/memfs.js website/preview/tar.js "$out/"
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$out/"

GOOS=js GOARCH=wasm go build -tags mygo_noinspector -trimpath \
  -ldflags="-s -w -X github.com/ncruces/go-sqlite3/driver.driverName=sqlite" \
  -o "$out/app.wasm" .

tar --sort=name --owner=0 --group=0 --mtime=@0 -C website/preview/sample -cf - library data |
  gzip -9 -n > "$out/sample.tar.gz"

ls -la "$out"
