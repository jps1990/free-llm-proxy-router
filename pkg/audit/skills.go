package audit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

type skillFrontmatter struct {
	Name               string `yaml:"name"`
	Description        string `yaml:"description"`
	RoleID             string `yaml:"role_id"`
	Agent              string `yaml:"agent"`
	Model              string `yaml:"model"`
	Title              string `yaml:"title"`
	Order              int    `yaml:"order"`
	Mode               string `yaml:"mode"`
	ContextBudgetChars int    `yaml:"context_budget_chars"`
	MaxOutputTokens    int    `yaml:"max_output_tokens"`
	Heavy              bool   `yaml:"heavy"`
}

// DefaultSkillsDir resolves the skills directory relative to common launch paths.
func DefaultSkillsDir() string {
	candidates := []string{"skills"}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "skills"),
			filepath.Join(dir, "..", "skills"),
		)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.IsDir() {
			return c
		}
	}
	return "skills"
}

// LoadSkills parses specialist skills (those declaring role_id in YAML frontmatter)
// from skillsDir/audit-*/SKILL.md, sorted by Order. If skillsDir does not exist or
// contains no specialist skills, it falls back to the built-in Pipeline copy.
func LoadSkills(skillsDir string) ([]Role, error) {
	if strings.TrimSpace(skillsDir) == "" {
		skillsDir = DefaultSkillsDir()
	}
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return cloneDefaultPipeline(), nil
		}
		return nil, err
	}

	var roles []Role
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "audit-") {
			continue
		}
		skillPath := filepath.Join(skillsDir, e.Name(), "SKILL.md")
		data, err := os.ReadFile(skillPath)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read %s: %w", skillPath, err)
		}
		fm, body, err := parseSkillMarkdown(string(data))
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", skillPath, err)
		}
		// Orchestrator skills (e.g. audit-expo-webapp) omit role_id and are not pipeline stages.
		if strings.TrimSpace(fm.RoleID) == "" {
			continue
		}
		role := Role{
			ID:                 strings.TrimSpace(fm.RoleID),
			Agent:              strings.TrimSpace(fm.Agent),
			Model:              strings.TrimSpace(fm.Model),
			Title:              strings.TrimSpace(fm.Title),
			Order:              fm.Order,
			Mode:               strings.TrimSpace(fm.Mode),
			ContextBudgetChars: fm.ContextBudgetChars,
			MaxOutputTokens:    fm.MaxOutputTokens,
			Heavy:              fm.Heavy,
			SystemBrief:        strings.TrimSpace(body),
			SkillPath:          skillPath,
		}
		if role.Title == "" {
			role.Title = strings.TrimSpace(fm.Description)
		}
		if role.Agent == "" {
			role.Agent = "audit-" + role.ID
		}
		if role.Mode == "" {
			role.Mode = "synthesis"
		}
		if role.ContextBudgetChars <= 0 {
			role.ContextBudgetChars = 14000
		}
		if role.MaxOutputTokens <= 0 {
			role.MaxOutputTokens = 2048
		}
		roles = append(roles, role)
	}

	if len(roles) == 0 {
		return cloneDefaultPipeline(), nil
	}

	sort.Slice(roles, func(i, j int) bool {
		if roles[i].Order != roles[j].Order {
			return roles[i].Order < roles[j].Order
		}
		return roles[i].ID < roles[j].ID
	})
	return roles, nil
}

func cloneDefaultPipeline() []Role {
	out := make([]Role, len(Pipeline))
	copy(out, Pipeline)
	return out
}

func parseSkillMarkdown(raw string) (skillFrontmatter, string, error) {
	var fm skillFrontmatter
	trimmed := strings.TrimPrefix(raw, "\uFEFF")
	if !strings.HasPrefix(trimmed, "---\n") && !strings.HasPrefix(trimmed, "---\r\n") {
		return fm, raw, fmt.Errorf("missing YAML frontmatter")
	}
	rest := trimmed[3:]
	rest = strings.TrimPrefix(rest, "\r\n")
	rest = strings.TrimPrefix(rest, "\n")

	lines := strings.Split(rest, "\n")
	endIdx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "---" {
			endIdx = i
			break
		}
	}
	if endIdx < 0 {
		return fm, "", fmt.Errorf("unterminated YAML frontmatter")
	}
	frontRaw := strings.Join(lines[:endIdx], "\n")
	body := strings.Join(lines[endIdx+1:], "\n")
	if err := yaml.Unmarshal([]byte(frontRaw), &fm); err != nil {
		return fm, "", err
	}
	return fm, body, nil
}

type auditConfigYAML struct {
	Proxy struct {
		Agents map[string]struct {
			Model string `yaml:"model"`
		} `yaml:"agents"`
	} `yaml:"proxy"`
}

type auditCatalogJSON struct {
	Entries []struct {
		ProviderID string `json:"provider_id"`
		ModelID    string `json:"model_id"`
		IsFree     bool   `json:"is_free"`
	} `json:"entries"`
}

