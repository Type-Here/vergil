#!/usr/bin/env bash
# Phase 0 spike: compare logged edits with annotate calls in a project.
set -euo pipefail
dir="${1:-$PWD}/.vergil"
edits=$(ls "$dir/spike-payloads" 2>/dev/null | wc -l)
calls=$(ls "$dir/spike-calls" 2>/dev/null | wc -l)
errors=$(grep -l '"error"' "$dir"/spike-calls/*.json 2>/dev/null | wc -l || true)
echo "edits (PostToolUse): $edits"
echo "annotate calls:      $calls (invalid: $errors)"
echo "edited files:"; jq -r '.tool_input.file_path' "$dir"/spike-payloads/*.json 2>/dev/null | sort | uniq -c || true
echo "annotated files:"; jq -r '.input.file' "$dir"/spike-calls/*.json 2>/dev/null | sort | uniq -c || true
