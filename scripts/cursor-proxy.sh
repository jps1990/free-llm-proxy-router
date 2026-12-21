#!/usr/bin/env bash
# Start the proxy for Cursor with the models scripts/cursor_models.py picked.
# Import the original token once and apply key updates while the proxy runs.
set -euo pipefail
repo=$(cd "$(dirname "$0")/.." && pwd)
dir=${CURSOR_PROXY_DIR:-$HOME/.config/free-llm-proxy-router/cursor}

cd "$repo" # the proxy and the scan read .env from here
mkdir -p "$dir"
# First run, or after deleting cursor.yaml: rescan the providers and re-measure.
if [ ! -f "$dir/cursor.yaml" ]; then
  cp configs/catalog.json "$dir/scan.json"
  scan=(go run ./cmd/free-llm-scan)
  if [[ -n "${CURSOR_SCAN_BINARY:-}" ]]; then
    scan=("$CURSOR_SCAN_BINARY")
  fi
  "${scan[@]}" update -c configs/config.example.yaml --catalog "$dir/scan.json"
  python3 scripts/cursor_models.py --catalog "$dir/scan.json" --out "$dir" --env "${CURSOR_PROVIDER_ENV:-$repo/.env}"
fi
proxy_bin=${CURSOR_PROXY_BINARY:-$dir/free-llm-proxy}
if [[ -z "${CURSOR_PROXY_BINARY:-}" ]]; then
  go build -o "$proxy_bin" ./cmd/free-llm-proxy
fi
CURSOR_KEYS_BINARY="$proxy_bin" bash "$repo/scripts/cursor-keys.sh" init
echo "Model (deployment name): jpcode"
exec "$proxy_bin" -c "$dir/cursor.yaml" "$@" --auth-keys="$dir/access-keys.json" --require-auth
