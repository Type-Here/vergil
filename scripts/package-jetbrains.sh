#!/bin/sh
# Packages the JetBrains plugin for one platform with its vergil binary.
#   scripts/package-jetbrains.sh <target> <binary> <out-dir> [gradle options]
# Targets as for the VSIX: linux-x64, linux-arm64, darwin-x64, darwin-arm64, win32-x64.
set -eu
[ $# -ge 3 ] || { echo "usage: $0 <target> <binary> <out-dir> [gradle options]" >&2; exit 2; }
target=$1
binary=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
[ -f "$binary" ] || { echo "no such file: $binary" >&2; exit 1; }
mkdir -p "$3"
out=$(cd "$3" && pwd)
shift 3
cd "$(dirname "$0")/.."
version=$(scripts/version.sh)
(cd apps/jetbrains && ./gradlew --console=plain -q buildPlugin "-PvergilBinary=$binary" "-PvergilTarget=$target" "$@")
cp "apps/jetbrains/build/distributions/vergil-jetbrains-$version-$target.zip" "$out/"
