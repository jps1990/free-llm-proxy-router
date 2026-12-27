package audit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSkills_ParsesRepoSkillsInOrder(t *testing.T) {
	roles, err := LoadSkills(filepath.Join("..", "..", "skills"))
	if err != nil {
		t.Fatalf("LoadSkills failed: %v", err)
	}
	wantIDs := []string{"triage", "sast", "crypto", "redteam", "deep", "report"}
	if len(roles) != len(wantIDs) {
		t.Fatalf("got %d roles, want %d", len(roles), len(wantIDs))
	}
	for i, want := range wantIDs {
		r := roles[i]
		if r.ID != want {
			t.Errorf("roles[%d].ID = %q, want %q", i, r.ID, want)
		}
		if strings.TrimSpace(r.SystemBrief) == "" {
			t.Errorf("roles[%d] (%s) has empty SystemBrief", i, r.ID)
		}
		if r.ContextBudgetChars <= 0 {
			t.Errorf("roles[%d] (%s) ContextBudgetChars = %d, want > 0", i, r.ID, r.ContextBudgetChars)
		}
		if r.MaxOutputTokens <= 0 {
			t.Errorf("roles[%d] (%s) MaxOutputTokens = %d, want > 0", i, r.ID, r.MaxOutputTokens)
		}
		if r.Agent == "" || r.Model == "" {
			t.Errorf("roles[%d] (%s) missing Agent or Model", i, r.ID)
		}
		if r.ID == "deep" && !r.Heavy {
			t.Errorf("deep role must have Heavy=true")
		}
	}
}

func TestLoadSkills_FallsBackToDefaultsWhenDirMissing(t *testing.T) {
	roles, err := LoadSkills(filepath.Join(t.TempDir(), "does-not-exist"))
	if err != nil {
		t.Fatalf("expected fallback without error, got: %v", err)
	}
	if len(roles) != 6 {
		t.Fatalf("got %d default roles, want 6", len(roles))
	}
}

func TestValidateConfigAlignment_MatchesRepoConfigs(t *testing.T) {
	roles, err := LoadSkills(filepath.Join("..", "..", "skills"))
	if err != nil {
		t.Fatalf("LoadSkills failed: %v", err)
	}
	warnings, err := ValidateConfigAlignment(
		roles,
		filepath.Join("..", "..", "configs", "config.audit-local.yaml"),
		filepath.Join("..", "..", "configs", "catalog.audit-local.json"),
	)
	if err != nil {
		t.Fatalf("ValidateConfigAlignment failed: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected 0 alignment warnings, got: %v", warnings)
	}

	// Synthetic mismatch must produce a clear warning.
	drifted := append([]Role(nil), roles...)
	drifted[0].Model = "other/nonexistent:1b"
	warnings, err = ValidateConfigAlignment(
		drifted,
		filepath.Join("..", "..", "configs", "config.audit-local.yaml"),
		filepath.Join("..", "..", "configs", "catalog.audit-local.json"),
	)
	if err != nil {
		t.Fatalf("ValidateConfigAlignment on drifted roles failed: %v", err)
	}
	if len(warnings) == 0 {
		t.Fatal("expected alignment warning on drifted model, got 0")
	}
}

func TestInstallSkills_SymlinksUserGlobalAndProtectsRealDirs(t *testing.T) {
	skillsDir := filepath.Join("..", "..", "skills")
	home := t.TempDir()
	work := t.TempDir()

	installed, err := InstallSkills(skillsDir, "both", "user", home, work, false)
	if err != nil {
		t.Fatalf("InstallSkills failed: %v", err)
	}
	// 7 audit-* skills x 2 targets (antigravity + claude) = 14 links.
	if len(installed) != 16 {
		t.Fatalf("installed %d links, want 16: %v", len(installed), installed)
	}
	for _, dir := range []string{
		filepath.Join(home, ".gemini", "config", "skills", "audit-sast"),
		filepath.Join(home, ".claude", "skills", "audit-expo-webapp"),
	} {
		info, err := os.Lstat(dir)
		if err != nil {
			t.Fatalf("missing symlink %s: %v", dir, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected symlink at %s", dir)
		}
	}

	// Replace one link with a real directory and ensure force=false refuses to overwrite it.
	protected := filepath.Join(home, ".claude", "skills", "audit-sast")
	if err := os.Remove(protected); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(protected, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallSkills(skillsDir, "claude", "user", home, work, false); err == nil {
		t.Fatal("expected error when real non-symlink directory exists and force=false")
	}
}
