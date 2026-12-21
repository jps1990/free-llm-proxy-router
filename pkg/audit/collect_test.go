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

func TestCollectPaths_ExpoExtensionsExclusionsAndPriority(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Included Expo/WebApp files
	mustWrite("app.json", `{"expo":{"name":"demo"}}`)
	mustWrite(".env.example", "EXPO_PUBLIC_API_URL=http://localhost:8081\n")
	mustWrite("src/auth/login.tsx", "export function Login() { return null; }")
	mustWrite("src/components/Button.tsx", "export function Button() { return null; }")
	mustWrite("src/legacy/card.jsx", "export const Card = () => null;")
	mustWrite("supabase/schema.sql", "create table items(id uuid);")

	// Excluded lockfiles, build dirs, minified assets, symlinks
	mustWrite("package-lock.json", "{}")
	mustWrite("pnpm-lock.yaml", "lockfileVersion: 9")
	mustWrite(".expo/cache.json", "{}")
	mustWrite("dist/bundle.min.js", "var a=1;")
	mustWrite("android/build/out.js", "x")
	mustWrite("ios/Pods/lib.js", "x")
	outside := filepath.Join(t.TempDir(), "secret.ts")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(outside, filepath.Join(dir, "src", "leak.ts"))

	paths, err := CollectPaths(dir, 20)
	if err != nil {
		t.Fatal(err)
	}
	index := map[string]int{}
	for i, p := range paths {
		index[p] = i
	}

	for _, want := range []string{
		"app.json",
		".env.example",
		"src/auth/login.tsx",
		"src/components/Button.tsx",
		"src/legacy/card.jsx",
		"supabase/schema.sql",
	} {
		if _, ok := index[want]; !ok {
			t.Errorf("missing expected path %q in %v", want, paths)
		}
	}
	for _, banned := range []string{
		"package-lock.json",
		"pnpm-lock.yaml",
		".expo/cache.json",
		"dist/bundle.min.js",
		"android/build/out.js",
		"ios/Pods/lib.js",
		"src/leak.ts",
	} {
		if _, ok := index[banned]; ok {
			t.Errorf("banned path %q was collected in %v", banned, paths)
		}
	}

	if index["src/auth/login.tsx"] > index["src/components/Button.tsx"] {
		t.Errorf("expected src/auth/login.tsx to rank ahead of src/components/Button.tsx: %v", paths)
	}
	if index["app.json"] > index["src/components/Button.tsx"] {
		t.Errorf("expected app.json to rank ahead of src/components/Button.tsx: %v", paths)
	}
}
