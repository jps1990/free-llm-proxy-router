# Local Ollama Audit Mode & Per-LLM Skills Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a reliable, single-model-at-a-time Local Ollama defensive security audit mode across Go (`free-llm-proxy`), shared Markdown per-LLM skills (`skills/audit-*/SKILL.md`), and the Tauri desktop console (`#audit-local`) tailored for Expo / WebApp repositories.

**Architecture:** `skills/audit-*/SKILL.md` acts as the single source of truth for role checklists, prompts, context budgets, and output token caps, consumed by `pkg/audit` and symlink-installable for AI coding agents. `pkg/proxy` gains opt-in `strict_agents` (real upstream errors, no cooldown/fallback masking) and `single_model_ollama` (serialized requests + `keep_alive: 0` unload on model switch) so both `audit scan` and external AI agents respect RAM limits. `pkg/audit` adds Expo/WebApp collection, loopback-only passive checks (`npm audit`, local `tsc`/`expo-doctor`, HTTP headers), chunked context-budgeted execution, RAM preflight, and checkpoint/resume; Tauri exposes this through `src-tauri/src/audit.rs` and `ui/audit.js`.

**Tech Stack:** Go 1.24 (`cobra`, `net/http`, `yaml.v3`), Rust / Tauri v2 (`tauri`, `tauri-plugin-opener`, `serde`), Vanilla HTML/JS/CSS (`ui/`), Ollama local HTTP API (`127.0.0.1:11434`).

**Spec:** [docs/superpowers/specs/2026-12-21-local-ollama-audit-mode-design.md](../specs/2026-12-21-local-ollama-audit-mode-design.md)

## Global Constraints

- Strictly defensive security auditing only (OWASP Top 10, MASVS/Expo static code review, secrets/crypto/RLS, defensive threat modeling, remediation & verification tests); no weaponized payloads or offensive exploitation scripts.
- Passive HTTP header checks must strictly refuse any non-loopback host (only `localhost`, `127.0.0.1`, `::1` allowed).
- Passive CLI checks (`npm audit`/`pnpm audit`, `tsc`, `expo-doctor`) must be read-only, bounded by timeouts, and never auto-download packages (`--no-install` / local `node_modules/.bin` only).
- Only one local Ollama GGUF model may be loaded at a time (`keep_alive: 0` unload on model switch and after scan completion); cloud proxy behavior (`strict_agents: false`, `single_model_ollama: false`) must remain unchanged.
- Preserve existing symlink refusal in `pkg/audit/collect.go` (commit `1150d20`); never follow symlinks or read outside target `root`.
- Keep all six configured Ollama models from `configs/config.audit-local.yaml` and `configs/catalog.audit-local.json`; mark `audit-deep` (`notmythos` ~11 GiB) as heavy/optional for low-RAM machines (~15 GiB total).
- Tauri desktop writes reports to `~/.free-llm-proxy-router/audit-reports` (user-writable even in installed `.deb` builds) and restricts `open_local_path` to canonicalized paths inside that directory.
- **Passive checks:** Optional local `semgrep` and `gitleaks` (only if already on PATH, read-only, bounded timeout) run alongside `npm/pnpm audit`, local `tsc`, `expo-doctor`, and loopback HTTP header inspection.
- **Model flexibility:** Support per-role `--model-override role=model` (CLI + UI) and selectable endpoint (`:8090` local Ollama, remote Ollama URL like RunPod/Vast.ai, or fast cloud router `:8080` where Ollama preflight/unload is automatically skipped when `--ollama ""` or `--skip-ollama`).
- **Audit findings log:** Each run writes structured `findings.json` (extracted findings with role, severity, file, summary) alongside `status.json`, `00-passive-checks.md`, `01-triage.md`..`06-report.md`, and `report.md`.
- **Trail of Bits & OWASP/ASVS discipline:** Specialist skills incorporate coverage ledgers (`audit-triage`), input→sink data-flow proof (`audit-sast`), insecure-defaults + Supabase RLS + strict secret redaction (`audit-crypto`), OWASP API Top 10 BOLA/IDOR defensive checks (`audit-redteam`), and false-positive cross-checking (`audit-deep`).

## Review Focus

- **Non-loopback URL bypass attempts in `--local-url`** (e.g. `https://example.com`, `http://127.0.0.1.evil.com`, `http://169.254.169.254`): must be rejected before any HTTP call (pinned in Task 3).
- **Oversized single file or repo exceeding an 8k model's `context_budget_chars`**: must truncate oversized snippets cleanly and split files into bounded batches without infinite loops or over-budget requests (pinned in Task 4).
- **Ollama crashing or stopping mid-scan between roles**: must detect unreachability immediately on the next role, keep completed role checkpoints on disk, and resume cleanly with `--resume` without repeating completed steps (pinned in Task 4).
- **Symlink inside target Expo repo or path traversal in Tauri `open_local_path`**: symlinks in target repos must never be collected or read (pinned in Task 3), and `open_local_path` must reject `..` or symlinks escaping `~/.free-llm-proxy-router/audit-reports` (pinned in Task 6).
- **Concurrent requests to `:8090` for two different Ollama models (e.g. external AI agent + scan)**: `single_model_ollama` must serialize calls, unload model A (`keep_alive: 0`) before calling model B, and respect caller `ctx` cancellation while waiting for the lock (pinned in Task 1).

