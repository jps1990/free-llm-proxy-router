#!/usr/bin/env bash
# Manage the API keys for the Cursor tunnel.
set -euo pipefail
umask 077

repo=$(cd "$(dirname "$0")/.." && pwd)
dir=${CURSOR_PROXY_DIR:-$HOME/.config/free-llm-proxy-router/cursor}
mkdir -p "$dir"
cd "$repo"

if [[ -n "${CURSOR_KEYS_BINARY:-}" ]]; then
  proxy_bin=$CURSOR_KEYS_BINARY
else
  make build-proxy >&2
  proxy_bin="$repo/bin/free-llm-proxy"
fi

store="$dir/access-keys.json"
if [[ ! -e "$store" ]]; then
  if [[ ! -s "$dir/token" ]]; then
    (set -o noclobber; python3 -c 'import secrets; print("sk-" + secrets.token_hex(24))' > "$dir/token") || [[ -s "$dir/token" ]]
  fi
  "$proxy_bin" keys --file "$store" seed < "$dir/token"
fi

if [[ "${1:-}" = init ]]; then
  exit 0
fi
if [[ "${1:-}" = get-default ]]; then
  "$proxy_bin" keys --file "$store" accepts < "$dir/token"
  cat "$dir/token"
  exit 0
fi
exec "$proxy_bin" keys --file "$store" "$@"
