# Local Ollama Audit Mode & Per-LLM Skills (Expo / WebApp)

**Date:** 2026-12-21  
**Status:** Approved  
**Scope:** `free-llm-proxy-router` (Go CLI/proxy, shared Markdown `SKILL.md` files, Tauri desktop UI)

---

## 1. Intent & Why

The user wants a dedicated **Local Ollama Audit Mode** in `free-llm-proxy-router` that activates their specialized local Ollama models **one at a time** (to stay within local RAM/VRAM limits) and links each model to a dedicated **skill** (`SKILL.md`). The immediate goal is to run repeatable, multi-stage **defensive security audits** against their Expo / WebApp projects stored in their local GitHub folder (such as `raveqc-mobile`) without spending cloud API credits or sending private source code off-machine.

A baseline CLI prototype (`free-llm-proxy audit start` on port `8090` and `audit scan`) already exists in the repository, but it has four concrete gaps for Expo/WebApp audits:

1. **Collector & prompts are Go-only:** `pkg/audit/collect.go` omits `.tsx`, `.jsx`, `.mjs`, `.cjs`, `.sql`, and `.prisma` files (while allowing large JSON files), and `pkg/audit/roles.go` hardcodes 3-line Go-oriented prompts.
2. **No reusable per-LLM skills:** Prompts are trapped inside Go string literals rather than living as structured Markdown skills usable by both `free-llm-proxy` and AI coding agents (Antigravity / Claude Code).
3. **Reliability failures on real repos:** Previous runs against `raveqc-mobile` failed mid-pipeline (`All free providers are rate-limited or failing`) because `sast` and `crypto` concatenated up to 35 files × 8 KB (~280 KB) into a single prompt sent to 8192-token local models, triggering upstream timeouts/cooldowns and fallback confusion, while Ollama kept prior GGUFs loaded in RAM (`keep_alive: 5m`) between turns.
4. **No desktop UI control or passive checks:** The Tauri app exposes no switch or scan UI for the local Ollama audit mode, and there is no automated passive pre-check stage (`npm audit`, `tsc`, `expo-doctor`, local HTTP security headers).

---

## 2. Goals, Non-Goals & Anti-Goals

### Goals
- **One-switch Local Audit Mode (CLI + Tauri UI):** Start/stop the Ollama-only audit router on `127.0.0.1:8090` alongside (and isolated from) the main cloud router (`:8080`) and Docker production router.
- **Single-source-of-truth skills per LLM:** Six specialist skills (`skills/audit-<role>/SKILL.md`) plus one orchestrator skill (`skills/audit-expo-webapp/SKILL.md`), consumed directly by `pkg/audit` and directly installable/usable by AI coding agents.
- **Reliable turn-by-turn Ollama execution:** Preflight check of pulled Ollama models, per-model context-window budgeting and batching, explicit Ollama model unload (`keep_alive: 0`) between roles, strict agent routing (no silent fallback to wrong models or misleading rate-limit 503s), and checkpoint/resume per role.
- **Expo / WebApp coverage (Static + Passive Local Checks):** Support TypeScript/JSX/Expo/Supabase/web configs plus optional local passive checks (`npm audit`, `tsc --noEmit`, `expo-doctor`, and loopback-only HTTP header/CORS/cookie inspection).
- **Clear, actionable Markdown reports:** Per-step files plus a synthesized final report with prioritized remediation (P0–P2) and concrete defensive verification tests.

### Non-Goals
- Replacing dedicated SAST/SCA engines (Semgrep, Snyk, CodeQL); LLM findings are explicitly framed as triage/audit leads to verify.
- Parallel execution of multiple Ollama models (intentionally sequential to protect RAM/VRAM).
- Auditing remote/external websites or non-local infrastructure.
- Supporting cloud providers in audit mode (audit mode is 100% local Ollama).

### Anti-Goals (Hard Boundaries)
- **No offensive exploitation:** Skills and prompts must remain strictly defensive (code review, OWASP/MASVS checks, threat modeling, remediation, defensive unit/integration tests). No weaponized payloads, exploit scripts, or automated attack execution.
- **No non-loopback HTTP probing:** The passive HTTP header checker must refuse any `--local-url` whose host is not loopback (`localhost`, `127.0.0.1`, `::1`).
- **No network installs during passive checks:** Local checks must never run `npx` auto-downloads (must use `--no-install` / local binaries only) and must never mutate the target repository.
- **No silent model substitution:** If `audit-sast` fails, the audit router must surface the real upstream Ollama error instead of silently routing to another model or reporting a generic cloud rate-limit error.