---

## File Map

- **Modify:** `pkg/config/config.go` — add `StrictAgents` and `SingleModelOllama` to `ProxyConfig`.
- **Create:** `pkg/proxy/ollama_gate.go` — serialized single-model Ollama lock & `keep_alive: 0` unload on model switch.
- **Modify:** `pkg/proxy/server.go`, `pkg/proxy/fallback_attempt.go` — enforce `strict_agents` (no cooldown, no strategy fallback, return real upstream error) and invoke `ollamaGate`.
- **Test:** `pkg/proxy/audit_mode_test.go`.
- **Modify:** `configs/config.audit-local.yaml` — enable `strict_agents: true`, `single_model_ollama: true`, align `max_tokens` to 2048 on 8k models.
- **Create:** `skills/audit-{expo-webapp,triage,sast,crypto,redteam,deep,report}/SKILL.md` — 7 defensive Markdown skills.
- **Create:** `pkg/audit/skills.go`, `pkg/audit/skills_test.go` — `SKILL.md` parser, fallback, config alignment validator, symlink installer.
- **Modify:** `pkg/audit/roles.go` — extend `Role` struct (`Model`, `Order`, `Mode`, `ContextBudgetChars`, `MaxOutputTokens`, `Heavy`) and update defaults to Expo/WebApp.
- **Modify:** `pkg/audit/collect.go`, `pkg/audit/collect_test.go` — Expo/WebApp extensions, lockfile/build exclusions, security-priority sorting, symlink preservation.
- **Create:** `pkg/audit/checks.go`, `pkg/audit/checks_test.go` — passive local checks (loopback HTTP headers/CORS/cookies, `npm`/`pnpm audit`, local `tsc`/`expo-doctor`).
- **Create:** `pkg/audit/ollama.go` — Ollama `/api/tags`, `/api/generate` (`keep_alive: 0`), `/proc/meminfo` `MemAvailable`, preflight check.
- **Modify:** `pkg/audit/client.go`, `pkg/audit/scan.go`, **Create:** `pkg/audit/scan_test.go` — per-role `max_tokens`, context-budgeted batching, unload between roles, checkpoint/resume, `--json-progress`.
- **Modify:** `cmd/free-llm-proxy/audit.go`, **Create:** `cmd/free-llm-proxy/audit_test.go` — `audit start|status|skills|install-skills|scan`.
- **Modify:** `docs/AUDIT-LOCAL.md`, `package.json` — updated docs and npm scripts.
- **Create:** `src-tauri/src/audit.rs`, **Modify:** `src-tauri/src/main.rs`, `src-tauri/tauri.conf.json` — Tauri backend commands, process lifecycle cleanup, resource bundling.
- **Create:** `ui/audit.js`, **Modify:** `ui/index.html`, `ui/i18n.js`, `ui/controls.css` — desktop « Audit Local » panel and EN/FR translations.

---

### Task 1: Strict Agent Routing & Single-Model Ollama Gate

**Files:**
- Modify: `pkg/config/config.go:50-80`
- Create: `pkg/proxy/ollama_gate.go`
- Modify: `pkg/proxy/server.go:30-46,455-525`
- Modify: `pkg/proxy/fallback_attempt.go:18-24,40-58,244-265`
- Modify: `configs/config.audit-local.yaml`
- Test: `pkg/proxy/audit_mode_test.go`

**Interfaces:**
- Consumes: `config.ProxyConfig`, `proxy.Server`, `proxy.FallbackChain`
- Produces:
  - `config.ProxyConfig.StrictAgents bool` (`mapstructure:"strict_agents"`)
  - `config.ProxyConfig.SingleModelOllama bool` (`mapstructure:"single_model_ollama"`)
  - `(*ollamaGate).Acquire(ctx context.Context, baseURL, modelID string, client *http.Client) (release func(), err error)` in `pkg/proxy/ollama_gate.go`

- [ ] **Step 1: Write failing tests in `pkg/proxy/audit_mode_test.go`**

