# Utilisateur audit isolé (repo seul, sans Internet)

L’agent OpenCode d’audit ne doit pas lire `~sunboom` (.ssh, `.env`, autres dépôts) ni sortir sur le réseau (Pi souvent **sans Internet**). Seuls **127.0.0.1:8090** (routeur audit) et **127.0.0.1:11434** (Ollama) restent autorisés.

## Modèle

| Couche | Rôle |
|--------|------|
| Utilisateur `free-llm-audit` | Pas de shell login, `$HOME=/var/lib/free-llm-audit` |
| ACL POSIX | Lecture **rX** uniquement sur le dépôt cible ; écriture **rwX** seulement sur `audit-reports/` |
| `iptables` (uid-owner, IPv6 doit être désactivé) | Tout trafic sortant refusé sauf la boucle locale |
| Firejail | Durcissement (capacités, seccomp) ; **ne coupe pas le réseau** |
| OpenCode `--standalone` | Pas le service OpenCode de ton compte perso |

`audit-opencode.sh` lance lui-même l'installation avec `sudo` (utilisateur,
pare-feu, lecture du dépôt visé). Les étapes ci-dessous ne servent qu'à la
faire à la main. La lecture accordée couvre tout le dépôt, `.env` compris.

## Installation (une fois, root)

```bash
cd /home/sunboom/Documents/GitHub/free-llm-proxy-router
sudo ./scripts/audit-sandbox-setup.sh

sudo setfacl -R -m u:free-llm-audit:rX -m d:u:free-llm-audit:rX \
  /home/sunboom/github/RaveQc-Mobile

sudo setfacl -R -m u:free-llm-audit:rwX -m d:u:free-llm-audit:rwX \
  /home/sunboom/Documents/GitHub/free-llm-proxy-router/audit-reports
```

Routeur + Ollama tournent **sous ton compte** (ou systemd) ; seul le **client** OpenCode est sandboxé.

## Lancer l’audit

```bash
./bin/free-llm-proxy audit start   # 127.0.0.1:8090
systemctl start ollama             # 127.0.0.1:11434

AUDIT_USE_SANDBOX=1 ./scripts/audit-opencode.sh /home/sunboom/github/RaveQc-Mobile
```

Sans utilisateur sandbox : `AUDIT_USE_SANDBOX=0` (déconseillé, sans `--auto`).

## Vérifier l’isolation Internet

```bash
sudo -u free-llm-audit curl -s --max-time 2 https://example.com && echo FAIL || echo OK-no-wan
sudo -u free-llm-audit curl -s http://127.0.0.1:8090/health
```

## Pi sans Internet

Aucun changement : le sandbox n’a jamais besoin du WAN si Ollama et le routeur sont **locaux**. Évite `opencode upgrade` dans le sandbox (`OPENCODE_DISABLE_UPDATECHECK=1` est déjà posé).