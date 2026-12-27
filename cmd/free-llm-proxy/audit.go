package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/audit"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
	"github.com/spf13/cobra"
)

func auditCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Local Ollama security-audit router (port 8090), skills manager, and sequential Expo/WebApp scanner",
	}
	cmd.AddCommand(
		auditStartCommand(),
		auditStatusCommand(),
		auditSkillsCommand(),
		auditInstallSkillsCommand(),
		auditScanCommand(),
	)
	return cmd
}

func auditStartCommand() *cobra.Command {
	var auditPort int
	var cfgPath string
	start := &cobra.Command{
		Use:          "start",
		Short:        "Start the audit router on 127.0.0.1 (Ollama-only, default port 8090)",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cfgPath == "" {
				cfgPath = config.FindDataFile("config.audit-local.yaml", "")
			}
			// Run in-process so signals/kill from CLI or Tauri terminate the
			// listener directly without leaving an orphaned grandchild process.
			cfgFile = cfgPath
			if auditPort > 0 {
				port = auditPort
			}
			return runProxy(cmd, nil)
		},
	}
	start.Flags().IntVar(&auditPort, "port", 8090, "listen port")
	start.Flags().StringVar(&cfgPath, "config", "", "audit config file (default: configs/config.audit-local.yaml)")
	return start
}

type auditSkillStatus struct {
	ID                 string `json:"id"`
	Agent              string `json:"agent"`
	Model              string `json:"model"`
	Title              string `json:"title"`
	Order              int    `json:"order"`
	Mode               string `json:"mode"`
	ContextBudgetChars int    `json:"context_budget_chars"`
	MaxOutputTokens    int    `json:"max_output_tokens"`
	Heavy              bool   `json:"heavy"`
	Installed          bool   `json:"installed"`
	SizeBytes          int64  `json:"size_bytes,omitempty"`
	SkillPath          string `json:"skill_path,omitempty"`
}

type auditStatusPayload struct {
	Running           bool               `json:"running"`
	Port              int                `json:"port"`
	ProxyURL          string             `json:"proxy_url"`
	OllamaURL         string             `json:"ollama_url"`
	OllamaReachable   bool               `json:"ollama_reachable"`
	AvailableRAMBytes uint64             `json:"available_ram_bytes"`
	InstalledModels   []string           `json:"installed_models"`
	Skills            []auditSkillStatus `json:"skills"`
	AlignmentWarnings []string           `json:"alignment_warnings,omitempty"`
}

func buildSkillStatuses(roles []audit.Role, tags map[string]audit.OllamaTag) []auditSkillStatus {
	out := make([]auditSkillStatus, 0, len(roles))
	for _, r := range roles {
		tag, ok := audit.HasTag(tags, r.Model)
		out = append(out, auditSkillStatus{
			ID:                 r.ID,
			Agent:              r.Agent,
			Model:              r.Model,
			Title:              r.Title,
			Order:              r.Order,
			Mode:               r.Mode,
			ContextBudgetChars: r.ContextBudgetChars,
			MaxOutputTokens:    r.MaxOutputTokens,
			Heavy:              r.Heavy,
			Installed:          ok,
			SizeBytes:          tag.Size,
			SkillPath:          r.SkillPath,
		})
	}
	return out
}

