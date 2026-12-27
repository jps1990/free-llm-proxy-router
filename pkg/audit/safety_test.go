package audit

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func TestPassiveChecksNeverRunRepositoryCode(t *testing.T) {
	root, bin := t.TempDir(), t.TempDir()
	seen := filepath.Join(t.TempDir(), "seen")
	marker := filepath.Join(t.TempDir(), "ran")

	for _, name := range []string{"tsc", "expo-doctor"} {
		writeFile(t, filepath.Join(root, "node_modules", ".bin", name), "#!/bin/sh\ntouch "+marker+"\n", 0o755)
	}
	writeFile(t, filepath.Join(root, "tsconfig.json"), "{}", 0o644)
	writeFile(t, filepath.Join(root, "package.json"), `{"name":"x","packageManager":"pnpm@0.0.1","scripts":{"a":"b"}}`, 0o644)
	writeFile(t, filepath.Join(root, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n", 0o644)
	// A fake pnpm records where it ran and what manifest it was given.
	writeFile(t, filepath.Join(bin, "pnpm"), "#!/bin/sh\n{ pwd; cat package.json; } > "+seen+"\n", 0o755)
	// Fake scanners report one tracked-looking file and one that is not allowed.
	writeFile(t, filepath.Join(root, ".semgrep.yml"), "rules: []\n", 0o644)
	writeFile(t, filepath.Join(bin, "semgrep"), `#!/bin/sh
echo '{"results":[{"check_id":"r","path":"ok.ts","start":{"line":1},"extra":{"lines":"LEAK"}},{"check_id":"r","path":"local.env","start":{"line":2},"extra":{"lines":"LEAK"}}]}'
`, 0o755)
	writeFile(t, filepath.Join(bin, "gitleaks"), `#!/bin/sh
echo '[{"RuleID":"g","File":"local.env","StartLine":3}]'
exit 1
`, 0o755)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	res, err := RunPassiveChecks(context.Background(), PassiveCheckOptions{Root: root, Enabled: true,
		Allow: func(rel string) bool { return rel == "ok.ts" }})
	if err != nil {
		t.Fatal(err)
	}
	if md := res.FormatMarkdown(); !strings.Contains(md, "ok.ts:1") || strings.Contains(md, "local.env") || strings.Contains(md, "LEAK") {
		t.Fatalf("scanner findings not filtered: %s", md)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a binary from the audited repository was executed")
	}
	got, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(string(got), root) || strings.Contains(string(got), "packageManager") || strings.Contains(string(got), "scripts") {
		t.Fatalf("pnpm saw the repository configuration: %s", got)
	}
}

func TestCollectSkipsSecretNamesOutsideGit(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"app.ts", "secrets.ts", "secrets.json", "my-service-account.json", "db_dump.sql", "private/conf.yaml", "api-token.json", "keyboard.json"} {
		writeFile(t, filepath.Join(root, name), "x", 0o644)
	}
	paths, _, err := collectPaths(root, 10, collectOptions{maxFileBytes: defaultMaxFileBytes, skipSecretNames: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(paths, " "); got != "secrets.ts app.ts keyboard.json" {
		t.Fatalf("collected %q", got)
	}
}

func TestInGitRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	sub := filepath.Join(root, "a", "b")
	writeFile(t, filepath.Join(sub, "f.ts"), "x", 0o644)
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if !inGitRepo(sub) {
		t.Fatal("subdirectory of a repository not detected")
	}
}
