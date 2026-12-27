#!/usr/bin/env bash
# Audit lecture seule via OpenCode + routeur audit (8090). Un rôle / un modèle à la fois.
set -euo pipefail

ROOT="${1:-/home/sunboom/github/RaveQc-Mobile}"
ROOT="$(cd "$ROOT" && pwd)"
OUT_DIR="${2:-$(dirname "$0")/../audit-reports/raveqc-mobile-opencode}"
OUT_DIR="$(mkdir -p "$OUT_DIR" && cd "$OUT_DIR" && pwd)"
REPO="$(cd "$(dirname "$0")/.." && pwd)"
SANDBOX_RUN="${REPO}/scripts/audit-sandbox-run.sh"
PROXY_PORT="${AUDIT_PROXY_PORT:-8090}"
USE_SANDBOX="${AUDIT_USE_SANDBOX:-1}"
AUDIT_HOME="${AUDIT_HOME:-/var/lib/free-llm-audit}"

stamp="$(date +%Y-%m-%d-%H%M%S)"
log="$OUT_DIR/run-$stamp.log"

if ! curl -sf "http://127.0.0.1:${PROXY_PORT}/health" >/dev/null; then
  echo "Démarrage routeur audit sur :${PROXY_PORT}…" | tee -a "$log"
  (cd "$REPO" && make build-proxy)
  (cd "$REPO" && ./bin/free-llm-proxy -c configs/config.audit-local.yaml -p "$PROXY_PORT") >>/tmp/audit-proxy.log 2>&1 &
  for _ in $(seq 1 20); do curl -sf "http://127.0.0.1:${PROXY_PORT}/health" >/dev/null && break; sleep 1; done
fi

if ! curl -sf http://127.0.0.1:11434/ >/dev/null; then
  echo "Ollama ne répond pas sur :11434 — lance: systemctl start ollama" | tee -a "$log"
  exit 1
fi

run_opencode() {
  if [[ "$USE_SANDBOX" == "1" ]]; then
    "$SANDBOX_RUN" "$ROOT" "$OUT_DIR" -- "$AUDIT_HOME/bin/opencode" run --standalone --auto --archived "$@"
  else
    # Hors bac à sable : jamais de --auto, l'agent ne s'approuve pas lui-même.
    command -v opencode >/dev/null || { echo "opencode introuvable" | tee -a "$log"; return 1; }
    opencode run --standalone --archived "$@"
  fi
}

# Crée l'utilisateur au besoin et repose le pare-feu (perdu au redémarrage).
# Si l'installation échoue, on s'arrête : rien ne tourne hors bac à sable.
if [[ "$USE_SANDBOX" == "1" ]]; then
  src="${OPENCODE_SRC:-$(command -v opencode || true)}"
  [[ -n "$src" ]] || { echo "opencode introuvable" | tee -a "$log"; exit 1; }
  sudo OPENCODE_SRC="$(readlink -f "$src")" "$REPO/scripts/audit-sandbox-setup.sh" "$ROOT"
fi

common="Audit **lecture seule** du dépôt. Utilise read/grep/bash pour explorer; **aucune modification** de fichiers. Rapport en français, findings avec chemins et sévérité."

roles=(
  "audit-triage|Inventaire: zones auth, crypto, secrets, edge functions, import URL."
  "audit-sast|OWASP / AppSec sur le code touché par tes lectures."
  "audit-crypto|/raveqc-crypto-offline — mission audit lecture seule chiffrement, clés, stockage, TLS."
  "audit-redteam|Scénarios d attaque autorisés (lab); pas de payloads weaponisés."
  "audit-report|Synthèse markdown: P0–P2, tests suggérés."
)

for entry in "${roles[@]}"; do
  model="${entry%%|*}"
  brief="${entry#*|}"
  out="$OUT_DIR/${stamp}-${model}.md"
  echo "=== $model ===" | tee -a "$log"
  run_opencode \
    -m "audit-local/${model}" \
    -- "${common} ${brief}" 2>&1 | tee -a "$log" >"$out" || {
    echo "Échec rôle $model (voir $log)" | tee -a "$log"
    exit 1
  }
done

echo "Terminé. Fichiers: $OUT_DIR/${stamp}-*.md" | tee -a "$log"