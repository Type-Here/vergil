#!/bin/sh
# Prints the release version, after checking that the Claude Code plugin and
# the VS Code extension declare the same one. With an argument (a tag such
# as v0.1.0), also checks that it matches. v0.1.0-rc.1 is a rehearsal of
# 0.1.0: same version and files, published as a prerelease.
set -eu
cd "$(dirname "$0")/.."
version_of() { sed -n 's/^ *"version": *"\([^"]*\)".*/\1/p' "$1" | head -n 1; }
plugin=$(version_of plugin/.claude-plugin/plugin.json)
vscode=$(version_of apps/vscode/package.json)
if [ -z "$plugin" ] || [ "$plugin" != "$vscode" ]; then
  echo "version mismatch: plugin.json=$plugin, apps/vscode/package.json=$vscode" >&2
  exit 1
fi
if [ $# -gt 0 ] && [ "${1%-rc.*}" != "v$plugin" ]; then
  echo "tag $1 does not match version $plugin" >&2
  exit 1
fi
echo "$plugin"
