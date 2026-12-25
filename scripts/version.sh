#!/bin/sh
# Prints the release version, after checking that the plugin manifests
# (Claude Code and Codex) and the VS Code extension declare the same one. With an argument (a tag such
# as v0.1.0), also checks that it matches. v0.1.0-rc.1 is a rehearsal of
# 0.1.0: same version and files, published as a prerelease.
set -eu
cd "$(dirname "$0")/.."
version_of() { sed -n 's/^ *"version": *"\([^"]*\)".*/\1/p' "$1" | head -n 1; }
plugin=$(version_of plugin/.claude-plugin/plugin.json)
codex=$(version_of plugin/.codex-plugin/plugin.json)
vscode=$(version_of apps/vscode/package.json)
if [ -z "$plugin" ] || [ "$plugin" != "$vscode" ] || [ "$plugin" != "$codex" ]; then
  echo "version mismatch: .claude-plugin=$plugin, .codex-plugin=$codex, apps/vscode/package.json=$vscode" >&2
  exit 1
fi
if [ $# -gt 0 ] && [ "${1%-rc.*}" != "v$plugin" ]; then
  echo "tag $1 does not match version $plugin" >&2
  exit 1
fi
echo "$plugin"
