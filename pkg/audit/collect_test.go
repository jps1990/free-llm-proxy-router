package audit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCollectPaths_SkipsVendorDirs(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg", "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "node_modules", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "node_modules", "x", "bad.js"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	paths, err := CollectPaths(dir, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != "pkg/main.go" {
		t.Fatalf("got %v", paths)
	}
}