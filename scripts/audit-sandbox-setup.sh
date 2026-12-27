#!/usr/bin/env bash
# Crée l'utilisateur système free-llm-audit : pas de login, pas d'Internet (iptables),
# binaire OpenCode copié hors de ~sunboom. À lancer une fois en root.
set -euo pipefail

AUDIT_USER="${AUDIT_USER:-free-llm-audit}"
AUDIT_HOME="${AUDIT_HOME:-/var/lib/free-llm-audit}"
REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OPENCODE_SRC="${OPENCODE_SRC:-/home/sunboom/.opencode/bin/opencode}"

if [[ "$(id -u)" -ne 0 ]]; then
  echo "Lance en root: sudo $0" >&2
  exit 1
fi

if ! id "$AUDIT_USER" &>/dev/null; then
  useradd --system --home-dir "$AUDIT_HOME" --shell /usr/sbin/nologin "$AUDIT_USER"
fi

install -d -o "$AUDIT_USER" -g "$AUDIT_USER" -m 0750 \
  "$AUDIT_HOME/bin" \
  "$AUDIT_HOME/.config/opencode" \
  "$AUDIT_HOME/reports"

if [[ -x "$OPENCODE_SRC" ]]; then
  install -o "$AUDIT_USER" -g "$AUDIT_USER" -m 0755 "$OPENCODE_SRC" "$AUDIT_HOME/bin/opencode"
else
  echo "OpenCode introuvable à $OPENCODE_SRC — installe-le puis relance." >&2
  exit 1
fi

install -o "$AUDIT_USER" -g "$AUDIT_USER" -m 0640 \
  "$REPO_ROOT/configs/opencode.audit-sandbox.jsonc" \
  "$AUDIT_HOME/.config/opencode/opencode.jsonc"

# Pare-feu par UID : loopback uniquement (Ollama 11434 + routeur audit 8090).
UID_AUDIT="$(id -u "$AUDIT_USER")"
IPT_COMMENT="free-llm-audit-localhost-only"
# Pas de règles IPv6 : ce montage suppose IPv6 désactivé. S'il est actif, on
# refuse, sinon l'utilisateur d'audit sortirait par là.
if [[ -e /proc/net/if_inet6 ]]; then
  echo "IPv6 est actif : isolation incomplète, installation arrêtée." >&2
  exit 1
fi
command -v iptables >/dev/null || { echo "iptables introuvable : isolation impossible" >&2; exit 1; }
accept=(OUTPUT -m owner --uid-owner "$UID_AUDIT" -d 127.0.0.0/8 -m comment --comment "$IPT_COMMENT" -j ACCEPT)
reject=(OUTPUT -m owner --uid-owner "$UID_AUDIT" -m comment --comment "$IPT_COMMENT" -j REJECT)
while iptables -D "${accept[@]}" 2>/dev/null; do :; done
while iptables -D "${reject[@]}" 2>/dev/null; do :; done
iptables -I OUTPUT 1 "${accept[@]:1}"
iptables -I OUTPUT 2 "${reject[@]:1}"

# Lecture seule sur le dépôt à auditer, s'il est donné.
if [[ -n "${1:-}" ]]; then
  setfacl -R -m "u:${AUDIT_USER}:rX" -m "d:u:${AUDIT_USER}:rX" "$1"
fi

cat <<EOF
OK: utilisateur $AUDIT_USER (uid $UID_AUDIT)
  HOME=$AUDIT_HOME
  OpenCode: $AUDIT_HOME/bin/opencode --standalone
  Réseau: iptables uid-owner → loopback seulement (à relancer après un redémarrage)

Accorde lecture sur un dépôt (ex. RaveQc-Mobile) :
  setfacl -R -m u:${AUDIT_USER}:rX -m d:u:${AUDIT_USER}:rX /chemin/vers/repo

Rapports écriture :
  setfacl -R -m u:${AUDIT_USER}:rwX -m d:u:${AUDIT_USER}:rwX /chemin/vers/audit-reports

Puis :
  AUDIT_USE_SANDBOX=1 $REPO_ROOT/scripts/audit-opencode.sh /chemin/vers/repo
EOF