Write four tests using `httptest.Server` mocks:
1. `TestStrictAgents_ReturnsUpstreamErrorWithoutFallbackOrCooldown`: configures `StrictAgents: true`, pins `audit-sast` to `ollama-local/m1`, has the mock return `500 {"error":"model crashed"}` on call 1 and `200` on call 2; asserts call 1 returns HTTP `502` with `"model crashed"` (never falling back to strategy chain) and call 2 succeeds immediately (proving no 5-min cooldown was recorded).
2. `TestStrictAgents_TransportErrorReturns502`: closes the mock server before request; asserts HTTP `502` containing `"connection refused"` instead of `"All free providers are rate-limited or failing"`.
3. `TestSingleModelOllama_SerializesAndUnloadsPreviousModel`: configures `SingleModelOllama: true` with a mock tracking `/v1/chat/completions` concurrency (`maxConcurrent == 1`) and `/api/generate` calls; fires two concurrent requests for `m1` and `m2`; asserts `maxConcurrent == 1` and that an unload POST to `/api/generate` with `{"model":"<first>","keep_alive":0}` occurred before `<second>` started.
4. `TestSingleModelOllama_RespectsContextCancelWhileWaiting`: holds the gate with an in-flight request for `m1`, starts a second request for `m2` with a 50ms timeout context; asserts the second request returns promptly with context deadline error without deadlocking.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./pkg/proxy -run 'TestStrictAgents|TestSingleModelOllama' -v`
Expected: FAIL (compile error: `StrictAgents` / `SingleModelOllama` undefined).

- [ ] **Step 3: Implement config fields, `pkg/proxy/ollama_gate.go`, and strict-agent handling**

1. In `pkg/config/config.go`, add `StrictAgents bool` (`mapstructure:"strict_agents"`) and `SingleModelOllama bool` (`mapstructure:"single_model_ollama"`) to `ProxyConfig`.
2. Create `pkg/proxy/ollama_gate.go` implementing `ollamaGate`:
   - Uses a buffered `chan struct{}` of capacity 1 as a context-cancellable semaphore (`select { case g.sem <- struct{}{}: case <-ctx.Done(): return nil, ctx.Err() }`).
   - Tracks `lastOrigin` and `lastModel`. When `lastModel != ""` and `(lastModel != modelID || lastOrigin != origin)`, issues a best-effort `POST <lastOrigin>/api/generate` with `{"model": lastModel, "keep_alive": 0}` and a 10s timeout before updating `lastModel`/`lastOrigin`.
   - `origin` is derived by stripping `/v1` suffix from provider `base_url` (e.g. `http://127.0.0.1:11434/v1` → `http://127.0.0.1:11434`).
3. In `pkg/proxy/fallback_attempt.go`:
   - Add `upstreamErr error` to `attemptResult` and populate it on transport errors.
   - When `fc.Cfg.Proxy.StrictAgents` is true, skip `SetCooldown` and `IsOnCooldown` checks in `attempt` / `callOnce` for direct calls.
4. In `pkg/proxy/server.go`:
   - Add `ollamaGate *ollamaGate` field initialized in `NewServer`.
   - In `serveDirectModel`, if `cfg.Proxy.SingleModelOllama` is true and the matched provider URL is loopback, call `s.ollamaGate.Acquire(...)` and `defer release()`.
   - If `cfg.Proxy.StrictAgents` is true and direct routing did not succeed, return HTTP `504` (on deadline) or `502` with the exact upstream error/snippet (`upstreamErr` or response body) instead of calling `s.executeStrategyChain`.
5. Update `configs/config.audit-local.yaml` to set `strict_agents: true`, `single_model_ollama: true`, and `max_tokens: 2048` for the 8k models (`audit-sast`, `audit-redteam`, `audit-deep`).

- [ ] **Step 4: Run proxy tests**

Run: `go test ./pkg/proxy/... ./pkg/config/... -count=1`
Expected: PASS (all existing + 4 new tests green).

- [ ] **Step 5: Commit**

```bash
git add pkg/config/config.go pkg/proxy/ollama_gate.go pkg/proxy/server.go pkg/proxy/fallback_attempt.go pkg/proxy/audit_mode_test.go configs/config.audit-local.yaml
git commit -m "feat(proxy): add strict_agents and single_model_ollama unloading gate"
```

---

### Task 2: Per-LLM Defensive Skills (`skills/audit-*/SKILL.md`) & Skill Loader

**Files:**
- Create: `skills/audit-expo-webapp/SKILL.md`
- Create: `skills/audit-triage/SKILL.md`
- Create: `skills/audit-sast/SKILL.md`
- Create: `skills/audit-crypto/SKILL.md`
- Create: `skills/audit-redteam/SKILL.md`
- Create: `skills/audit-deep/SKILL.md`
- Create: `skills/audit-report/SKILL.md`
- Modify: `pkg/audit/roles.go`
- Create: `pkg/audit/skills.go`
- Test: `pkg/audit/skills_test.go`

