package audit

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCollectPathsOptions(t *testing.T) {
	root := t.TempDir()
	for name, size := range map[string]int{
		"app/a.ts": 10, "test/b.ts": 10, "untracked.json": 10, "notes.md": 10, "big.sql": 200,
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	paths, tooLarge, err := collectPaths(root, 100, collectOptions{
		exclude:      []string{"test/"},
		only:         map[string]bool{"app/a.ts": true, "test/b.ts": true, "notes.md": true, "big.sql": true},
		maxFileBytes: 100,
		skipMarkdown: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(paths, []string{"app/a.ts"}) || !reflect.DeepEqual(tooLarge, []string{"big.sql"}) {
		t.Fatalf("paths=%v tooLarge=%v", paths, tooLarge)
	}
}

func TestGitTrackedDoesNotRunRepoConfig(t *testing.T) {
	root := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	git := func(args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(root, "a.ts"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "a.ts")
	git("config", "core.fsmonitor", "touch "+marker+";")
	set, err := gitTracked(root)
	if err != nil {
		t.Fatal(err)
	}
	if !set["a.ts"] {
		t.Fatalf("tracked files = %v", set)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the repository's core.fsmonitor command ran")
	}
}
