package audit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSymlinksOutsideRootAreNotCollectedOrRead(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.json")
	if err := os.WriteFile(secret, []byte("TOP SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "ok.go"), []byte("package x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "leak.json")); err != nil {
		t.Skip("symlinks unsupported:", err)
	}

	paths, err := CollectPaths(root, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if p == "leak.json" {
			t.Fatalf("symlink was collected: %v", paths)
		}
	}

	if _, err := ReadSnippet(root, "leak.json", 1024); err == nil {
		t.Fatal("ReadSnippet followed a symlink outside root")
	}
	if _, err := ReadSnippet(root, "../secret.json", 1024); err == nil {
		t.Fatal("ReadSnippet accepted a path escaping root")
	}
	if got, err := ReadSnippet(root, "ok.go", 1024); err != nil || got != "package x" {
		t.Fatalf("regular file not readable: %q %v", got, err)
	}
}