---

## 3. Approaches Considered

| Approach | Summary | Trade-offs |
|---|---|---|
| **1. Hybrid (Selected)** | Local Audit Mode in CLI + Tauri UI backed by shared `skills/audit-*/SKILL.md` files (parsed by Go `pkg/audit` and reusable by AI agents), plus passive local checks (Option A). | More wiring across Go, Rust/Tauri, and UI, but keeps CLI, desktop app, and AI agent skills 100% synchronized from one source of truth. |
| **2. CLI + Agent Skills only** | Keep `free-llm-proxy audit start` in CLI and author `SKILL.md` files for AI agents, without touching Tauri UI. | Faster to ship, but lacks a visual switch/status panel and one-click GitHub repo scan workflow in the desktop console. |
| **3. Go-internal profiles only** | Store role prompts as internal YAML inside `free-llm-proxy` for CLI + UI. | Self-contained, but external AI agents cannot load or invoke each LLM's skill directly. |

**Decision:** The user selected **Approach 1 (Hybrid)** with **Option A (Static codebase audit + optional passive local checks)**.

---

## 4. Constraints

- **RAM / VRAM:** Only one local GGUF model may be loaded at a time. On a 15 GiB machine (~3.8 GiB free while desktop/IDE is open), `CyberCrew/notmythos-8b:3.8-27b-uncensored` (~11 GiB) can OOM Ollama if run without enough headroom. Each role must finish and request an Ollama unload (`keep_alive: 0`) before the next role starts, `audit-deep` is marked as optional/heavy (unchecked by default in UI and skippable via `--skip-heavy` or RAM warning when free RAM < 10 GiB), and Ollama reachability is re-verified before each role.
- **Context windows:** Existing models in `configs/catalog.audit-local.json` range from `8192` tokens (`hacker-ai`, `pentester:v2`, `notmythos-8b`) to `32768` tokens (`drana-infinity-3b`, `neo`, `drana-infinity-7b`). Prompt payloads must be budgeted and chunked per model.
- **Ollama API:** Local Ollama runs at `http://127.0.0.1:11434` (OpenAI-compat `/v1` for completions, native `/api/tags` for preflight and `/api/generate` with `keep_alive: 0` for unloading).
- **Existing Tauri architecture:** Vanilla HTML/JS/CSS frontend (`ui/`), Rust commands in `src-tauri/src/`, `tauri-plugin-opener`, strict CSP (`connect-src` does not allow direct browser fetches to localhost:8090 — all process management and local status/scans must go through Tauri Rust commands, matching `production.js` and `cursor-tunnel.js`).
- **Existing 6 Ollama models:** Keep the six models currently configured in `configs/config.audit-local.yaml` and `configs/catalog.audit-local.json`.
- **Language:** Audit outputs and French UI translations (`ui/i18n.js`) default to French for audit reports, with EN/FR UI support matching the existing desktop app.

---

## 5. Architecture & Design

### 5.1 Per-LLM Skills (`skills/`)

Skills live at the repository root in `skills/` following standard `SKILL.md` format (YAML frontmatter + Markdown instructions), so both `pkg/audit` and AI agents (Antigravity / Claude Code) consume the exact same definitions:

```text
skills/
├── audit-expo-webapp/SKILL.md   # Orchestrator skill for AI agents (turn-by-turn workflow)
├── audit-triage/SKILL.md        # Step 1 -> IHA089/drana-infinity-3b:3b
├── audit-sast/SKILL.md          # Step 2 -> h4cker/hacker-ai:latest
├── audit-crypto/SKILL.md        # Step 3 -> C4YP70N1C/neo:latest
├── audit-redteam/SKILL.md       # Step 4 -> xploiter/pentester:v2
├── audit-deep/SKILL.md          # Step 5 -> CyberCrew/notmythos-8b:3.8-27b-uncensored
└── audit-report/SKILL.md        # Step 6 -> IHA089/drana-infinity-7b:7b
```

#### Skill Frontmatter Schema
Each specialist `SKILL.md` declares metadata parsed by `pkg/audit/skills.go`:

