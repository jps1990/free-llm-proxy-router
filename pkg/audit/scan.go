package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Limits of a Full scan.
const (
	fullMaxFiles       = 2000
	fullMaxFileBytes   = 250 * 1024
	fullBatchChars     = 300_000
	fullSynthesisChars = 500_000
	fullOutputTokens   = 16000
)

// ScanOptions controls a sequential multi-model defensive audit run.
type ScanOptions struct {
	Root          string
	ProxyURL      string
	OllamaURL     string
	SkipOllama    bool // skip Ollama preflight/unload (e.g. when using fast cloud router :8080)
	SkillsDir     string
	OutDir        string
	ResumeDir     string
	LocalURL      string // optional loopback dev server URL for passive HTTP header checks
	PassiveChecks bool
	SkipHeavy     bool
	MaxFiles      int
	// Exclude lists root-relative files or directories to leave out.
	Exclude []string
	// Full reviews every git-tracked file but Markdown, whole, in large batches. It needs
	// models with a large context window.
	Full bool
	// Roles filters pipeline steps by Role.ID; empty = all.
	Roles []string
	// ModelOverrides optionally overrides the proxy model/agent sent per Role.ID
	// (e.g. "sast": "ollama-local/qwen2.5-coder:7b" or "sast": "coding").
	ModelOverrides map[string]string
	// Progress receives structured lifecycle events during the scan.
	Progress func(ProgressEvent)
}

// ProgressEvent describes one step in the audit pipeline for CLI/UI consumers.
type ProgressEvent struct {
	Type           string   `json:"type"` // preflight | passive_checks | role_start | batch_start | role_done | role_skipped | model_unloaded | done | error
	Role           string   `json:"role,omitempty"`
	Model          string   `json:"model,omitempty"`
	Batch          int      `json:"batch,omitempty"`
	TotalBatches   int      `json:"total_batches,omitempty"`
	Message        string   `json:"message,omitempty"`
	RunDir         string   `json:"run_dir,omitempty"`
	ReportPath     string   `json:"report_path,omitempty"`
	CompletedRoles []string `json:"completed_roles,omitempty"`
	Timestamp      string   `json:"timestamp"`
}

