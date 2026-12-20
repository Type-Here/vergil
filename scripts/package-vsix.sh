#!/bin/sh
# Packages the VS Code extension for one platform with its vergil binary.
#   scripts/package-vsix.sh <vsce-target> <binary> <out-dir>
# vsce targets: linux-x64, linux-arm64, darwin-x64, darwin-arm64, win32-x64.
set -eu
[ $# -eq 3 ] || { echo "usage: $0 <vsce-target> <binary> <out-dir>" >&2; exit 2; }
target=$1
binary=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
mkdir -p "$3"
out=$(cd "$3" && pwd)
cd "$(dirname "$0")/.."
version=$(scripts/version.sh)
ext=apps/vscode
exe=vergil
case "$target" in win32-*) exe=vergil.exe ;; esac

rm -rf "$ext/bin"
mkdir -p "$ext/bin"
cp "$binary" "$ext/bin/$exe"
chmod +x "$ext/bin/$exe"
cp LICENSE THIRD_PARTY_NOTICES.txt "$ext/"
trap 'rm -rf "$ext/bin" "$ext/LICENSE" "$ext/THIRD_PARTY_NOTICES.txt"' EXIT

(cd "$ext" && bun install --frozen-lockfile >/dev/null && bun run build >/dev/null &&
  bunx vsce package --no-dependencies --target "$target" -o "$out/vergil-$version-$target.vsix")
