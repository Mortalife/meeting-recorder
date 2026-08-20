#!/usr/bin/env bash
# Downloads the ONNX Runtime shared libraries that internal/ortlib embeds into
# the executable, so the shipped binary has no external dependency.
#
# Usage: scripts/fetch-onnxruntime.sh [version]
set -euo pipefail

VERSION="${1:-1.29.0}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
LIB_DIR="$ROOT/internal/ortlib/lib"
BASE="https://github.com/microsoft/onnxruntime/releases/download/v${VERSION}"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

echo "Fetching ONNX Runtime ${VERSION}..."

mkdir -p "$LIB_DIR/linux-x64" "$LIB_DIR/win-x64"

curl -sSL -o "$work/linux.tgz" "$BASE/onnxruntime-linux-x64-${VERSION}.tgz"
tar xzf "$work/linux.tgz" -C "$work"
cp "$work/onnxruntime-linux-x64-${VERSION}/lib/libonnxruntime.so.${VERSION}" \
   "$LIB_DIR/linux-x64/libonnxruntime.so"

curl -sSL -o "$work/win.zip" "$BASE/onnxruntime-win-x64-${VERSION}.zip"
unzip -q -o "$work/win.zip" -d "$work"
cp "$work/onnxruntime-win-x64-${VERSION}/lib/onnxruntime.dll" "$LIB_DIR/win-x64/onnxruntime.dll"

echo "Installed into $LIB_DIR"
ls -la "$LIB_DIR"/*/
