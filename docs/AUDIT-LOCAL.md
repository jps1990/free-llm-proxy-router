# Audit sécurité local (Ollama, port 8090)

Deuxième endpoint du routeur, **réservé aux modèles Ollama sur cette machine** (sans clés cloud). Il sert à faire tourner un pipeline d’audit sur ce dépôt : revue statique, crypto/chiffrement, scénarios red team défensifs, puis rapport.

## Démarrage rapide

```bash
make build-proxy
# Terminal 1 — routeur audit (127.0.0.1:8090)
./bin/free-llm-proxy audit start

# Terminal 2 — scan du repo (un modèle à la fois, séquentiel)
./bin/free-llm-proxy audit scan --root .
```

Rapport : `audit-reports/audit-YYYY-MM-DD-HHMMSS.md`

Avec npm : `pnpm audit:start` / `pnpm audit:scan` (voir `package.json`).

## Profils agent (un rôle = un modèle)

| Ordre | Profil `model:` | Modèle Ollama | Rôle |
|------:|-----------------|---------------|------|
| 1 | `audit-triage` | IHA089/drana-infinity-3b | Inventaire et priorisation des chemins sensibles |
| 2 | `audit-sast` | h4cker/hacker-ai | SAST / OWASP (persona « secure code review » du modèle) |
| 3 | `audit-crypto` | C4YP70N1C/neo | Chiffrement, clés, TLS, `accesskeys`, auth proxy |
| 4 | `audit-redteam` | xploiter/pentester:v2 | Chaînes d’attaque en lab autorisé |
| 5 | `audit-deep` | CyberCrew/notmythos-8b | Relecture transverse (gros contexte, pas de SYSTEM embarqué) |
| 6 | `audit-report` | IHA089/drana-infinity-7b | Rapport markdown final |

Les prompts complètent les **SYSTEM** Ollama (voir `ollama show <tag> --modelfile`). Exemples intégrés :

- **hacker-ai** : OWASP, bug bounty, code review.
- **pentester:v2** : mindset red team, surfaces et pivots.
- **neo** : AppSec + crypto + SDLC (STRIDE/PASTA).
- **drana** : companion cybersécurité IHA089.

Appel manuel (même routeur) :

```bash
curl -s http://127.0.0.1:8090/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"audit-crypto","messages":[{"role":"user","content":"Résume les risques sur pkg/accesskeys"}]}'
```

## Fichiers de config

- `configs/config.audit-local.yaml` — port **8090**, provider `ollama-local` seul.
- `configs/catalog.audit-local.json` — les six modèles ci-dessus dans le catalogue « free » (requis pour le routage direct).

Le routeur **production** Docker (8080) reste inchangé.

## Inspiration communauté / outils

Pratiques retenues (forums, guides 2024–2025) :

1. **Multi-modèles séquentiels** — petit modèle pour triage, spécialistes ensuite, gros modèle pour synthèse ([llm-security-workbench / OASIS](https://github.com/packetcraft/llm-security-workbench) : scan léger + analyse profonde).
2. **Red team local Ollama** — campagnes structurées type OWASP LLM / plugins harmful, jailbreak ([Promptfoo + Ollama](https://www.promptfoo.dev/blog/red-team-ollama-model/)).
3. **Un job lourd à la fois** — le scan `audit scan` enchaîne les rôles pour ne pas charger plusieurs GGUF en parallèle (RAM).

Limites : ce n’est pas un substitut à Snyk/Semgrep/claude-security ; les LLM hallucinent. Utiliser les findings comme **pistes** et confirmer avec tests et revue humaine.

## Options scan

```bash
./bin/free-llm-proxy audit scan --roles triage,sast,crypto --max-files 20
./bin/free-llm-proxy audit scan --proxy http://127.0.0.1:8091 --port # si start --port 8091
```