// ValidateConfigAlignment checks that every role's agent and model match
// config.audit-local.yaml and catalog.audit-local.json, returning human-readable
// drift warnings when anything is out of sync.
func ValidateConfigAlignment(roles []Role, cfgPath, catalogPath string) ([]string, error) {
	cfgRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil, err
	}
	var cfg auditConfigYAML
	if err := yaml.Unmarshal(cfgRaw, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", cfgPath, err)
	}

	catRaw, err := os.ReadFile(catalogPath)
	if err != nil {
		return nil, err
	}
	var cat auditCatalogJSON
	if err := json.Unmarshal(catRaw, &cat); err != nil {
		return nil, fmt.Errorf("parse %s: %w", catalogPath, err)
	}

	catModels := make(map[string]bool, len(cat.Entries))
	for _, e := range cat.Entries {
		if e.IsFree {
			catModels[e.ModelID] = true
			if e.ProviderID != "" {
				catModels[e.ProviderID+"/"+e.ModelID] = true
			}
		}
	}

	var warnings []string
	for _, r := range roles {
		ag, ok := cfg.Proxy.Agents[r.Agent]
		if !ok {
			warnings = append(warnings, fmt.Sprintf("skill %q: agent %q missing in %s", r.ID, r.Agent, cfgPath))
			continue
		}
		cfgModel := strings.TrimPrefix(ag.Model, "ollama-local/")
		if r.Model != "" && cfgModel != r.Model {
			warnings = append(warnings, fmt.Sprintf("skill %q: model %q differs from config agent %q (%q)", r.ID, r.Model, r.Agent, ag.Model))
		}
		if r.Model != "" && !catModels[r.Model] && !catModels[ag.Model] {
			warnings = append(warnings, fmt.Sprintf("skill %q: model %q missing from %s", r.ID, r.Model, catalogPath))
		}
	}
	return warnings, nil
}

// InstallSkills symlinks all skills/audit-* directories into Antigravity and/or
// Claude Code skill directories.
// target: "claude" | "antigravity" | "both"
// scope:  "user" (default: ~/.gemini/config/skills & ~/.claude/skills) | "project" (./.claude/skills)
func InstallSkills(skillsDir, target, scope, homeDir, workDir string, force bool) ([]string, error) {
	if strings.TrimSpace(skillsDir) == "" {
		skillsDir = DefaultSkillsDir()
	}
	absSkillsDir, err := filepath.Abs(skillsDir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(absSkillsDir)
	if err != nil {
		return nil, err
	}

	var skillNames []string
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "audit-") {
			continue
		}
		if _, err := os.Stat(filepath.Join(absSkillsDir, e.Name(), "SKILL.md")); err == nil {
			skillNames = append(skillNames, e.Name())
		}
	}
	sort.Strings(skillNames)
	if len(skillNames) == 0 {
		return nil, fmt.Errorf("no audit-* skills found in %s", absSkillsDir)
	}

	if target == "" {
		target = "both"
	}
	if scope == "" {
		scope = "user"
	}
	if homeDir == "" {
		homeDir, err = os.UserHomeDir()
		if err != nil {
			return nil, err
		}
	}
	if workDir == "" {
		workDir, err = os.Getwd()
		if err != nil {
			return nil, err
		}
	}

	var destDirs []string
	switch target {
	case "antigravity":
		destDirs = append(destDirs, filepath.Join(homeDir, ".gemini", "config", "skills"))
	case "claude":
		if scope == "project" {
			destDirs = append(destDirs, filepath.Join(workDir, ".claude", "skills"))
		} else {
			destDirs = append(destDirs, filepath.Join(homeDir, ".claude", "skills"))
		}
	case "both":
		destDirs = append(destDirs, filepath.Join(homeDir, ".gemini", "config", "skills"))
		if scope == "project" {
			destDirs = append(destDirs, filepath.Join(workDir, ".claude", "skills"))
		} else {
			destDirs = append(destDirs, filepath.Join(homeDir, ".claude", "skills"))
		}
	default:
		return nil, fmt.Errorf("unknown install target %q (want claude, antigravity, or both)", target)
	}

	var installed []string
	for _, destRoot := range destDirs {
		if err := os.MkdirAll(destRoot, 0o755); err != nil {
			return installed, err
		}
		for _, name := range skillNames {
			src := filepath.Join(absSkillsDir, name)
			dst := filepath.Join(destRoot, name)
			if info, err := os.Lstat(dst); err == nil {
				if info.Mode()&os.ModeSymlink != 0 {
					if err := os.Remove(dst); err != nil {
						return installed, err
					}
				} else if force {
					if err := os.RemoveAll(dst); err != nil {
						return installed, err
					}
				} else {
					return installed, fmt.Errorf("destination %s exists and is not a symlink (use --force to replace)", dst)
				}
			}
			if err := os.Symlink(src, dst); err != nil {
				return installed, err
			}
			installed = append(installed, dst)
		}
	}
	return installed, nil
}