**Interfaces:**
- Consumes: `configs/config.audit-local.yaml`, `configs/catalog.audit-local.json`
- Produces:
  - `Role` struct in `pkg/audit/roles.go` with fields `ID`, `Agent`, `Model`, `Title`, `Order`, `Mode` (`"manifest" | "batched_code" | "synthesis"`), `ContextBudgetChars`, `MaxOutputTokens`, `Heavy bool`, `SystemBrief`, `SkillPath`
  - `LoadSkills(skillsDir string) ([]Role, error)` in `pkg/audit/skills.go`
  - `ValidateConfigAlignment(roles []Role, cfgPath, catalogPath string) ([]string, error)` in `pkg/audit/skills.go`
  - `InstallSkills(skillsDir, target, scope, homeDir, workDir string, force bool) ([]string, error)` in `pkg/audit/skills.go`

- [ ] **Step 1: Write failing tests in `pkg/audit/skills_test.go`**

Write four tests:
1. `TestLoadSkills_ParsesRepoSkillsInOrder`: calls `LoadSkills("../../skills")`; asserts 6 specialist roles returned in order `triage, sast, crypto, redteam, deep, report`, with non-empty `SystemBrief`, `ContextBudgetChars > 0`, `MaxOutputTokens > 0`, `deep` marked `Heavy: true`, and `audit-expo-webapp` excluded from the sequential pipeline slice (orchestrator only).
2. `TestLoadSkills_FallsBackToDefaultsWhenDirMissing`: calls `LoadSkills(filepath.Join(t.TempDir(), "missing"))`; asserts 6 default roles returned with no error.
3. `TestValidateConfigAlignment_MatchesRepoConfigs`: loads `../../skills` and calls `ValidateConfigAlignment(roles, "../../configs/config.audit-local.yaml", "../../configs/catalog.audit-local.json")`; asserts 0 warnings and nil error. Also tests a synthetic mismatched model and asserts a warning string is returned.
4. `TestInstallSkills_SymlinksUserGlobalAndProtectsRealDirs`: runs `InstallSkills` into temp `homeDir` for `target="both", scope="user"`; asserts symlinks exist for all 7 `audit-*` skills in `<homeDir>/.gemini/config/skills/` and `<homeDir>/.claude/skills/`. Creates a real non-symlink dir at one destination and asserts `force=false` returns an error without overwriting it.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./pkg/audit -run 'TestLoadSkills|TestValidateConfigAlignment|TestInstallSkills' -v`
Expected: FAIL (`LoadSkills` undefined).

- [ ] **Step 3: Author the 7 `skills/audit-*/SKILL.md` files and implement `pkg/audit/roles.go` & `pkg/audit/skills.go`**

1. Author the 6 specialist `SKILL.md` files with YAML frontmatter and strictly defensive French Expo/WebApp checklists + direct `:8090` usage notes:
   - `audit-triage`: `role_id: triage`, `agent: audit-triage`, `model: IHA089/drana-infinity-3b:3b`, `order: 1`, `mode: manifest`, `context_budget_chars: 36000`, `max_output_tokens: 2048`, `heavy: false`
   - `audit-sast`: `role_id: sast`, `agent: audit-sast`, `model: h4cker/hacker-ai:latest`, `order: 2`, `mode: batched_code`, `context_budget_chars: 14000`, `max_output_tokens: 2048`, `heavy: false`
   - `audit-crypto`: `role_id: crypto`, `agent: audit-crypto`, `model: C4YP70N1C/neo:latest`, `order: 3`, `mode: batched_code`, `context_budget_chars: 36000`, `max_output_tokens: 4096`, `heavy: false`
   - `audit-redteam`: `role_id: redteam`, `agent: audit-redteam`, `model: xploiter/pentester:v2`, `order: 4`, `mode: synthesis`, `context_budget_chars: 14000`, `max_output_tokens: 2048`, `heavy: false`
   - `audit-deep`: `role_id: deep`, `agent: audit-deep`, `model: CyberCrew/notmythos-8b:3.8-27b-uncensored`, `order: 5`, `mode: synthesis`, `context_budget_chars: 14000`, `max_output_tokens: 2048`, `heavy: true`
   - `audit-report`: `role_id: report`, `agent: audit-report`, `model: IHA089/drana-infinity-7b:7b`, `order: 6`, `mode: synthesis`, `context_budget_chars: 48000`, `max_output_tokens: 6144`, `heavy: false`
2. Author `skills/audit-expo-webapp/SKILL.md` (orchestrator skill for AI coding agents explaining turn-by-turn execution via `free-llm-proxy audit scan` or direct calls to `http://127.0.0.1:8090/v1/chat/completions`, RAM constraints, and defensive scope).
3. Implement `pkg/audit/roles.go` (updated `Role` struct + Expo/WebApp default `Pipeline`) and `pkg/audit/skills.go` (YAML frontmatter parser via `go.yaml.in/yaml/v3`, `LoadSkills`, `ValidateConfigAlignment`, `InstallSkills`).

- [ ] **Step 4: Run tests**

