#!/usr/bin/env bash
# Phase 0 spike: save the raw PostToolUse stdin payload, one file per call.
set -euo pipefail
payload="$(cat)"
dir="${CLAUDE_PROJECT_DIR:-$PWD}/.vergil/spike-payloads"
mkdir -p "$dir"
tool="$(printf '%s' "$payload" | jq -r '.tool_name // "unknown"')"
printf '%s\n' "$payload" | jq . > "$dir/$(date +%Y%m%dT%H%M%S%N)-${tool}.json"
exit 0
