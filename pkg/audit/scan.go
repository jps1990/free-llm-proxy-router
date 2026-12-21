package audit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ScanOptions controls a full multi-role audit run.
type ScanOptions struct {
	Root     string
	ProxyURL string
	OutDir   string
	MaxFiles int
	// Roles filters pipeline steps by Role.ID; empty = all.
	Roles []string
}

// Run executes the role pipeline and writes a markdown report.
func Run(ctx context.Context, opt ScanOptions) (reportPath string, err error) {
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

	root, err := filepath.Abs(opt.Root)
	if err != nil {
		return "", err
	}

	cli := NewClient(opt.ProxyURL)
	if err := cli.Healthy(ctx); err != nil {
		return "", fmt.Errorf("audit proxy not reachable at %s: %w (run: free-llm-proxy audit start)", opt.ProxyURL, err)
	}

	paths, err := CollectPaths(root, opt.MaxFiles)
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", fmt.Errorf("no source files collected under %s", root)
	}

	roles := filterRoles(opt.Roles)
	var log strings.Builder
	log.WriteString(fmt.Sprintf("# Audit local — %s\n\n", root))
	log.WriteString(fmt.Sprintf("Fichiers inventoriés: %d (max analysés en profondeur: %d)\n\n", len(paths), opt.MaxFiles))

	manifest := strings.Join(paths, "\n")
	triageOut := ""
	analyzePaths := paths
	if len(paths) > opt.MaxFiles {
		analyzePaths = paths[:opt.MaxFiles]
	}

	for _, role := range roles {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}

		var user string
		switch role.ID {
		case "triage":
			user = fmt.Sprintf("Dépôt: %s\n\nListe des chemins:\n%s", root, manifest)
		case "sast", "crypto":
			var b strings.Builder
			b.WriteString("Contexte cumulé des étapes précédentes:\n")
			b.WriteString(log.String())
			b.WriteString("\n\nExtraits de code (un bloc par fichier):\n")
			for _, p := range analyzePaths {
				snip, err := ReadSnippet(root, p, 8*1024)
				if err != nil {
					continue
				}
				b.WriteString(fmt.Sprintf("\n--- FILE: %s ---\n%s\n", p, snip))
			}
			user = b.String()
		case "redteam", "deep", "report":
			user = fmt.Sprintf("Dépôt: %s\n\nJournal d'audit à synthétiser:\n\n%s", root, log.String())
		default:
			user = log.String()
		}

		fmt.Fprintf(os.Stderr, "audit: rôle %s (%s)…\n", role.ID, role.Title)
		out, err := cli.Complete(ctx, role.Agent, role.SystemBrief, user)
		if err != nil {
			return "", fmt.Errorf("role %s: %w", role.ID, err)
		}
		log.WriteString(fmt.Sprintf("\n\n## %s — %s\n\n%s\n", role.ID, role.Title, out))
		if role.ID == "triage" {
			triageOut = out
			if picked := pickPathsFromTriage(analyzePaths, triageOut, opt.MaxFiles); len(picked) > 0 {
				analyzePaths = picked
			}
		}
	}

	if err := os.MkdirAll(opt.OutDir, 0o755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("audit-%s.md", time.Now().Format("2006-01-02-150405"))
	reportPath = filepath.Join(opt.OutDir, name)
	if err := os.WriteFile(reportPath, []byte(log.String()), 0o644); err != nil {
		return "", err
	}
	return reportPath, nil
}

func filterRoles(want []string) []Role {
	if len(want) == 0 {
		return Pipeline
	}
	set := make(map[string]bool, len(want))
	for _, id := range want {
		set[strings.TrimSpace(id)] = true
	}
	var out []Role
	for _, r := range Pipeline {
		if set[r.ID] {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return Pipeline
	}
	return out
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