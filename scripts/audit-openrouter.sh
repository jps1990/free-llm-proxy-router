#!/usr/bin/env bash
# Audit complet d'un dépôt par OpenRouter. Le code part chez OpenRouter.
#   scripts/audit-openrouter.sh [dépôt] [options de « audit scan »]
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
target=${1:-$HOME/github/RaveQc-Mobile}
[[ $# -gt 0 ]] && shift
target=$(cd "$target" && pwd)
url=http://127.0.0.1:8091
exclude=test,e2e,.qoder,docs,supabase/backups,supabase/backup_schema.sql,types,locales

# data_collection: deny ne s'applique qu'aux profils d'agent : un autre modèle
# passerait à côté.
for arg in "$@"; do
  case $arg in
    --model-override*) echo "--model-override n'est pas permis pour cet audit" >&2; exit 1 ;;
  esac
done

cd "$repo"
make build-proxy
if curl -s --noproxy '*' -m 2 "$url/health" >/dev/null; then
  echo "le port 8091 est déjà utilisé" >&2
  exit 1
fi
./bin/free-llm-proxy audit start --config configs/config.audit-openrouter.yaml --port 8091 >"${TMPDIR:-/tmp}/audit-openrouter.log" 2>&1 &
router=$!
trap 'kill "$router" 2>/dev/null || true' EXIT
until curl -s --noproxy '*' -m 2 "$url/health" >/dev/null; do
  kill -0 "$router" 2>/dev/null || { cat "${TMPDIR:-/tmp}/audit-openrouter.log" >&2; exit 1; }
  sleep 1
done
./bin/free-llm-proxy audit scan --root "$target" --proxy "$url" --skip-ollama \
  --full --no-passive-checks --exclude "$exclude" "$@"
