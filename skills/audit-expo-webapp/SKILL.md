---
name: audit-expo-webapp
description: Orchestrateur d'audit sécurité défensif multi-LLM séquentiel (un modèle à tour de rôle via Ollama local :8090, Ollama distant ou routeur rapide :8080) pour projets Expo / React Native / WebApp.
---

# Audit Expo / WebApp — Orchestrateur Multi-LLM Séquentiel

Utilise ce skill pour auditer un dépôt Expo, React Native ou WebApp en lecture seule en enchaînant les **6 skills spécialisés** (un modèle chargé à la fois pour ménager la RAM) + contrôles passifs locaux.

## Périmètre défensif strict
- Audit de code, configuration, secrets (toujours masqués `[REDACTED]`), RLS, modélisation de menaces défensive et tests de vérification.
- **Jamais** de payloads offensifs, d'exploitation automatisée ni de sondage HTTP hors loopback (`localhost` / `127.0.0.1` / `::1`).

## Étapes recommandées

### 1. Vérifier les modèles disponibles et le routeur
```bash
./bin/free-llm-proxy audit status --json
./bin/free-llm-proxy audit skills
```
Si le routeur Ollama local (`:8090`) n'est pas lancé :
```bash
./bin/free-llm-proxy audit start
```

### 2. Lancer un audit complet ou ciblé (un modèle à la fois)
- **Mode Local Ollama (100 % privé, PC 15 Go RAM — saute le modèle lourd 27B) :**
  ```bash
  ./bin/free-llm-proxy audit scan \
    --root ~/Documents/GitHub/RaveQc-Mobile \
    --skip-heavy \
    --local-url http://127.0.0.1:8081
  ```
- **Tester un autre modèle sur un skill précis** (ex. `qwen2.5-coder:7b` sur `sast` et `crypto`) :
  ```bash
  ./bin/free-llm-proxy audit scan \
    --root ~/Documents/GitHub/RaveQc-Mobile \
    --model-override sast=ollama-local/qwen2.5-coder:7b \
    --model-override crypto=ollama-local/qwen2.5-coder:7b
  ```
- **Mode Rapide via le routeur cloud gratuit (`:8080`, 30–60 s) :**
  ```bash
  ./bin/free-llm-proxy audit scan \
    --root ~/Documents/GitHub/RaveQc-Mobile \
    --proxy http://127.0.0.1:8080 \
    --skip-ollama \
    --model-override triage=auto --model-override sast=coding \
    --model-override crypto=coding --model-override redteam=performance \
    --model-override report=balanced
  ```
- **Mode Ollama distant (RunPod / Vast.ai / Tailscale) :**
  ```bash
  ./bin/free-llm-proxy audit scan \
    --root ~/Documents/GitHub/RaveQc-Mobile \
    --ollama http://<host-gpu>:11434
  ```

### 3. Exploiter les logs & reprendre en cas d'interruption
Chaque exécution crée `audit-reports/<projet>-YYYY-MM-DD-HHMMSS/` contenant :
- `00-passive-checks.md` (`npm/pnpm audit`, `tsc`, `expo-doctor`, headers loopback, `semgrep`/`gitleaks` si installés)
- `01-triage.md` à `06-report.md` (un fichier par rôle/modèle)
- `findings.json` (journal structuré des constats) et `status.json`
- `report.md` (rapport final combiné)

Pour reprendre sans refaire les étapes déjà terminées :
```bash
./bin/free-llm-proxy audit scan --root ~/Documents/GitHub/RaveQc-Mobile --resume audit-reports/<dossier-run>
```