```yaml
---
name: audit-sast
description: Revue statique défensive (OWASP Top 10, React/Expo, WebApp) via h4cker/hacker-ai
role_id: sast
agent: audit-sast
model: h4cker/hacker-ai:latest
order: 2
mode: batched_code        # manifest | batched_code | synthesis
context_budget_chars: 14000
max_output_tokens: 2048
---
```

The Markdown body contains:
1. **Role & Scope** (strictly defensive AppSec / QA auditing).
2. **Expo / WebApp Checklist** tailored to that specialist:
   - `audit-triage`: Expo Router (`app/`, `_layout.tsx`), React Navigation, API routes/Edge functions, `app.json`/`app.config.*`/`eas.json`, auth providers, Supabase/Firebase clients, env files, prioritizing top 15–25 high-risk files.
   - `audit-sast`: OWASP Top 10 + MASVS/Expo static patterns (`dangerouslySetInnerHTML`, `WebView` JS injection/mixed content, deep links & open redirects, SQL/NoSQL/command injection, SSRF, broken input validation, verbose error leakage, unsafe `Linking.openURL`).
   - `audit-crypto`: `EXPO_PUBLIC_*` secret leakage into client bundles, `AsyncStorage` vs `expo-secure-store` for tokens/PII, JWT/cookie/session handling, Supabase RLS / anon vs service-role keys, CORS/TLS config, weak hashing/RNG, hardcoded secrets.
   - `audit-redteam`: Defensive threat modeling (STRIDE / abuse cases: auth bypass, IDOR/horizontal privilege escalation, client-side trust / tampered API payloads, multi-tenant data isolation) producing **defensive verification steps & detection signals** (explicitly prohibiting weaponized payloads).
   - `audit-deep`: Cross-checking all previous findings + passive check outputs (`npm audit`, `tsc`, HTTP headers), eliminating false positives, identifying missed business-logic/race-condition/caching/state bugs.
   - `audit-report`: Final Markdown report: executive summary, deduplicated findings table by severity (Critique/Haute/Moyenne/Basse), passive checks summary, prioritized P0–P2 remediation plan, and concrete defensive verification tests (Jest/Vitest/Expo/curl header assertions).
3. **Output Format** (structured Markdown with severity, `file:line`, code evidence, concrete fix).
4. **Direct Agent Usage Note** (how an AI agent invokes this specialist via `POST http://127.0.0.1:8090/v1/chat/completions` with `"model": "<agent>"`).

#### Agent Skill Discovery Helper
Add a CLI helper `free-llm-proxy audit install-skills [--target claude|antigravity|both] [--scope user|project] [--force]` that symlinks `skills/audit-*` into user-global skill directories by default (`~/.gemini/config/skills/` for Antigravity and `~/.claude/skills/` for Claude Code — *architect call: user-global default ensures skills work when Claude/Antigravity is opened directly inside another GitHub repo like `raveqc-mobile` without mutating that target repo*; `--scope project` targets `./.claude/skills/`). Never overwrites non-symlink directories without `--force`.

#### Source of Truth & Alignment (*architect call*)
- `skills/audit-*/SKILL.md` is the source of truth for role order, defensive checklists, prompts, context budgets (`context_budget_chars`), and per-request `max_output_tokens`.
- `configs/config.audit-local.yaml` and `configs/catalog.audit-local.json` remain the static proxy routing configuration so proxy startup stays decoupled. Their `defaults.max_tokens` values are aligned with each skill's `max_output_tokens` (e.g., `2048` on `8192`-context models so ~6k tokens remain for prompts).
- `audit skills`, `audit status`, and unit tests validate that every skill's `agent` and `model` match `config.audit-local.yaml` and `catalog.audit-local.json`, failing fast with a clear mismatch warning if they ever drift.

---

### 5.2 Reliable Sequential Ollama Engine (`pkg/audit/` & `pkg/proxy/`)