func auditStatusCommand() *cobra.Command {
	var port int
	var proxyURL, ollamaURL, skillsDir string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check audit router health, Ollama installed models, RAM headroom, and skill alignment",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if proxyURL == "" {
				proxyURL = fmt.Sprintf("http://127.0.0.1:%d", port)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			roles, err := audit.LoadSkills(skillsDir)
			if err != nil {
				return err
			}
			cli := audit.NewClient(proxyURL)
			running := cli.Healthy(ctx) == nil

			ollama := audit.NewOllamaClient(ollamaURL)
			tags, oerr := ollama.Tags(ctx)
			ollamaOK := oerr == nil
			installedNames := make([]string, 0, len(tags))
			for name := range tags {
				installedNames = append(installedNames, name)
			}

			var alignWarnings []string
			cfgPath := config.FindDataFile("config.audit-local.yaml", "")
			catPath := config.FindDataFile("catalog.audit-local.json", "")
			if cfgPath != "" && catPath != "" {
				if w, werr := audit.ValidateConfigAlignment(roles, cfgPath, catPath); werr == nil {
					alignWarnings = w
				}
			}

			payload := auditStatusPayload{
				Running:           running,
				Port:              port,
				ProxyURL:          proxyURL,
				OllamaURL:         ollama.BaseURL,
				OllamaReachable:   ollamaOK,
				AvailableRAMBytes: audit.AvailableRAMBytes(),
				InstalledModels:   installedNames,
				Skills:            buildSkillStatuses(roles, tags),
				AlignmentWarnings: alignWarnings,
			}

			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(payload)
			}

			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "Audit router (%s): running=%v\n", payload.ProxyURL, payload.Running)
			fmt.Fprintf(w, "Ollama (%s): reachable=%v (models installed: %d)\n", payload.OllamaURL, payload.OllamaReachable, len(payload.InstalledModels))
			if payload.AvailableRAMBytes > 0 {
				fmt.Fprintf(w, "Available RAM: %.1f GiB\n", float64(payload.AvailableRAMBytes)/(1<<30))
			}
			for _, s := range payload.Skills {
				mark := "missing"
				if s.Installed {
					mark = "ready"
				}
				heavy := ""
				if s.Heavy {
					heavy = " [heavy]"
				}
				fmt.Fprintf(w, "  %d. %-8s %-28s %-42s [%s]%s\n", s.Order, s.ID, s.Agent, s.Model, mark, heavy)
			}
			for _, warn := range payload.AlignmentWarnings {
				fmt.Fprintf(w, "Warning: %s\n", warn)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&port, "port", 8090, "audit router port")
	cmd.Flags().StringVar(&proxyURL, "proxy", "", "override audit proxy URL (default http://127.0.0.1:<port>)")
	cmd.Flags().StringVar(&ollamaURL, "ollama", audit.DefaultOllamaURL, "Ollama API base URL")
	cmd.Flags().StringVar(&skillsDir, "skills-dir", "", "directory containing audit-* SKILL.md folders")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func auditSkillsCommand() *cobra.Command {
	var ollamaURL, skillsDir string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "skills",
		Short: "List per-LLM audit skills and check Ollama model availability",
		RunE: func(cmd *cobra.Command, _ []string) error {
			roles, err := audit.LoadSkills(skillsDir)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			tags, _ := audit.NewOllamaClient(ollamaURL).Tags(ctx)
			list := buildSkillStatuses(roles, tags)

			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(list)
			}
			w := cmd.OutOrStdout()
			for _, s := range list {
				status := "missing"
				if s.Installed {
					status = "installed"
				}
				fmt.Fprintf(w, "%d. %-8s agent=%-14s model=%-44s mode=%-12s budget=%d [%s]\n",
					s.Order, s.ID, s.Agent, s.Model, s.Mode, s.ContextBudgetChars, status)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&ollamaURL, "ollama", audit.DefaultOllamaURL, "Ollama API base URL")
	cmd.Flags().StringVar(&skillsDir, "skills-dir", "", "directory containing audit-* SKILL.md folders")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func auditInstallSkillsCommand() *cobra.Command {
	var skillsDir, target, scope string
	var force bool
	cmd := &cobra.Command{
		Use:   "install-skills",
		Short: "Symlink skills/audit-* into Antigravity (~/.gemini/config/skills) and/or Claude Code (~/.claude/skills)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			installed, err := audit.InstallSkills(skillsDir, target, scope, "", "", force)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "Installed %d skill symlink(s):\n", len(installed))
			for _, p := range installed {
				fmt.Fprintf(w, "  %s\n", p)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&skillsDir, "skills-dir", "", "source skills directory (default: skills/)")
	cmd.Flags().StringVar(&target, "target", "both", "target agent: claude | antigravity | both")
	cmd.Flags().StringVar(&scope, "scope", "user", "install scope for Claude: user (~/.claude/skills) | project (./.claude/skills)")
	cmd.Flags().BoolVar(&force, "force", false, "replace existing non-symlink directories")
	return cmd
}

func auditScanCommand() *cobra.Command {
	var root, proxyURL, ollamaURL, skillsDir, outDir, resumeDir, localURL string
	var maxFiles int
	var roles, overridesRaw []string
	var noPassiveChecks, skipHeavy, skipOllama, jsonProgress, full bool
	var exclude []string
	scan := &cobra.Command{
		Use:          "scan",
		Short:        "Run sequential multi-model defensive security audit on a repo",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			overrides := map[string]string{}
			for _, pair := range overridesRaw {
				k, v, ok := strings.Cut(pair, "=")
				if !ok || strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
					return fmt.Errorf("invalid --model-override %q (expected role=model)", pair)
				}
				overrides[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			outW := cmd.OutOrStdout()
			errW := cmd.ErrOrStderr()
			progress := func(ev audit.ProgressEvent) {
				if jsonProgress {
					if b, err := json.Marshal(ev); err == nil {
						fmt.Fprintln(outW, string(b))
					}
					return
				}
				switch ev.Type {
				case "preflight", "passive_checks", "role_skipped":
					fmt.Fprintf(errW, "audit: %s\n", ev.Message)
				case "role_start":
					fmt.Fprintf(errW, "audit: rôle %s (%s) — %s…\n", ev.Role, ev.Model, ev.Message)
				case "batch_start":
					if ev.TotalBatches > 1 {
						fmt.Fprintf(errW, "audit:   lot %d/%d…\n", ev.Batch, ev.TotalBatches)
					}
				case "role_done":
					fmt.Fprintf(errW, "audit: rôle %s terminé.\n", ev.Role)
				}
			}

			res, err := audit.Run(ctx, audit.ScanOptions{
				Root:           root,
				ProxyURL:       proxyURL,
				OllamaURL:      ollamaURL,
				SkipOllama:     skipOllama,
				SkillsDir:      skillsDir,
				OutDir:         outDir,
				ResumeDir:      resumeDir,
				LocalURL:       localURL,
				PassiveChecks:  !noPassiveChecks,
				SkipHeavy:      skipHeavy,
				MaxFiles:       maxFiles,
				Exclude:        exclude,
				Full:           full,
				Roles:          roles,
				ModelOverrides: overrides,
				Progress:       progress,
			})
			if err != nil {
				return err
			}
			if !jsonProgress {
				fmt.Fprintf(outW, "Rapport écrit: %s\n", res.ReportPath)
			}
			return nil
		},
	}
	scan.Flags().StringVar(&root, "root", ".", "repository root to scan (read-only)")
	scan.Flags().StringVar(&proxyURL, "proxy", "http://127.0.0.1:8090", "audit proxy base URL (or http://127.0.0.1:8080 with --skip-ollama)")
	scan.Flags().StringVar(&ollamaURL, "ollama", audit.DefaultOllamaURL, "Ollama API base URL (local or remote RunPod/Vast.ai/Tailscale)")
	scan.Flags().BoolVar(&skipOllama, "skip-ollama", false, "skip Ollama preflight and keep_alive unload (for main cloud router :8080)")
	scan.Flags().StringVar(&skillsDir, "skills-dir", "", "directory containing audit-* SKILL.md folders")
	scan.Flags().StringVar(&outDir, "out", "audit-reports", "output directory for run folders and markdown reports")
	scan.Flags().StringVar(&resumeDir, "resume", "", "resume an interrupted run directory without repeating completed roles")
	scan.Flags().StringVar(&localURL, "local-url", "", "optional loopback dev server URL (localhost/127.0.0.1) for passive HTTP header checks")
	scan.Flags().BoolVar(&noPassiveChecks, "no-passive-checks", false, "skip passive local checks (dependency audit, semgrep, gitleaks, HTTP headers)")
	scan.Flags().BoolVar(&skipHeavy, "skip-heavy", false, "skip heavy models (e.g. audit-deep / notmythos 27B) on low-RAM machines")
	scan.Flags().IntVar(&maxFiles, "max-files", 35, "max prioritized files for deep code review stages")
	scan.Flags().StringSliceVar(&exclude, "exclude", nil, "root-relative files or directories to leave out")
	scan.Flags().BoolVar(&full, "full", false, "review every git-tracked file but Markdown, in large batches (needs large-context models)")
	scan.Flags().StringSliceVar(&roles, "roles", nil, "subset of roles: triage,sast,crypto,redteam,deep,report")
	scan.Flags().StringArrayVar(&overridesRaw, "model-override", nil, "override model/agent for a role (repeatable, e.g. --model-override sast=coding)")
	scan.Flags().BoolVar(&jsonProgress, "json-progress", false, "emit newline-delimited JSON progress events to stdout")
	return scan
}
