#!/usr/bin/env bash
# Run this checkout alongside an installed CCPeek. Build the UI first (just ui).
set -euo pipefail

mode="${1:-fixtures}"
port="${2:-14322}"
if [[ $# -gt 2 || ( "$mode" != fixtures && "$mode" != real ) ]]; then
  echo "Usage: bash scripts/workflow-dev.sh [fixtures|real] [port]" >&2
  exit 2
fi
if [[ ! "$port" =~ ^[0-9]{1,5}$ ]] || (( 10#$port < 1 || 10#$port > 65535 )); then
  echo "Port must be an integer from 1 to 65535" >&2
  exit 2
fi

repo_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_dir"
if [[ ! -f internal/webui/dist/index.html ]]; then
  echo "Build the UI first with 'just ui', or run 'just workflow-dev'." >&2
  exit 1
fi

state_dir="$repo_dir/.workflow-dev/$mode"
mkdir -p "$state_dir"
args=(--index-file "$state_dir/ccpeek2.db" --port "$port" --watch)
if [[ "$mode" == fixtures ]]; then
  # Keep edits used for live-update testing out of the tracked fixture corpus.
  # Preserve this copy between runs so manual test changes survive a restart.
  if [[ ! -d "$state_dir/sources" ]]; then
    cp -R testdata "$state_dir/sources"
  fi
  args+=(
    --root "claude-code=$state_dir/sources"
    --root "pi=$state_dir/sources/agents/pi"
    --root "codex=$state_dir/sources/agents/codex"
    --root "opencode=$state_dir/sources/agents/opencode"
    --root "cursor=$state_dir/sources/agents/cursor"
  )
fi

go build -tags withui -o "$state_dir/ccpeek-dev" ./cmd/ccpeek/
printf 'Mode: %s\nArchive: %s\nURL: http://127.0.0.1:%s\nStop with Ctrl-C.\n' \
  "$mode" "$state_dir/ccpeek2.db" "$port"
exec "$state_dir/ccpeek-dev" "${args[@]}"
