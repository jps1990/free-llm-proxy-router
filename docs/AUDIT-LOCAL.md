# Mode Audit Sécurité Local (Ollama, port 8090) & Skills par LLM

Deuxième endpoint du routeur, **réservé par défaut aux modèles Ollama sur cette machine** (sans clés cloud), couplé à **6 skills Markdown dédiés (`skills/audit-*/SKILL.md`)** et à un orchestrateur (`skills/audit-expo-webapp/SKILL.md`) conçus pour l'audit sécurité défensif d'applications **Expo / React Native / WebApp / Supabase**.

## Démarrage rapide

```bash
make build-proxy

# 1. Vérifier les modèles Ollama, la RAM libre et les skills
./bin/free-llm-proxy audit status

# 2. Démarrer le routeur audit dédié (127.0.0.1:8090, un modèle en RAM à la fois)
./bin/free-llm-proxy audit start

# 3. Lancer un audit lecture seule sur ton projet Expo (ex. RaveQc-Mobile)
./bin/free-llm-proxy audit scan \
  --root ~/Documents/GitHub/RaveQc-Mobile \
  --skip-heavy \
  --local-url http://127.0.0.1:8081
```

Chaque exécution crée un dossier `audit-reports/<projet>-YYYY-MM-DD-HHMMSS/` contenant :
- `00-passive-checks.md` (`npm`/`pnpm audit`, `tsc --noEmit`, `expo-doctor`, headers HTTP/CORS/cookies loopback, `semgrep`/`gitleaks` locaux s'ils sont installés)
- `01-triage.md` à `06-report.md` (un checkpoint par rôle/modèle)
- `findings.json` (journal structuré) et `status.json`
- `report.md` (rapport final combiné)

## Skills par LLM (`skills/audit-*/SKILL.md`)

| Ordre | Skill / Profil | Modèle Ollama par défaut | Mission défensive |
|------:|----------------|--------------------------|-------------------|
| 1 | `audit-triage` | `IHA089/drana-infinity-3b:3b` | Cartographie Expo/WebApp, frontières de confiance & registre de couverture |
| 2 | `audit-sast` | `h4cker/hacker-ai:latest` | SAST / OWASP Top 10 / MASVS (preuve *Input → Sink*, lot par lot) |
| 3 | `audit-crypto` | `C4YP70N1C/neo:latest` | Secrets (`EXPO_PUBLIC_*`), `SecureStore`, Supabase RLS, `insecure-defaults` |
| 4 | `audit-redteam` | `xploiter/pentester:v2` | Modélisation de menaces défensive (OWASP API Top 10, BOLA/IDOR, zéro payload) |
| 5 | `audit-deep` *(lourd)* | `CyberCrew/notmythos-8b:3.8-27b-uncensored` | Tri des faux positifs & logique métier (`--skip-heavy` recommandé si <10 Go RAM libre) |
| 6 | `audit-report` | `IHA089/drana-infinity-7b:7b` | Rapport Markdown priorisé (P0–P2) & plan de tests défensifs |

### Installer les skills pour Antigravity & Claude Code

```bash
./bin/free-llm-proxy audit install-skills --target both --scope user
```
Crée des liens symboliques dans `~/.gemini/config/skills/` et `~/.claude/skills/` pour que tes agents IA puissent utiliser les 7 skills depuis n'importe quel dépôt GitHub (comme `RaveQc-Mobile`) sans le modifier.

## Variantes utiles

- **Tester un autre modèle sur un skill précis** (ex. `qwen2.5-coder:7b`) :
  ```bash
  ./bin/free-llm-proxy audit scan --root ~/Documents/GitHub/RaveQc-Mobile \
    --model-override sast=ollama-local/qwen2.5-coder:7b
  ```
- **Mode rapide via ton routeur cloud gratuit (`:8080`, 30–60 s)** :
  ```bash
  ./bin/free-llm-proxy audit scan --root ~/Documents/GitHub/RaveQc-Mobile \
    --proxy http://127.0.0.1:8080 --skip-ollama \
    --model-override triage=auto --model-override sast=coding \
    --model-override crypto=coding --model-override redteam=performance \
    --model-override report=balanced
  ```
- **Mode Ollama distant (RunPod / Vast.ai / Tailscale)** :
  ```bash
  ./bin/free-llm-proxy audit scan --root ~/Documents/GitHub/RaveQc-Mobile \
    --ollama http://<gpu-host>:11434
  ```
- **Reprendre un scan interrompu sans refaire les étapes réussies** :
  ```bash
  ./bin/free-llm-proxy audit scan --root ~/Documents/GitHub/RaveQc-Mobile \
    --resume audit-reports/raveqc-mobile-2026-12-21-101500
  ```

## Fiabilité RAM & sécurité
- `configs/config.audit-local.yaml` active `strict_agents: true` (affiche la vraie erreur Ollama au lieu d'un faux « rate-limited » et supprime le cooldown 5 min) et `single_model_ollama: true` (sérialise les requêtes et décharge le modèle précédent via `keep_alive: 0`).
- Le collecteur ne suit jamais les liens symboliques (`CollectPaths` / `ReadSnippet`) et exclut `node_modules`, `.expo`, lockfiles et fichiers minifiés.
- Les vérifications HTTP passives (`--local-url`) refusent tout hôte hors loopback (`localhost`, `127.0.0.1`, `::1`).
