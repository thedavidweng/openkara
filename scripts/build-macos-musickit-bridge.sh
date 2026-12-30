#!/usr/bin/env bash
set -euo pipefail

if [ "$(uname -s)" != "Darwin" ]; then
  echo "Skipping macOS MusicKit bridge build on $(uname -s)"
  exit 0
fi

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
SRC="$ROOT_DIR/native/macos/musickit/OpenKaraMusicKit.swift"
OUT_DIR="$ROOT_DIR/build/musickit"
OUT_DYLIB="$OUT_DIR/libopenkara_musickit.dylib"
ARCH_MODE="${1:-universal}"

mkdir -p "$OUT_DIR"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

compile_slice() {
  local arch="$1"
  local out="$2"
  xcrun swiftc \
    -O \
    -emit-library \
    -parse-as-library \
    -target "${arch}-apple-macos14.0" \
    -Xlinker -install_name -Xlinker "@loader_path/libopenkara_musickit.dylib" \
    -framework Foundation \
    -framework MusicKit \
    "$SRC" \
    -o "$out"
}

case "$ARCH_MODE" in
  universal)
    compile_slice arm64 "$TMP_DIR/libopenkara_musickit_arm64.dylib"
    compile_slice x86_64 "$TMP_DIR/libopenkara_musickit_x86_64.dylib"
    lipo -create \
      "$TMP_DIR/libopenkara_musickit_arm64.dylib" \
      "$TMP_DIR/libopenkara_musickit_x86_64.dylib" \
      -output "$OUT_DYLIB"
    ;;
  arm64|x86_64)
    compile_slice "$ARCH_MODE" "$OUT_DYLIB"
    ;;
  *)
    echo "Unsupported arch mode: $ARCH_MODE (expected universal, arm64, or x86_64)" >&2
    exit 1
    ;;
esac

echo "Built $OUT_DYLIB ($(lipo -info "$OUT_DYLIB"))"
