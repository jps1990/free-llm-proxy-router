#!/usr/bin/env bash
# Exécute une commande comme free-llm-audit : repo en RO, sortie whitelist, pas d'Internet.
set -euo pipefail

AUDIT_USER="${AUDIT_USER:-free-llm-audit}"
AUDIT_HOME="${AUDIT_HOME:-/var/lib/free-llm-audit}"
REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PROFILE="${REPO_ROOT}/configs/firejail/audit-local.profile"

TARGET_REPO="${1:?usage: audit-sandbox-run.sh <repo-abs> <out-dir> -- command...}"
OUT_DIR="${2:?}"
shift 2
[[ "${1:-}" == "--" ]] && shift
[[ $# -gt 0 ]] || { echo "commande manquante" >&2; exit 1; }

TARGET_REPO="$(cd "$TARGET_REPO" && pwd)"
mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"

if ! id "$AUDIT_USER" &>/dev/null; then
  echo "Utilisateur $AUDIT_USER absent — sudo scripts/audit-sandbox-setup.sh" >&2
  exit 1
fi

if ! getfacl -p "$TARGET_REPO" 2>/dev/null | grep -q "user:${AUDIT_USER}:"; then
  echo "ACL lecture manquante sur $TARGET_REPO pour $AUDIT_USER (setfacl -R -m u:${AUDIT_USER}:rX …)" >&2
  exit 1
fi

FJ=(firejail --profile="$PROFILE"
  --read-only="$TARGET_REPO"
  --whitelist="$OUT_DIR"
  --whitelist="$AUDIT_HOME"
  --chdir="$TARGET_REPO"
  --env=HOME="$AUDIT_HOME"
  --env=PATH="$AUDIT_HOME/bin:/usr/bin:/bin"
  --env=OPENCODE_DISABLE_UPDATECHECK=1
)

exec sudo -u "$AUDIT_USER" -- "${FJ[@]}" -- "$@"