#### 1. Strict Agent Routing & Single-Model Serialization in Audit Config (`pkg/config/`, `pkg/proxy/server.go`)
Add two optional booleans under `proxy:` (both default `false` so cloud proxy behavior is unchanged; both enabled in `configs/config.audit-local.yaml`):
- `strict_agents: true`: When a request targets a named agent profile whose pinned direct model fails, `serveDirectModel` returns a clear HTTP 502/504 JSON error containing the actual upstream reason (e.g., model not found, connection refused to Ollama, context limit, or timeout) **without** falling back into the strategy chain or placing the local provider into a 5-minute `transportModelCooldown`.
- `single_model_ollama: true` (*architect call*): Enforces the single-GGUF RAM/VRAM constraint inside `pkg/proxy` itself so **both** `audit scan` and direct calls from Antigravity/Claude Code stay safe. A proxy-level mutex serializes local Ollama requests; whenever the requested model tag differs from the last loaded Ollama model, the proxy first sends `POST <ollama_origin>/api/generate` with `{"model": "<prev>", "keep_alive": 0}` (best-effort, short timeout) before dispatching the new model. `audit scan` also unloads the final model when the scan finishes or is cancelled.

#### 2. Expo / WebApp File Collector (`pkg/audit/collect.go`)
- **Included extensions:** `.ts`, `.tsx`, `.js`, `.jsx`, `.mjs`, `.cjs`, `.json`, `.yaml`, `.yml`, `.toml`, `.sql`, `.prisma`, `.graphql`, `.gql`, `.go`, `.rs`, `.py`, `.sh`, `.html`, `.css`, `.md`, plus exact filenames `.env.example`, `Dockerfile`, `docker-compose.yml`, `docker-compose.yaml`.
- **Excluded directories:** `.git`, `node_modules`, `.expo`, `.next`, `.nuxt`, `.turbo`, `dist`, `build`, `out`, `coverage`, `bin`, `target`, `.tauri`, `vendor`, `android/build`, `android/.gradle`, `ios/Pods`, `ios/build`, `audit-reports`, `.claude`.
- **Excluded files:** lockfiles (`package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`, `bun.lockb`, `go.sum`, `Cargo.lock`), minified/sourcemap assets (`*.min.js`, `*.min.css`, `*.map`), and `configs/catalog*.json`.
- **Priority sorting & symlink safety:** Preserve existing symlink refusal in `CollectPaths` and `ReadSnippet` (never follow symlinks or read outside `root`). Before capping at `maxFiles`, rank collected paths so high-signal security files (`app.json`, `app.config.*`, `eas.json`, `package.json`, `.env.example`, files matching `auth|login|session|token|supabase|firebase|api|middleware|security|crypto|storage|route|layout|config|rls|policy|schema`) appear first.

#### 3. Passive Local Pre-Checks (`pkg/audit/checks.go`)
Executed once before the LLM pipeline when `--passive-checks` is enabled (default `true`; `--no-passive-checks` disables):
1. **SCA (`npm audit` / `pnpm audit`):** Detects `pnpm-lock.yaml` or `package-lock.json` at target root; runs `pnpm audit --json` or `npm audit --json` with a 45s timeout and summarizes counts + high/critical package advisories (read-only).
2. **Static Tooling (`tsc` / `expo-doctor`):** If `node_modules/.bin/tsc` exists and `tsconfig.json` is present, runs local `tsc --noEmit` (60s timeout) and captures up to 30 error lines. If `node_modules/.bin/expo-doctor` exists, runs it (60s timeout) and captures warnings/failures. Never downloads packages.
3. **Loopback HTTP Header Audit (optional `--local-url`):** Only runs when `--local-url` is provided. Validates that parsed hostname is strictly loopback (`localhost`, `127.0.0.1`, `::1`); otherwise returns a validation error. Performs passive `GET` and `OPTIONS` (with an `Origin: https://example.invalid` probe header) on `/` (and optional safe static paths if configured) to report missing/misconfigured security headers: `Content-Security-Policy`, `Strict-Transport-Security`, `X-Frame-Options`, `X-Content-Type-Options`, `Referrer-Policy`, `Permissions-Policy`, permissive CORS (`Access-Control-Allow-Origin: *` + `Credentials: true`), `Set-Cookie` flags (`HttpOnly`, `Secure`, `SameSite`), and `X-Powered-By` / `Server` disclosure.

Results are written to `00-passive-checks.md` in the run directory and injected (bounded to ~4,000 chars) into LLM context.

