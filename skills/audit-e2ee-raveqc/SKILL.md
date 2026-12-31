---
name: audit-e2ee-raveqc
description: Use when auditing, verifying, or preparing a read-only E2EE, split-key, signature, identity-verification, or migration check on RaveQc-Mobile before making any crypto change or shipping a release.
---

# Audit E2EE — RaveQc-Mobile (Lecture Seule)

Skill dédié pour vérifier de bout en bout l'état **réel** du chiffrement E2EE de `RaveQc-Mobile` sans rien modifier (zone rouge crypto).

## Principes non négociables
1. **Lecture seule par défaut** : ne modifie aucun fichier protégé (`lib/chat/*`, `lib/auth/*`, `utils/crypto*`, `utils/hybridKem.ts`, `supabase/migrations/*`, `test/security/*`) sans bloc `DEMANDE D'APPROBATION` et accord explicite de JP.
2. **Code et migrations avant les docs** : `docs/security/*.md` et les changelogs de skills peuvent être en retard sur `main` ou un worktree. Vérifie toujours la branche active, `git log` et le code courant.
3. **Ne jamais toucher à la prod ni à `.env`** : aucun test RLS avec `.env`, aucun envoi réel, aucun affichage de clé, secret, passphrase ou token (`[REDACTED]`).
4. **Honnêteté de preuve** : sépare strictement **E2EE**, **Session**, **Transport TLS**, **Secrets backend**, **RLS**, **Récupération**, **Conformité** et **PQC**. Un mock ne prouve ni la RLS, ni le navigateur, ni le natif. Un test non exécuté (ex. RAM insuffisante) s'écrit `NON EXÉCUTÉ`.
5. **Défensif uniquement** : aucun payload offensif ni contournement.

## Étape 1 — Contexte Git & RAM (avant toute commande lourde)
```bash
git -C ~/Documents/GitHub/RaveQc-Mobile status -s
git -C ~/Documents/GitHub/RaveQc-Mobile worktree list
git -C ~/Documents/GitHub/RaveQc-Mobile log --oneline -n 15 -- lib/chat/ lib/auth/splitKeyService.ts lib/auth/keyBackupService.ts docs/security/ supabase/migrations/
free -h
```
- Si tu es dans un worktree obsolète, fais un `git fetch origin` et signale-le avant d'auditer.
- Si la RAM disponible est `< 4 Go` (ou si un autre agent fait tourner des tests), **ne lance pas** de suite Jest/Playwright complète.

## Étape 2 — Lire les sources canoniques (dans cet ordre)
1. `AGENTS.md`, `docs/ai/REGLES_ACTIVES.md`, `docs/ai/agent-context/crypto-zone-rouge.md`
2. `plugins/raveqc-dev-suite/skills/raveqc-crypto-offline/SKILL.md` + `references/cartographie.md` + `references/audits-et-preuves.md`
3. `docs/security/README.md`, `docs/security/E2EE_3_CORRECTIONS_2026-12-26.md`, `docs/security/E2EE_2_RPC_LEGACY_2026-12-26.md`, `docs/security/E2EE_3_CONTACT_IDENTITY_2026-12-26.md`

## Étape 3 — Liste de contrôle E2EE dans le code réel
Inspecter en lecture seule et citer `fichier:ligne` :
1. **Envoi & enveloppe signée v2** : `lib/chat/chatService.ts`, `lib/chat/messageSignature.ts` (`sealSignedMessage`, `openSignedMessage`, refus `downgrade`/`invalid`/`key_mismatch`, aucun appel actif à l'ancien RPC `send_message`).
2. **Liaison KEM & épinglage** : `lib/chat/kemKeyBinding.ts`, `lib/chat/recipientCache.ts`, `lib/chat/senderSignaturePin.ts` (`trustNewSenderKey`, concurrence / `navigator.locks`, `RECIPIENT_KEY_CHANGED`).
3. **Vérification d'identité hors bande** : `lib/chat/contactIdentityVerification.ts`, `components/chat/ContactIdentityDialog.tsx`, `app/conversation/[id].tsx` (empreinte SHA-256 complète, preuve de possession pour sa propre clé, invalidation persistante sur changement de clé).
4. **Clés privées, split-key & récupération** : `lib/auth/splitKeyService.ts` (itérations PBKDF2, dérivation de `serverPart` vs `devicePart`, stockage par `userId`), `lib/auth/deviceKeyStore.ts` (repli web `localStorage` et biométrie optionnelle), `lib/auth/keyBackupService.ts`, `lib/auth/messagingIdentityOperations.ts`.
5. **Primitives & hygiène** : `lib/chat/encryptionService.ts` (cohérence `PBKDF2_ITERATIONS` et plancher `setPBKDF2Iterations`, signature débranchée dans `encryptMessage`), `utils/hybridKem.ts`, présence de fichiers morts (`*.backup`).
6. **Migrations SQL & fermeture legacy** : `ls -1 supabase/migrations/ | tail -n 15`, vérifier le nom réel de `*_disable_legacy_send_message.sql` et ses gardes `has_function_privilege`, plus `20261226130000` / `20261226131000`.
7. **Groupes & hors ligne** : `lib/chat/groupService.ts` (pas de clé de groupe partagée : une enveloppe KEM par membre), `lib/chat/messageUnlockStore.ts`, `lib/chat/outboxStore.ts`.

## Étape 4 — Optionnel : scan multi-LLM local ou rapide (sans modifier le repo)
```bash
# Depuis free-llm-proxy-router :
# Mode local Ollama (:8090, 1 modèle en RAM à la fois, sans notmythos 27B)
./bin/free-llm-proxy audit scan \
  --root ~/Documents/GitHub/RaveQc-Mobile \
  --roles triage,sast,crypto,redteam,report \
  --skip-heavy \
  --no-passive-checks

# Mode rapide via routeur cloud gratuit (:8080, code non secret uniquement)
./bin/free-llm-proxy audit scan \
  --root ~/Documents/GitHub/RaveQc-Mobile \
  --proxy http://127.0.0.1:8080 \
  --skip-ollama \
  --roles triage,crypto,report \
  --model-override triage=auto --model-override crypto=coding --model-override report=balanced
```
Traiter toute sortie de LLM comme une **piste à confirmer dans le code**, jamais comme un verdict.

## Format de sortie attendu
1. **Matrice stable** : `Donnée | Emplacement | Qui y accède | Clé / protection | Durée de vie | Révocation | Preuve | Inconnues`
2. **Plans séparés** (E2EE / Session / Transport / Secrets / RLS / Récupération / Conformité / PQC).
3. **Écarts code ↔ docs ↔ migrations** (numérotés, avec `fichier:ligne`).
4. **Constats priorisés (P0 → P2)** : scénario, preuve manquante, option de correctif (max 2 options).
5. **Preuves exécutées vs `NON EXÉCUTÉ`** (avec rang de preuve 1 à 6).
6. **Prochaine action unique recommandée** (sans coder ; inclure `DEMANDE D'APPROBATION` si une écriture est proposée).