Run: `go test ./pkg/audit/... -count=1 -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add skills/ pkg/audit/roles.go pkg/audit/skills.go pkg/audit/skills_test.go
git commit -m "feat(audit): add per-LLM defensive Expo/WebApp skills and loader"
```

---

### Task 3: Expo/WebApp Collector & Loopback Passive Local Pre-Checks

**Files:**
- Modify: `pkg/audit/collect.go`
- Modify: `pkg/audit/collect_test.go`
- Create: `pkg/audit/checks.go`
- Test: `pkg/audit/checks_test.go`

**Interfaces:**
- Consumes: stdlib `net/http`, `net/url`, `os/exec`, `path/filepath`
- Produces:
  - `CollectPaths(root string, maxFiles int) ([]string, error)` (updated extensions, exclusions, priority ranking, symlink refusal)
  - `PassiveCheckOptions{Root, LocalURL string, Enabled bool}` in `pkg/audit/checks.go`
  - `RunPassiveChecks(ctx context.Context, opt PassiveCheckOptions) (PassiveCheckResult, error)` with `FormatMarkdown() string`
  - `CheckLocalHTTP(ctx context.Context, rawURL string) (HTTPCheckResult, error)` (loopback-only validator + passive header/CORS/cookie inspection)

- [ ] **Step 1: Write failing tests in `pkg/audit/collect_test.go` and `pkg/audit/checks_test.go`**

1. In `pkg/audit/collect_test.go`:
   - `TestCollectPaths_ExpoExtensionsAndExclusions`: creates `.tsx`, `.jsx`, `app.json`, `.env.example`, `supabase/schema.sql`, plus excluded `package-lock.json`, `pnpm-lock.yaml`, `.expo/cache.json`, `dist/app.min.js`, and a symlink `src/leak.ts -> /etc/hosts`; asserts all Expo/WebApp source files are included, all lockfiles/build dirs/symlinks are excluded, and `app.json`/`.env.example`/`src/auth/login.tsx` rank ahead of `src/components/Button.tsx`.
2. In `pkg/audit/checks_test.go`:
   - `TestCheckLocalHTTP_RejectsNonLoopbackURLs`: tests `https://example.com`, `http://127.0.0.1.evil.com`, `http://169.254.169.254`, `ftp://localhost`; asserts every one returns an error containing `"loopback"` with zero HTTP calls.
   - `TestCheckLocalHTTP_InspectsHeadersCORSAndCookies`: starts an `httptest.Server` on `127.0.0.1` returning `X-Powered-By: Express`, `Access-Control-Allow-Origin: *`, `Access-Control-Allow-Credentials: true`, and `Set-Cookie: sid=abc` (missing `HttpOnly`, `Secure`, `SameSite`) with missing CSP/HSTS/X-Content-Type-Options; asserts `CheckLocalHTTP` detects each finding.
   - `TestSummarizeNPMAuditJSON`: feeds sample `npm audit --json` output with 1 critical + 2 high advisories; asserts compact summary includes counts and package names.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./pkg/audit -run 'TestCollectPaths_Expo|TestCheckLocalHTTP|TestSummarizeNPMAudit' -v`
Expected: FAIL.

- [ ] **Step 3: Upgrade `pkg/audit/collect.go` and implement `pkg/audit/checks.go`**

1. Update `pkg/audit/collect.go`:
   - Expand `includeExt` with `.tsx`, `.jsx`, `.mjs`, `.cjs`, `.sql`, `.prisma`, `.graphql`, `.gql`, `.py`, and match special filenames `.env.example`, `Dockerfile`, `docker-compose.yml`, `docker-compose.yaml`.
   - Expand `skipDir` with `.expo`, `.next`, `.nuxt`, `.turbo`, `build`, `out`, `coverage`, `audit-reports`, `.claude`, `Pods`, `.gradle`.
   - Add `skipFile` for lockfiles (`package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`, `bun.lockb`, `go.sum`, `Cargo.lock`) and suffixes `.min.js`, `.min.css`, `.map`.
   - Rank collected paths with `priorityScore(rel)` before returning (higher priority for `app.json`, `app.config.*`, `eas.json`, `package.json`, `.env.example`, and paths containing `auth`, `login`, `session`, `token`, `supabase`, `firebase`, `api`, `middleware`, `security`, `crypto`, `storage`, `route`, `layout`, `config`, `rls`, `policy`, `schema`).
   - Keep existing symlink checks in `CollectPaths` and `ReadSnippet` intact.
2. Implement `pkg/audit/checks.go`:
   - `validateLoopbackURL(rawURL string) (*url.URL, error)` requiring `http`/`https` scheme and hostname strictly equal to `localhost` or an IP where `net.ParseIP(host).IsLoopback()` is true.
   - `CheckLocalHTTP`: passive `GET` + `OPTIONS` (with `Origin: https://example.invalid`) with 10s timeout, redirects disabled, inspecting security headers, CORS, cookies, and server disclosure headers.
   - `runDepAudit`: detects `pnpm-lock.yaml` / `package-lock.json` and runs `pnpm audit --json` / `npm audit --json` (45s timeout, read-only, parses JSON even on non-zero exit code).
   - `runLocalStaticTools`: checks `node_modules/.bin/tsc` (if `tsconfig.json` exists) and `node_modules/.bin/expo-doctor` (never runs `npx` downloads; 60s timeout; caps output to 30 lines).
   - `FormatMarkdown()` caps final markdown to ~4,000 chars for prompt injection.