#### 4. Context-Window Budgeting, Batching & Turn-by-Turn Ollama Unloading (`pkg/audit/scan.go`, `pkg/audit/ollama.go`)
- **Ollama Preflight & Per-Role Health (`ollama.go`):** Calls `GET <ollama_base>/api/tags` (default `http://127.0.0.1:11434/api/tags`) to list installed models and their sizes, plus reads local available memory (`/proc/meminfo` `MemAvailable` on Linux). If any model required by the selected roles is missing, fail fast with exact `ollama pull <tag>` commands. Re-verify Ollama reachability before each role so a mid-run Ollama crash reports `"Ollama stopped/unreachable at ..."` immediately instead of an opaque error. Warn when a selected model (like `notmythos` ~11 GiB) exceeds available RAM, and support `--skip-heavy` to skip models larger than available RAM automatically.
- **Role Modes:**
  - `manifest` (`triage`): sends the repo file manifest + passive checks summary within `context_budget_chars`.
  - `batched_code` (`sast`, `crypto`): groups selected files into chunks whose combined snippet size fits within `role.ContextBudgetChars` (reserving space for the skill prompt, triage summary, and passive checks). Runs each chunk sequentially against the **same** loaded model (e.g., 3 chunks of ~4–5 files for an 8k model) and concatenates the chunk findings.
  - `synthesis` (`redteam`, `deep`, `report`): receives a structured digest of prior role outputs + passive checks trimmed to `role.ContextBudgetChars` (never raw source code dumps).
- **Turn-by-Turn Unload (`ollama.go`):** After each role completes (and on cancellation/failure), sends `POST <ollama_base>/api/generate` with `{"model": "<tag>", "keep_alive": 0}` so Ollama immediately frees RAM/VRAM before loading the next role's model.
- **Checkpointing & Resume:** Each run creates `<out>/<repo-name>-YYYY-MM-DD-HHMMSS/` (CLI `--out` defaults to `./audit-reports`; Tauri always passes a user-writable directory `~/.free-llm-proxy-router/audit-reports` — *architect call: avoids read-only `/usr/lib/...` write failures in installed `.deb` builds while preserving existing CLI relative behavior*):
  - `00-passive-checks.md`
  - `01-triage.md`, `02-sast.md`, ..., `06-report.md`
  - `report.md` (final combined report)
  - `status.json` (machine-readable live state: `state`, `current_role`, `completed_roles`, `batch`, `total_batches`, `report_path`, `error`, `updated_at`)
  - `--resume <run-dir>` reloads completed role files from disk and continues from the first incomplete requested role.
- **Progress Streaming:** With `--json-progress`, emits one JSON line per event (`preflight`, `passive_checks`, `role_start`, `batch_start`, `role_done`, `model_unloaded`, `done`, `error`) to stderr/stdout so the Tauri UI can display accurate turn-by-turn progress.

---

### 5.3 CLI Interface (`cmd/free-llm-proxy/audit.go`)

```text
free-llm-proxy audit start [--port 8090] [--config ...]
free-llm-proxy audit status [--port 8090] [--ollama http://127.0.0.1:11434] [--json]
free-llm-proxy audit skills [--skills-dir skills] [--ollama http://127.0.0.1:11434] [--json]
free-llm-proxy audit install-skills [--target claude|antigravity|both] [--force]
free-llm-proxy audit scan --root <path>
    [--proxy http://127.0.0.1:8090]
    [--ollama http://127.0.0.1:11434]
    [--skills-dir skills]
    [--roles triage,sast,crypto,redteam,deep,report]
    [--max-files 35]
    [--local-url http://127.0.0.1:8081]
    [--no-passive-checks]
    [--resume <run-dir>]
    [--out audit-reports]
    [--json-progress]
```

---

### 5.4 Tauri Desktop UI (« Audit Local » Mode)

Matches the existing design system (`ui/index.html`, `ui/controls.css`, `ui/i18n.js`, `src-tauri/src/cursor.rs` pattern):

#### Rust Backend (`src-tauri/src/audit.rs` + `src-tauri/src/main.rs`)
- Managed states:
  - `AuditRouter(Mutex<Option<Child>>)` — spawns `free-llm-proxy audit start --port <port>` cleanly on `127.0.0.1` and terminates it on stop or `RunEvent::Exit`.
  - `AuditScan(Mutex<Option<AuditScanState>>)` — spawns `free-llm-proxy audit scan ... --json-progress`, captures live progress/log lines into memory (and run directory), supports cancellation (`stop`) and polling (`status`).