// RunStatus is persisted to status.json inside the run directory.
type RunStatus struct {
	State          string   `json:"state"` // running | done | error
	Root           string   `json:"root"`
	CurrentRole    string   `json:"current_role,omitempty"`
	Batch          int      `json:"batch,omitempty"`
	TotalBatches   int      `json:"total_batches,omitempty"`
	CompletedRoles []string `json:"completed_roles"`
	SkippedRoles   []string `json:"skipped_roles,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
	RunDir         string   `json:"run_dir"`
	ReportPath     string   `json:"report_path,omitempty"`
	Error          string   `json:"error,omitempty"`
	UpdatedAt      string   `json:"updated_at"`
}

// FindingEntry is a structured summary entry written to findings.json.
type FindingEntry struct {
	Role     string `json:"role"`
	Model    string `json:"model"`
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
}

// RunResult summarizes a completed (or partially checkpointed) audit run.
type RunResult struct {
	RunDir         string
	ReportPath     string
	CompletedRoles []string
	Warnings       []string
}

// Run executes the sequential skill-backed audit pipeline and writes per-role
// checkpoints, status.json, findings.json, and report.md.
func Run(ctx context.Context, opt ScanOptions) (RunResult, error) {
	var res RunResult
	if opt.Root == "" {
		opt.Root = "."
	}
	if opt.ProxyURL == "" {
		opt.ProxyURL = "http://127.0.0.1:8090"
	}
	if opt.OutDir == "" {
		opt.OutDir = "audit-reports"
	}
	if opt.MaxFiles <= 0 {
		opt.MaxFiles = 35
	}
	if opt.Full {
		opt.MaxFiles = fullMaxFiles
		// Passive checks report on files a full scan must not send (untracked,
		// excluded).
		opt.PassiveChecks = false
	}

	root, err := filepath.Abs(opt.Root)
	if err != nil {
		return res, err
	}

	emit := func(ev ProgressEvent) {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
		if opt.Progress != nil {
			opt.Progress(ev)
		}
	}

	allRoles, err := LoadSkills(opt.SkillsDir)
	if err != nil {
		err = fmt.Errorf("load skills: %w", err)
		emit(ProgressEvent{Type: "error", Message: err.Error()})
		return res, err
	}
	roles, err := filterRolesFrom(allRoles, opt.Roles)
	if err != nil {
		emit(ProgressEvent{Type: "error", Message: err.Error()})
		return res, err
	}

	// Apply heavy-model skip and per-role overrides before preflight.
	var activeRoles []Role
	var skippedRoles []string
	for _, r := range roles {
		if r.Heavy && opt.SkipHeavy {
			skippedRoles = append(skippedRoles, r.ID)
			w := fmt.Sprintf("rôle lourd %q (%s) ignoré (--skip-heavy)", r.ID, r.Model)
			res.Warnings = append(res.Warnings, w)
			emit(ProgressEvent{Type: "role_skipped", Role: r.ID, Model: r.Model, Message: w})
			continue
		}
		if override, ok := opt.ModelOverrides[r.ID]; ok && strings.TrimSpace(override) != "" {
			r.Agent = strings.TrimSpace(override)
			r.Model = strings.TrimPrefix(strings.TrimSpace(override), "ollama-local/")
		}
		if opt.Full {
			if r.Mode == "synthesis" {
				r.ContextBudgetChars = fullSynthesisChars
			} else {
				r.ContextBudgetChars = fullBatchChars
			}
			r.MaxOutputTokens = fullOutputTokens
		}
		activeRoles = append(activeRoles, r)
	}
	if len(activeRoles) == 0 {
		err = fmt.Errorf("no audit roles selected after filtering")
		emit(ProgressEvent{Type: "error", Message: err.Error()})
		return res, err
	}

	// Preflight proxy health.
	cli := NewClient(opt.ProxyURL)
	if err := cli.Healthy(ctx); err != nil {
		err = fmt.Errorf("audit proxy not reachable at %s: %w (run: free-llm-proxy audit start)", opt.ProxyURL, err)
		emit(ProgressEvent{Type: "error", Message: err.Error()})
		return res, err
	}

	// Preflight Ollama installed models & RAM headroom when using Ollama.
	var ollama *OllamaClient
	if !opt.SkipOllama {
		ollama = NewOllamaClient(opt.OllamaURL)
		tags, err := ollama.Tags(ctx)
		if err != nil {
			err = fmt.Errorf("ollama unreachable at %s: %w (start Ollama or pass --skip-ollama)", ollama.BaseURL, err)
			emit(ProgressEvent{Type: "error", Message: err.Error()})
			return res, err
		}
		availRAM := AvailableRAMBytes()
		var missing []string
		for _, r := range activeRoles {
			if _, overridden := opt.ModelOverrides[r.ID]; overridden && !strings.Contains(r.Model, ":") {
				continue // strategy name override (e.g. "coding")
			}
			tag, ok := HasTag(tags, r.Model)
			if !ok {
				missing = append(missing, r.Model)
				continue
			}
			if availRAM > 0 && tag.Size > 0 && uint64(tag.Size) > availRAM {
				res.Warnings = append(res.Warnings, fmt.Sprintf(
					"RAM disponible (%.1f Go) inférieure à la taille de %s (%.1f Go) — utilisez --skip-heavy si Ollama manque de mémoire",
					float64(availRAM)/(1<<30), r.Model, float64(tag.Size)/(1<<30),
				))
			}
		}
		if len(missing) > 0 {
			var cmds []string
			for _, m := range missing {
				cmds = append(cmds, "ollama pull "+m)
			}
			err = fmt.Errorf("modèles Ollama manquants: %s — installez-les avec: %s", strings.Join(missing, ", "), strings.Join(cmds, " && "))
			emit(ProgressEvent{Type: "error", Message: err.Error()})
			return res, err
		}
		emit(ProgressEvent{Type: "preflight", Message: fmt.Sprintf("Ollama prêt (%d rôles sélectionnés)", len(activeRoles))})
	} else {
		emit(ProgressEvent{Type: "preflight", Message: fmt.Sprintf("Mode routeur direct sans preflight Ollama (%d rôles)", len(activeRoles))})
	}

	// Prepare or resume run directory.
	runDir := opt.ResumeDir
	if runDir == "" {
		repoSlug := sanitizeSlug(filepath.Base(root))
		runDir = filepath.Join(opt.OutDir, fmt.Sprintf("%s-%s", repoSlug, time.Now().Format("2006-01-02-150405")))
	}
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return res, err
	}
	res.RunDir = runDir

	status := RunStatus{
		State:        "running",
		Root:         root,
		SkippedRoles: skippedRoles,
		Warnings:     res.Warnings,
		RunDir:       runDir,
	}
	saveStatus := func() {
		status.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		if b, err := json.MarshalIndent(status, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(runDir, "status.json"), b, 0o644)
		}
	}
	saveStatus()

	// Collect repo paths (Expo / WebApp prioritized, symlink-safe).
	collect := collectOptions{exclude: opt.Exclude, maxFileBytes: defaultMaxFileBytes}
	maxSnippetBytes := 6 * 1024
	var paths, tooLarge []string
	if opt.Full {
		collect.maxFileBytes, maxSnippetBytes = fullMaxFileBytes, fullMaxFileBytes
		collect.skipMarkdown = true
	}
	// In a git repository only tracked files are sent, so local untracked files
	// (service accounts, dumps) never reach a model.
	if opt.Full || inGitRepo(root) {
		collect.only, err = gitTracked(root)
	} else {
		collect.skipSecretNames = true
	}
	if err == nil {
		paths, tooLarge, err = collectPaths(root, opt.MaxFiles, collect)
	}
	if err != nil {
		status.State = "error"
		status.Error = err.Error()
		saveStatus()
		return res, err
	}
	if len(paths) == 0 {
		err = fmt.Errorf("no source files collected under %s (in a git repository only tracked files are read: git add them first)", root)
		status.State = "error"
		status.Error = err.Error()
		saveStatus()
		return res, err
	}

	// Passive local pre-checks (reused on resume if already present).
	passivePath := filepath.Join(runDir, "00-passive-checks.md")
	passiveMD := ""
	if opt.ResumeDir != "" && !opt.Full {
		if existing, rerr := os.ReadFile(passivePath); rerr == nil {
			passiveMD = string(existing)
		}
	}
	if passiveMD == "" && !opt.Full {
		emit(ProgressEvent{Type: "passive_checks", RunDir: runDir, Message: "Exécution des contrôles passifs locaux…"})
		passiveRes, perr := RunPassiveChecks(ctx, PassiveCheckOptions{
			Root:     root,
			LocalURL: opt.LocalURL,
			Enabled:  opt.PassiveChecks,
			Allow:    collect.allows,
		})
		if perr != nil {
			status.State = "error"
			status.Error = perr.Error()
			saveStatus()
			return res, perr
		}
		passiveMD = passiveRes.FormatMarkdown()
		_ = os.WriteFile(passivePath, []byte(passiveMD), 0o644)
	}

	var reportLog strings.Builder
	reportLog.WriteString(fmt.Sprintf("# Audit de sécurité défensif — %s\n\n", root))
	reportLog.WriteString(fmt.Sprintf("- Fichiers inventoriés : %d (max analysés en profondeur : %d)\n", len(paths), opt.MaxFiles))
	if len(res.Warnings) > 0 {
		reportLog.WriteString("- Avertissements :\n")
		for _, w := range res.Warnings {
			reportLog.WriteString("  - " + w + "\n")
		}
	}
	reportLog.WriteString("\n" + passiveMD + "\n")

	if len(tooLarge) > 0 {
		reportLog.WriteString(fmt.Sprintf("- Fichiers non analysés (plus de %d Ko) : %s\n", collect.maxFileBytes/1024, strings.Join(tooLarge, ", ")))
	}
	manifest := strings.Join(paths, "\n")
	analyzePaths := paths
	if len(paths) > opt.MaxFiles {
		analyzePaths = paths[:opt.MaxFiles]
	}

	var allFindings []FindingEntry
	roleOutputs := map[string]string{}

	for _, role := range activeRoles {
		select {
		case <-ctx.Done():
			status.State = "error"
			status.Error = ctx.Err().Error()
			saveStatus()
			return res, ctx.Err()
		default:
		}

		checkpointFile := filepath.Join(runDir, fmt.Sprintf("%02d-%s.md", role.Order, role.ID))
		if opt.ResumeDir != "" {
			if existing, rerr := os.ReadFile(checkpointFile); rerr == nil && len(strings.TrimSpace(string(existing))) > 0 {
				out := string(existing)
				roleOutputs[role.ID] = out
				reportLog.WriteString(fmt.Sprintf("\n\n## %s — %s\n\n%s\n", role.ID, role.Title, out))
				allFindings = append(allFindings, extractFindings(role.ID, role.Model, out)...)
				res.CompletedRoles = append(res.CompletedRoles, role.ID)
				status.CompletedRoles = res.CompletedRoles
				if role.ID == "triage" && !opt.Full {
					if picked := pickPathsFromTriage(analyzePaths, out, opt.MaxFiles); len(picked) > 0 {
						analyzePaths = picked
					}
				}
				emit(ProgressEvent{Type: "role_done", Role: role.ID, Model: role.Model, RunDir: runDir, CompletedRoles: res.CompletedRoles, Message: "Repris depuis checkpoint"})
				saveStatus()
				continue
			}
		}

		// Re-verify Ollama is still alive before starting the next role.
		if ollama != nil {
			if err := ollama.Reachable(ctx); err != nil {
				err = fmt.Errorf("role %s: Ollama stopped/unreachable at %s: %w (checkpoints saved in %s)", role.ID, ollama.BaseURL, err, runDir)
				status.State = "error"
				status.CurrentRole = role.ID
				status.Error = err.Error()
				saveStatus()
				emit(ProgressEvent{Type: "error", Role: role.ID, RunDir: runDir, Message: err.Error()})
				return res, err
			}
		}

		status.CurrentRole = role.ID
		status.Batch = 1
		status.TotalBatches = 1
		saveStatus()
		emit(ProgressEvent{Type: "role_start", Role: role.ID, Model: role.Model, RunDir: runDir, Message: role.Title})

		out, runErr := executeRole(ctx, cli, root, manifest, passiveMD, roleOutputs, analyzePaths, role, maxSnippetBytes, func(batch, total int) {
			status.Batch = batch
			status.TotalBatches = total
			saveStatus()
			emit(ProgressEvent{
				Type:         "batch_start",
				Role:         role.ID,
				Model:        role.Model,
				Batch:        batch,
				TotalBatches: total,
				RunDir:       runDir,
				Message:      fmt.Sprintf("%s — lot %d/%d", role.Title, batch, total),
			})
		})

		// Always unload the finished Ollama model before moving to the next role.
		if ollama != nil {
			_ = ollama.Unload(context.Background(), role.Model)
			emit(ProgressEvent{Type: "model_unloaded", Role: role.ID, Model: role.Model, RunDir: runDir})
		}

		if runErr != nil {
			err = fmt.Errorf("role %s: %w", role.ID, runErr)
			status.State = "error"
			status.Error = err.Error()
			saveStatus()
			emit(ProgressEvent{Type: "error", Role: role.ID, RunDir: runDir, Message: err.Error()})
			return res, err
		}

		_ = os.WriteFile(checkpointFile, []byte(out), 0o644)
		roleOutputs[role.ID] = out
		reportLog.WriteString(fmt.Sprintf("\n\n## %s — %s\n\n%s\n", role.ID, role.Title, out))
		allFindings = append(allFindings, extractFindings(role.ID, role.Model, out)...)
		if fb, ferr := json.MarshalIndent(allFindings, "", "  "); ferr == nil {
			_ = os.WriteFile(filepath.Join(runDir, "findings.json"), fb, 0o644)
		}

		res.CompletedRoles = append(res.CompletedRoles, role.ID)
		status.CompletedRoles = res.CompletedRoles
		if role.ID == "triage" && !opt.Full {
			if picked := pickPathsFromTriage(analyzePaths, out, opt.MaxFiles); len(picked) > 0 {
				analyzePaths = picked
			}
		}
		saveStatus()
		emit(ProgressEvent{Type: "role_done", Role: role.ID, Model: role.Model, RunDir: runDir, CompletedRoles: res.CompletedRoles, Message: "Terminé"})
	}

	// Always write findings.json even if 0 structured lines matched.
	if allFindings == nil {
		allFindings = []FindingEntry{}
	}
	if fb, ferr := json.MarshalIndent(allFindings, "", "  "); ferr == nil {
		_ = os.WriteFile(filepath.Join(runDir, "findings.json"), fb, 0o644)
	}

	reportPath := filepath.Join(runDir, "report.md")
	if err := os.WriteFile(reportPath, []byte(reportLog.String()), 0o644); err != nil {
		return res, err
	}
	res.ReportPath = reportPath
	status.State = "done"
	status.CurrentRole = ""
	status.ReportPath = reportPath
	saveStatus()
	emit(ProgressEvent{Type: "done", RunDir: runDir, ReportPath: reportPath, CompletedRoles: res.CompletedRoles, Message: "Audit terminé"})
	return res, nil
}

func executeRole(
	ctx context.Context,
	cli *Client,
	root, manifest, passiveMD string,
	roleOutputs map[string]string,
	analyzePaths []string,
	role Role,
	maxSnippetBytes int,
	onBatch func(batch, total int),
) (string, error) {
	budget := role.ContextBudgetChars
	if budget <= 2000 {
		budget = 8000
	}
	// Reserve space for the skill's system prompt so system + user stay inside budget.
	budget -= len(role.SystemBrief) + 256
	if budget < 2000 {
		budget = 2000
	}

	switch role.Mode {
	case "manifest":
		header := fmt.Sprintf("Dépôt: %s\n\n%s\n\nListe des chemins:\n", root, trimTo(passiveMD, budget/3))
		rem := budget - len(header)
		if rem < 1024 {
			rem = 1024
		}
		user := header + trimTo(manifest, rem)
		return cli.Complete(ctx, role.Agent, role.SystemBrief, user, role.MaxOutputTokens)

	case "batched_code":
		prefixBudget := budget / 4
		if prefixBudget > 3000 {
			prefixBudget = 3000
		}
		var prefix strings.Builder
		prefix.WriteString(fmt.Sprintf("Dépôt: %s\n", root))
		if passiveMD != "" {
			prefix.WriteString(trimTo(passiveMD, prefixBudget/2))
			prefix.WriteString("\n")
		}
		if triage, ok := roleOutputs["triage"]; ok && triage != "" {
			prefix.WriteString("Résumé triage:\n")
			prefix.WriteString(trimTo(triage, prefixBudget/2))
			prefix.WriteString("\n")
		}
		prefixStr := prefix.String()
		codeBudget := budget - len(prefixStr) - 256
		if codeBudget < 1500 {
			codeBudget = 1500
		}
		maxSnippet := codeBudget - 128
		if maxSnippet > maxSnippetBytes {
			maxSnippet = maxSnippetBytes
		}
		if maxSnippet < 512 {
			maxSnippet = 512
		}

		batches := buildFileBatches(root, analyzePaths, codeBudget, maxSnippet)
		if len(batches) == 0 {
			return "Aucun fichier lisible à analyser.", nil
		}
		var parts []string
		for i, batch := range batches {
			if onBatch != nil {
				onBatch(i+1, len(batches))
			}
			user := fmt.Sprintf("%s\nLot %d/%d — Extraits de code:\n%s", prefixStr, i+1, len(batches), batch)
			out, err := cli.Complete(ctx, role.Agent, role.SystemBrief, user, role.MaxOutputTokens)
			// One bad answer (empty, provider hiccup) must not end a long run.
			if err != nil && ctx.Err() == nil {
				out, err = cli.Complete(ctx, role.Agent, role.SystemBrief, user, role.MaxOutputTokens)
			}
			if err != nil {
				return "", fmt.Errorf("batch %d/%d: %w", i+1, len(batches), err)
			}
			if len(batches) > 1 {
				parts = append(parts, fmt.Sprintf("### Lot %d/%d\n\n%s", i+1, len(batches), out))
			} else {
				parts = append(parts, out)
			}
		}
		return strings.Join(parts, "\n\n"), nil

	default: // synthesis
		digest := buildSynthesisDigest(root, passiveMD, roleOutputs, budget)
		return cli.Complete(ctx, role.Agent, role.SystemBrief, digest, role.MaxOutputTokens)
	}
}

func buildFileBatches(root string, paths []string, codeBudget, maxSnippet int) []string {
	var batches []string
	var cur strings.Builder
	for _, p := range paths {
		snip, err := ReadSnippet(root, p, maxSnippet)
		if err != nil || strings.TrimSpace(snip) == "" {
			continue
		}
		block := fmt.Sprintf("\n--- FILE: %s ---\n%s\n", p, snip)
		if len(block) > codeBudget {
			block = block[:codeBudget] + "\n… [tronqué]\n"
		}
		if cur.Len() > 0 && cur.Len()+len(block) > codeBudget {
			batches = append(batches, cur.String())
			cur.Reset()
		}
		cur.WriteString(block)
	}
	if cur.Len() > 0 {
		batches = append(batches, cur.String())
	}
	return batches
}

func buildSynthesisDigest(root, passiveMD string, roleOutputs map[string]string, budget int) string {
	order := []string{"triage", "sast", "crypto", "redteam", "deep"}
	var sections []string
	if passiveMD != "" {
		sections = append(sections, passiveMD)
	}
	for _, id := range order {
		if txt := strings.TrimSpace(roleOutputs[id]); txt != "" {
			sections = append(sections, fmt.Sprintf("## Étape %s\n\n%s", id, txt))
		}
	}
	header := fmt.Sprintf("Dépôt: %s\n\nSynthèse des étapes précédentes:\n\n", root)
	if len(sections) == 0 {
		return header + "(aucune étape précédente)"
	}
	perSection := (budget - len(header)) / len(sections)
	if perSection < 1000 {
		perSection = 1000
	}
	var b strings.Builder
	b.WriteString(header)
	for _, s := range sections {
		b.WriteString(trimTo(s, perSection))
		b.WriteString("\n\n")
	}
	return trimTo(b.String(), budget)
}

func trimTo(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "\n… [tronqué]\n"
}

func filterRolesFrom(all []Role, want []string) ([]Role, error) {
	if len(want) == 0 {
		return all, nil
	}
	set := make(map[string]bool, len(want))
	for _, id := range want {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" {
			set[trimmed] = true
		}
	}
	if len(set) == 0 {
		return all, nil
	}
	var out []Role
	for _, r := range all {
		if set[r.ID] {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("unknown audit role(s): %s", strings.Join(want, ", "))
	}
	return out, nil
}

// pickPathsFromTriage prefers paths mentioned in the triage model output.
func pickPathsFromTriage(fallback []string, triage string, max int) []string {
	var picked []string
	seen := map[string]bool{}
	for _, p := range fallback {
		if strings.Contains(triage, p) && !seen[p] {
			picked = append(picked, p)
			seen[p] = true
		}
	}
	if len(picked) < 5 {
		return fallback
	}
	if len(picked) > max {
		picked = picked[:max]
	}
	return picked
}

var severityLineRe = regexp.MustCompile(`(?i)\b(critique|critical|haute|high|moyenne|medium|basse|low)\b`)

func extractFindings(roleID, model, markdown string) []FindingEntry {
	var out []FindingEntry
	for _, rawLine := range strings.Split(markdown, "\n") {
		line := strings.TrimSpace(rawLine)
		if len(line) < 12 {
			continue
		}
		if !(strings.HasPrefix(line, "-") || strings.HasPrefix(line, "*") || strings.HasPrefix(line, "|")) {
			continue
		}
		m := severityLineRe.FindStringSubmatch(line)
		if len(m) < 2 {
			continue
		}
		out = append(out, FindingEntry{
			Role:     roleID,
			Model:    model,
			Severity: strings.ToLower(m[1]),
			Summary:  truncate(line, 240),
		})
	}
	return out
}

func sanitizeSlug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return "repo"
	}
	return s
}
