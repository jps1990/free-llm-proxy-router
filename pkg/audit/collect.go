package audit

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var skipDir = map[string]bool{
	".git": true, "node_modules": true, "bin": true, "dist": true,
	"target": true, ".tauri": true, "vendor": true,
}

var includeExt = map[string]bool{
	".go": true, ".rs": true, ".js": true, ".ts": true, ".yaml": true, ".yml": true,
	".sh": true, ".html": true, ".css": true, ".json": true, ".md": true, ".toml": true,
}

const defaultMaxFileBytes = 80 * 1024

// CollectPaths walks root and returns relative paths worth sending to the models.
func CollectPaths(root string, maxFiles int) ([]string, error) {
	if maxFiles <= 0 {
		maxFiles = 50
	}
	var paths []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDir[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "configs/catalog.json") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(rel))
		if !includeExt[ext] {
			return nil
		}
		// Never follow symlinks: a link named like a source file could point
		// outside root and leak its contents to the models.
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > defaultMaxFileBytes {
			return nil
		}
		paths = append(paths, rel)
		if len(paths) >= maxFiles*4 {
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(paths) > maxFiles*4 {
		paths = paths[:maxFiles*4]
	}
	return paths, nil
}

// ReadSnippet reads up to maxBytes from a file under root.
func ReadSnippet(root, rel string, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = 24 * 1024
	}
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", fmt.Errorf("path %q escapes the audit root", rel)
	}
	full := filepath.Join(root, filepath.FromSlash(rel))
	// Lstat refuses a symlink at the final component; EvalSymlinks catches
	// links in any parent directory by checking the real location stays in root.
	linfo, err := os.Lstat(full)
	if err != nil {
		return "", err
	}
	if !linfo.Mode().IsRegular() {
		return "", fmt.Errorf("path %q is not a regular file", rel)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	realFile, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	if inside, err := filepath.Rel(realRoot, realFile); err != nil || !filepath.IsLocal(inside) {
		return "", fmt.Errorf("path %q resolves outside the audit root", rel)
	}
	f, err := os.Open(realFile)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
	if err != nil {
		return "", err
	}
	return string(data), nil
}
