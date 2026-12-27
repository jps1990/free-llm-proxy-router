package audit

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var skipDir = map[string]bool{
	".git": true, "node_modules": true, "bin": true, "dist": true,
	"target": true, ".tauri": true, "vendor": true,
	".expo": true, ".next": true, ".nuxt": true, ".turbo": true,
	"build": true, "out": true, "coverage": true, "audit-reports": true,
	".claude": true, "Pods": true, ".gradle": true,
}

var skipFile = map[string]bool{
	"package-lock.json": true,
	"pnpm-lock.yaml":    true,
	"yarn.lock":         true,
	"bun.lockb":         true,
	"go.sum":            true,
	"cargo.lock":        true,
}

var includeExt = map[string]bool{
	".go": true, ".rs": true, ".js": true, ".jsx": true, ".ts": true, ".tsx": true,
	".mjs": true, ".cjs": true, ".yaml": true, ".yml": true, ".sh": true,
	".html": true, ".css": true, ".json": true, ".md": true, ".toml": true,
	".sql": true, ".prisma": true, ".graphql": true, ".gql": true, ".py": true,
}

var includeExactFile = map[string]bool{
	".env.example":        true,
	".env.sample":         true,
	"dockerfile":          true,
	"docker-compose.yml":  true,
	"docker-compose.yaml": true,
	"vercel.json":         true,
	"netlify.toml":        true,
}

var highPriorityExact = map[string]int{
	"app.json":            100,
	"app.config.js":       100,
	"app.config.ts":       100,
	"eas.json":            95,
	"package.json":        90,
	".env.example":        95,
	".env.sample":         90,
	"dockerfile":          85,
	"docker-compose.yml":  85,
	"docker-compose.yaml": 85,
	"vercel.json":         85,
	"netlify.toml":        85,
}

var priorityKeywords = []string{
	"auth", "login", "session", "token", "jwt", "oauth",
	"supabase", "firebase", "rls", "policy", "schema",
	"security", "crypto", "secret", "storage", "secure",
	"middleware", "api", "route", "_layout", "config", "server", "proxy",
}

const defaultMaxFileBytes = 80 * 1024

// CollectPaths walks root and returns relative paths worth sending to the models,
// ranked so high-signal security/config/auth files appear first.
func CollectPaths(root string, maxFiles int) ([]string, error) {
	paths, _, err := collectPaths(root, maxFiles, collectOptions{maxFileBytes: defaultMaxFileBytes})
	return paths, err
}

// collectOptions narrows or widens what collectPaths returns.
type collectOptions struct {
	exclude      []string        // root-relative files or directories to leave out
	only         map[string]bool // when non-nil, only these root-relative files
	maxFileBytes int64
	skipMarkdown bool
	// skipSecretNames leaves out data files named like credentials or dumps,
	// for directories where git cannot tell which files are meant to be shared.
	skipSecretNames bool
}

var secretName = regexp.MustCompile(`secret|credential|service[-_]?account|adminsdk|dump|backup|token|passw|private|(^|[-_./])keys?([-_./]|$)`)

var dataExt = map[string]bool{".json": true, ".yaml": true, ".yml": true, ".toml": true, ".sql": true}

// allows applies the rules that decide which files may reach a model, whatever
// their type or size.
func (opt collectOptions) allows(rel string) bool {
	if excluded(rel, opt.exclude) || (opt.only != nil && !opt.only[rel]) {
		return false
	}
	lower := strings.ToLower(rel)
	return !(opt.skipSecretNames && dataExt[filepath.Ext(lower)] && secretName.MatchString(lower))
}

// inGitRepo reports whether root or one of its parents has a .git entry.
func inGitRepo(root string) bool {
	for dir := root; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}

// gitTracked lists the files git tracks under root, so that local untracked
// files (service accounts, dumps) are never sent to a model.
func gitTracked(root string) (map[string]bool, error) {
	// The audited repository is untrusted: its config must not run programs
	// (core.fsmonitor), and git gets none of our API keys.
	cmd := exec.Command("git", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null",
		"-c", "safe.bareRepository=explicit", "-c", "protocol.allow=never",
		"-c", "core.sshCommand=false", "-C", root, "ls-files", "-z")
	// Listing files must never fetch: a partial clone would otherwise run the
	// remote helper its config names.
	cmd.Env = append(toolEnv(), "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=",
		"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("listing git-tracked files under %s: %w", root, err)
	}
	set := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			set[p] = true
		}
	}
	return set, nil
}

func excluded(rel string, exclude []string) bool {
	for _, x := range exclude {
		x = strings.Trim(filepath.ToSlash(x), "/")
		if x != "" && (rel == x || strings.HasPrefix(rel, x+"/")) {
			return true
		}
	}
	return false
}

// collectPaths also returns the files left out only because they are too large.
func collectPaths(root string, maxFiles int, opt collectOptions) ([]string, []string, error) {
	var tooLarge []string
	if maxFiles <= 0 {
		maxFiles = 50
	}
	const hardWalkLimit = 2000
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
		if !opt.allows(rel) {
			return nil
		}
		lowerRel := strings.ToLower(rel)
		base := strings.ToLower(filepath.Base(rel))

		if strings.HasPrefix(lowerRel, "configs/catalog") && strings.HasSuffix(lowerRel, ".json") {
			return nil
		}
		if skipFile[base] || strings.HasSuffix(base, ".min.js") || strings.HasSuffix(base, ".min.css") || strings.HasSuffix(base, ".map") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(rel))
		if (!includeExt[ext] && !includeExactFile[base]) || (opt.skipMarkdown && ext == ".md") {
			return nil
		}
		// Never follow symlinks: a link named like a source file could point
		// outside root and leak its contents to the models.
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.Size() > opt.maxFileBytes {
			tooLarge = append(tooLarge, rel)
			return nil
		}
		paths = append(paths, rel)
		if len(paths) >= hardWalkLimit {
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	sort.SliceStable(paths, func(i, j int) bool {
		si, sj := priorityScore(paths[i]), priorityScore(paths[j])
		if si != sj {
			return si > sj
		}
		return paths[i] < paths[j]
	})

	limit := maxFiles * 4
	if len(paths) > limit {
		paths = paths[:limit]
	}
	return paths, tooLarge, nil
}

func priorityScore(rel string) int {
	lower := strings.ToLower(rel)
	base := strings.ToLower(filepath.Base(rel))
	score := highPriorityExact[base]
	for _, kw := range priorityKeywords {
		if strings.Contains(lower, kw) {
			score += 20
		}
	}
	ext := strings.ToLower(filepath.Ext(lower))
	switch ext {
	case ".sql", ".prisma":
		score += 25
	case ".ts", ".tsx", ".js", ".jsx", ".go", ".rs", ".py":
		score += 10
	case ".md":
		score -= 10
	}
	return score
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
