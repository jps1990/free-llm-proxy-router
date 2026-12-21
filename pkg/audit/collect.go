package audit

import (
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
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	if len(data) > maxBytes {
		data = data[:maxBytes]
	}
	return string(data), nil
}