- [ ] **Step 4: Run tests**

Run: `go test ./pkg/audit/... -count=1 -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add pkg/audit/collect.go pkg/audit/collect_test.go pkg/audit/checks.go pkg/audit/checks_test.go
git commit -m "feat(audit): add Expo/WebApp collector and loopback passive pre-checks"
```

---

### Task 4: Ollama Preflight, RAM Guard, Context Budgeting, Batching & Resume

**Files:**
- Create: `pkg/audit/ollama.go`
- Modify: `pkg/audit/client.go`
- Modify: `pkg/audit/scan.go`
- Test: `pkg/audit/scan_test.go`

**Interfaces:**
- Consumes: `LoadSkills`, `CollectPaths`, `ReadSnippet`, `RunPassiveChecks`
- Produces:
  - `OllamaClient` (`Tags(ctx)`, `Unload(ctx, model)`, `Reachable(ctx)`) and `AvailableRAMBytes() uint64` in `pkg/audit/ollama.go`
  - `(*Client).Complete(ctx context.Context, agent, system, user string, maxTokens int) (string, error)` in `pkg/audit/client.go`
  - `ScanOptions` extended with `OllamaURL`, `SkillsDir`, `LocalURL`, `PassiveChecks bool`, `SkipHeavy bool`, `ResumeDir string`, `Progress func(ProgressEvent)` in `pkg/audit/scan.go`
  - `RunResult{RunDir, ReportPath string, CompletedRoles []string, Warnings []string}` returned by `Run(ctx, opt)`

- [ ] **Step 1: Write failing tests in `pkg/audit/scan_test.go`**

