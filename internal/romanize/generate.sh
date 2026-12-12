#!/bin/sh
# Rebuilds bundle.mjs and dict/ from the pinned npm packages. Run from the
# repository root: sh internal/romanize/generate.sh
#
# lyric-romanizer is OpenKara's own romanization library — the same package
# the Rust/Tauri app bundles — so the Go port produces identical romanization.
# The kuromoji dictionary files are copied verbatim into dict/ and embedded.
set -eu

LYRIC_ROMANIZER_VERSION=0.3.1
ESBUILD_VERSION=0.25.0

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cd "$work"

npm init -y >/dev/null 2>&1
npm install "lyric-romanizer@$LYRIC_ROMANIZER_VERSION" "esbuild@$ESBUILD_VERSION" --no-audit --no-fund --silent

root="$(cd -P -- "$(dirname -- "$0")" && pwd)/.."

# The browser-less runtime cannot resolve node:module; main applies the same
# one-line patch through pnpm (patches/@romanize__korean@0.1.3.patch).
python3 - <<'PY'
from pathlib import Path
p = Path('node_modules/@romanize/korean/dist/index.js')
s = p.read_text()
s = s.replace('var B=require("node:module");', '', 1)
p.write_text(s)
PY

# Swap kuromoji's Node dictionary loader for the embedded host-hook loader.
cp "$root/gensrc/EmbeddedDictionaryLoader.js" node_modules/@sglkc/kuromoji/src/loader/EmbeddedDictionaryLoader.js
python3 - <<'PY'
from pathlib import Path
t = Path('node_modules/@sglkc/kuromoji/src/TokenizerBuilder.js')
ts = t.read_text().replace('require("./loader/NodeDictionaryLoader")', 'require("./loader/EmbeddedDictionaryLoader")')
t.write_text(ts)
PY

cp "$root/gensrc/entry.js" entry.js
npx esbuild entry.js --bundle --format=esm --platform=neutral --main-fields=module,main --outfile="$root/bundle.mjs"
cp node_modules/@sglkc/kuromoji/dict/*.dat.gz "$root/dict/"
echo "wrote $root/bundle.mjs and $root/dict/"