- Tauri commands:
  - `audit_router(action: "start" | "stop" | "status", port: Option<u16>)` -> returns JSON `{ running, port, ollama_reachable, skills: [{ id, agent, model, title, installed }] }` (via `free-llm-proxy audit status --json`).
  - `audit_list_repos(base_dir: Option<String>)` -> lists git/project subdirectories in `~/Documents/GitHub` and `~/github` (or custom folder) with quick Expo/WebApp detection (`package.json` / `app.json`) so the user can pick projects like `RaveQc-Mobile` with one click.
  - `audit_scan(action: "start" | "stop" | "status", root, local_url, roles, passive_checks, max_files)` -> starts/stops/polls the sequential turn-by-turn scan (always passing `--out ~/.free-llm-proxy-router/audit-reports`) and returns live progress + `report_path` + recent log lines.
  - `open_local_path(path)` -> opens the generated report file or folder using `tauri-plugin-opener`, strictly enforcing that the canonicalized target path exists inside `~/.free-llm-proxy-router/audit-reports`.

#### Frontend Panel (`ui/index.html`, `ui/audit.js`, `ui/i18n.js`)
- New sidebar entry **« Audit Local »** linking to `#audit-local`.
- **Mode Switch Header:** Status indicator + port (`8090`) + **Activer / Arrêter le mode Ollama** button + Ollama connection badge.
- **Target Project Picker:** Dropdown of detected repos in `~/Documents/GitHub` (e.g. `raveqc-mobile`) + editable path input, optional **URL dev locale** (`http://127.0.0.1:8081`), and **Contrôles passifs (`npm audit`, `tsc`, headers HTTP)** toggle.
- **LLM + Skills Checklist (1 → 6):** Each row displays order number, role/skill name (`audit-triage`, `audit-sast`, ...), Ollama model tag, installed/missing badge, and live turn status (`en attente` / `en cours (lot 2/3)` / `terminé` / `erreur`).
- **Action Bar & Report Link:** **Lancer l'audit séquentiel** / **Arrêter** button, compact progress log, and **Ouvrir le rapport** button once finished.
- **Tauri Bundling (`src-tauri/tauri.conf.json`):** Add `configs/config.audit-local.yaml`, `configs/catalog.audit-local.json`, and `skills/` to `bundle.resources`.

---

## 6. Verification Strategy

- **Go unit tests (`pkg/audit`, `pkg/proxy`):**
  - Skill Markdown frontmatter + body loader (`skills_test.go`), including fallback when `skills/` is missing.
  - Expo/WebApp collector (`collect_test.go`): verifies `.tsx`/`.jsx`/`app.json`/`.env.example` inclusion, lockfile & `.expo`/`node_modules` exclusion, priority ordering.
  - Context budgeting & batching (`scan_test.go`): verifies large repos split into multiple batches within `context_budget_chars`, turn-by-turn unload (`keep_alive: 0`) called between roles, checkpoint/resume skips already completed roles, and preflight catches missing Ollama models using `httptest.Server` mocks.
  - Passive checks (`checks_test.go`): verifies loopback-only URL enforcement (rejects `https://example.com`, accepts `http://127.0.0.1:<port>`), parses headers/CORS/cookies accurately against a local `httptest.Server`, and summarizes `npm audit` JSON cleanly.
  - Strict agent routing (`pkg/proxy/server_test.go`): verifies `strict_agents: true` returns the real upstream error without falling back to the strategy chain.
- **Rust / Tauri checks:** `cargo check` / `cargo test` inside `src-tauri` for command signatures, path validation, and state cleanup.
- **End-to-end smoke test:** `make build-proxy`, run `free-llm-proxy audit skills`, `free-llm-proxy audit status --json`, and a dry/mocked `audit scan` against a temporary Expo fixture repo.

---

## 7. Left to the Builder

- Exact Go struct/helper naming inside `pkg/audit/` and `src-tauri/src/audit.rs`.
- Exact CSS layout polish inside `ui/controls.css` (consistent with existing `.production-panel` styling).
- Exact Markdown formatting inside `00-passive-checks.md` and `report.md`.
- Exact default prompt wording inside each `skills/audit-*/SKILL.md` beyond the required defensive scope, Expo/WebApp checklist items, and frontmatter contract above.