Write five tests using `httptest.Server` mocks for both the audit proxy and Ollama:
1. `TestRun_PreflightFailsWithMissingModelHint`: mock Ollama `/api/tags` returns only `drana-infinity-3b`; asserts `Run` fails before calling proxy and error mentions `ollama pull`.
2. `TestRun_BatchesCodeWithinContextBudgetAndUnloadsBetweenRoles`: creates a temp Expo repo with 6 `.tsx` files of 4 KB each and a skill with `context_budget_chars: 7000` (so files cannot fit in one prompt); asserts `sast` sends multiple sequential batches, every single request payload length respects the budget, and Ollama `/api/generate` with `keep_alive: 0` is called after each role completes.
3. `TestRun_HandlesOversizedSingleFileWithoutLoop`: creates one 20 KB `.tsx` file with `context_budget_chars: 4000`; asserts snippet is cleanly truncated to fit in 1 batch without looping or failing.
4. `TestRun_CheckpointsAndResumesAfterMidRunOllamaCrash`: mock proxy succeeds on `triage` and `sast`, then mock Ollama shuts down before `crypto`; asserts `Run` returns an explicit Ollama-unreachable error, `01-triage.md` and `02-sast.md` exist on disk, and re-running with `ResumeDir` skips `triage` and `sast` (0 calls for them) and finishes `crypto` and `report`.
5. `TestRun_SkipHeavySkipsDeepWhenLowRAM`: sets `SkipHeavy: true` (or injects small `availableRAMFn`); asserts `audit-deep` is skipped with a warning recorded in `RunResult.Warnings`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./pkg/audit -run 'TestRun_' -v`
Expected: FAIL.

- [ ] **Step 3: Implement `pkg/audit/ollama.go`, update `pkg/audit/client.go` & `pkg/audit/scan.go`**

1. Create `pkg/audit/ollama.go`:
   - `OllamaTag{Name string, Size int64}` parsed from `GET <ollamaURL>/api/tags`.
   - `Unload(ctx, model)` sending `POST <ollamaURL>/api/generate` with `{"model": model, "keep_alive": 0}` (10s timeout, best-effort).
   - `AvailableRAMBytes()` parsing `MemAvailable:` from `/proc/meminfo` on Linux (returns 0 if unavailable).
2. Update `pkg/audit/client.go`:
   - Add `MaxTokens int` (`json:"max_tokens,omitempty"`) to `chatRequest` and pass `maxTokens` in `Complete`.
3. Update `pkg/audit/scan.go`:
   - Load roles via `LoadSkills(opt.SkillsDir)`, filter by `opt.Roles`, skip `role.Heavy` when `opt.SkipHeavy` is true, and emit RAM warning when model size exceeds `AvailableRAMBytes()`.
   - Create run directory `<out>/<repoName>-YYYY-MM-DD-HHMMSS/` (or reuse `opt.ResumeDir`).
   - Run `RunPassiveChecks` once (or reuse `00-passive-checks.md` on resume).
   - For each role: if `<NN>-<role.ID>.md` exists on resume, load it and skip; otherwise verify `ollama.Reachable(ctx)`, execute `manifest` / `batched_code` / `synthesis` within `role.ContextBudgetChars` (with per-snippet cap `min(6*1024, max(1024, availableBudget-512))`), write `<NN>-<role.ID>.md`, update `status.json`, emit `ProgressEvent`, and call `ollama.Unload(ctx, role.Model)`.
   - Write final combined `report.md` and mark `status.json` as `"done"`.

- [ ] **Step 4: Run tests**

Run: `go test ./pkg/audit/... -count=1 -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add pkg/audit/ollama.go pkg/audit/client.go pkg/audit/scan.go pkg/audit/scan_test.go
git commit -m "feat(audit): add Ollama preflight, RAM guard, chunked batching, unload and resume"
```

---

### Task 5: Audit CLI Subcommands & Documentation

**Files:**
- Modify: `cmd/free-llm-proxy/audit.go`
- Test: `cmd/free-llm-proxy/audit_test.go`
- Modify: `docs/AUDIT-LOCAL.md`
- Modify: `package.json`

**Interfaces:**
- Consumes: `audit.LoadSkills`, `audit.ValidateConfigAlignment`, `audit.InstallSkills`, `audit.NewOllamaClient`, `audit.AvailableRAMBytes`, `audit.Run`
- Produces:
  - CLI subcommands:
    - `free-llm-proxy audit start [--port 8090] [--config ...]`
    - `free-llm-proxy audit status [--port 8090] [--ollama ...] [--skills-dir ...] [--json]`
    - `free-llm-proxy audit skills [--ollama ...] [--skills-dir ...] [--json]`
    - `free-llm-proxy audit install-skills [--target claude|antigravity|both] [--scope user|project] [--force]`
    - `free-llm-proxy audit scan --root <path> [--local-url ...] [--no-passive-checks] [--skip-heavy] [--resume ...] [--json-progress] ...`

- [ ] **Step 1: Write failing tests in `cmd/free-llm-proxy/audit_test.go`**

Write two tests:
1. `TestAuditStatusJSON`: mocks `/health` (200) and Ollama `/api/tags`; runs `audit status --json`; asserts valid JSON containing `running: true`, `ollama_reachable: true`, `available_ram_bytes`, `skills` array with 6 items and `installed` flags.
2. `TestAuditSkillsJSON`: runs `audit skills --skills-dir ../../skills --json`; asserts 6 skills with expected `id`, `agent`, `model`, `order`, `heavy`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./cmd/free-llm-proxy -run 'TestAudit' -v`
Expected: FAIL.

- [ ] **Step 3: Implement CLI subcommands in `cmd/free-llm-proxy/audit.go` and update docs**

1. Add `auditStatusCommand()`, `auditSkillsCommand()`, `auditInstallSkillsCommand()` and update `auditScanCommand()` flags (`--ollama`, `--skills-dir`, `--local-url`, `--no-passive-checks`, `--skip-heavy`, `--resume`, `--json-progress`) in `cmd/free-llm-proxy/audit.go`.
2. When `--json-progress` is set on `audit scan`, marshal each `audit.ProgressEvent` as one JSON line to stdout (and human progress to stderr otherwise).
3. Update `docs/AUDIT-LOCAL.md` and add `"audit:skills"` / `"audit:install-skills"` scripts in `package.json`.

- [ ] **Step 4: Run full Go test suite and build binary**

Run: `go test ./... -count=1 && make build-proxy`
Expected: All Go packages PASS and `./bin/free-llm-proxy audit skills` prints the 6 roles cleanly.

- [ ] **Step 5: Commit**

```bash
git add cmd/free-llm-proxy/audit.go cmd/free-llm-proxy/audit_test.go docs/AUDIT-LOCAL.md package.json
git commit -m "feat(cli): add audit status, skills, install-skills and scan flags"
```

---

### Task 6: Tauri Desktop « Audit Local » Mode (`src-tauri/` + `ui/`)

**Files:**
- Create: `src-tauri/src/audit.rs`
- Modify: `src-tauri/src/main.rs`
- Modify: `src-tauri/tauri.conf.json`
- Create: `ui/audit.js`
- Modify: `ui/index.html`
- Modify: `ui/i18n.js`
- Modify: `ui/controls.css`

**Interfaces:**
- Consumes: `free-llm-proxy audit start|status|scan --json-progress`, `super::proxy_command`, `super::data_dir`
- Produces:
  - Tauri commands:
    - `audit_router(action: String, port: Option<u16>) -> Result<String, String>` (returns `audit status --json` payload)
    - `audit_list_repos(base_dir: Option<String>) -> Result<Vec<RepoEntry>, String>` (scans `~/Documents/GitHub` and `~/github`, flags Expo/WebApp repos)
    - `audit_scan(action: String, root: Option<String>, local_url: Option<String>, roles: Option<Vec<String>>, passive_checks: Option<bool>, skip_heavy: Option<bool>, max_files: Option<u32>, port: Option<u16>) -> Result<AuditScanStatus, String>`
    - `open_local_path(path: String) -> Result<(), String>` (strictly canonicalized inside `~/.free-llm-proxy-router/audit-reports`)

- [ ] **Step 1: Write Rust unit tests inside `src-tauri/src/audit.rs`**

Include `#[cfg(test)] mod tests` with:
1. `test_open_local_path_rejects_escape_and_symlink`: creates temp `audit-reports` dir, a valid `report.md` inside it, a file outside it, and a symlink inside pointing outside; asserts `validate_report_path` accepts `report.md` and rejects `../outside.txt` and the escaping symlink.
2. `test_detect_repo_kind_identifies_expo_and_webapp`: creates temp dirs with `app.json` + `package.json` (`expo`) vs plain `package.json` vs Go repo; asserts `detect_repo_kind` labels them `"expo"`, `"webapp"`, `"other"`.

- [ ] **Step 2: Implement `src-tauri/src/audit.rs`, register in `src-tauri/src/main.rs`, and update `src-tauri/tauri.conf.json`**

1. Implement `AuditRouter` and `AuditScan` managed states in `src-tauri/src/audit.rs`:
   - `audit_router` manages the `free-llm-proxy audit start --port <port>` child process and delegates status to `free-llm-proxy audit status --port <port> --json`.
   - `audit_list_repos` scans `~/Documents/GitHub` and `~/github` (or `base_dir`), deduplicating by canonical path and returning `{ name, path, kind }`.
   - `audit_scan` spawns `free-llm-proxy audit scan --out <data_dir>/audit-reports --json-progress ...`, reads stdout lines on a background thread updating `AuditScanStatus` (`running`, `current_role`, `batch`, `total_batches`, `completed_roles`, `report_path`, `run_dir`, `logs`, `error`), and cleanly stops on `action == "stop"` or `RunEvent::Exit`.
   - `open_local_path` validates via `validate_report_path` against `<data_dir>/audit-reports` and opens with `app.opener().open_path(...)`.
2. Register `.manage(audit::AuditRouter::default())`, `.manage(audit::AuditScan::default())`, all 4 commands in `invoke_handler!`, and stop both on `RunEvent::Exit` in `src-tauri/src/main.rs`.
3. Add `configs/config.audit-local.yaml`, `configs/catalog.audit-local.json`, and `skills/` to `bundle.resources` in `src-tauri/tauri.conf.json`.

- [ ] **Step 3: Build `#audit-local` desktop panel in `ui/index.html`, `ui/audit.js`, `ui/i18n.js`, `ui/controls.css`**

1. Add sidebar link `#audit-local` and section `#audit-local` in `ui/index.html` (including `<script src="./audit.js"></script>`).
2. Implement `ui/audit.js` (same vanilla IIFE pattern as `ui/production.js` and `ui/cursor-tunnel.js`):
   - Router toggle (port `8090`), Ollama status & available RAM badge.
   - GitHub repo selector dropdown (from `audit_list_repos`) + manual path input (persisted in `localStorage`), optional `http://127.0.0.1:8081` local URL input, passive checks checkbox, and skip-heavy checkbox (auto-checked if `available_ram_bytes < 10 GiB`).
   - 6-row LLM+Skill checklist showing order, skill name, Ollama model tag, installed/missing badge, and live turn status (`waiting` / `running (lot X/Y)` / `done` / `error`).
   - Start/Stop scan button, compact live log box, and **Open report** button calling `open_local_path`.
3. Add full EN and FR translations for all `audit.*` keys in `ui/i18n.js` and minimal styles in `ui/controls.css`.

- [ ] **Step 4: Run Rust tests, Go tests, and JS syntax check**

Run: `cargo test --manifest-path src-tauri/Cargo.toml && node --check ui/audit.js && node --check ui/i18n.js && go test ./... -count=1 && make build-proxy`
Expected: All Rust tests, JS syntax checks, Go tests, and proxy build PASS.

- [ ] **Step 5: Commit**

```bash
git add src-tauri/src/audit.rs src-tauri/src/main.rs src-tauri/tauri.conf.json ui/audit.js ui/index.html ui/i18n.js ui/controls.css
git commit -m "feat(desktop): add Local Ollama Audit Mode panel and Tauri commands"
```
