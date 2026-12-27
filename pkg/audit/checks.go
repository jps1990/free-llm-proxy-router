package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// PassiveCheckOptions configures non-intrusive local pre-checks run before the
// LLM audit stages.
type PassiveCheckOptions struct {
	Root     string
	LocalURL string
	Enabled  bool
	// Allow says whether findings about a root-relative file may be reported;
	// nil allows every file.
	Allow func(rel string) bool
}

// HTTPCheckResult holds passive security header / CORS / cookie observations
// collected against a loopback development server.
type HTTPCheckResult struct {
	URL        string   `json:"url"`
	StatusCode int      `json:"status_code"`
	Findings   []string `json:"findings"`
}

// PassiveCheckResult aggregates all deterministic local pre-checks.
type PassiveCheckResult struct {
	DepAudit  string           `json:"dep_audit,omitempty"`
	Semgrep   string           `json:"semgrep,omitempty"`
	Gitleaks  string           `json:"gitleaks,omitempty"`
	LocalHTTP *HTTPCheckResult `json:"local_http,omitempty"`
	Notes     []string         `json:"notes,omitempty"`
}

// FormatMarkdown renders a bounded Markdown report (<= 4000 chars) suitable for
// both 00-passive-checks.md and downstream LLM prompt injection.
func (r PassiveCheckResult) FormatMarkdown() string {
	var b strings.Builder
	b.WriteString("# Contrôles passifs locaux (outils déterministes)\n\n")
	wrote := false

	if r.DepAudit != "" {
		wrote = true
		b.WriteString("## Dépendances (npm/pnpm audit)\n\n")
		b.WriteString(r.DepAudit + "\n\n")
	}
	if r.Semgrep != "" {
		wrote = true
		b.WriteString("## Semgrep (local)\n\n```\n")
		b.WriteString(r.Semgrep + "\n```\n\n")
	}
	if r.Gitleaks != "" {
		wrote = true
		b.WriteString("## Gitleaks (local, valeurs masquées)\n\n```\n")
		b.WriteString(r.Gitleaks + "\n```\n\n")
	}
	if r.LocalHTTP != nil {
		wrote = true
		b.WriteString(fmt.Sprintf("## En-têtes HTTP locaux (%s — HTTP %d)\n\n", r.LocalHTTP.URL, r.LocalHTTP.StatusCode))
		if len(r.LocalHTTP.Findings) == 0 {
			b.WriteString("- Aucun défaut d'en-tête majeur détecté.\n\n")
		} else {
			for _, f := range r.LocalHTTP.Findings {
				b.WriteString("- " + f + "\n")
			}
			b.WriteString("\n")
		}
	}
	if len(r.Notes) > 0 {
		wrote = true
		b.WriteString("## Notes\n\n")
		for _, n := range r.Notes {
			b.WriteString("- " + n + "\n")
		}
		b.WriteString("\n")
	}
	if !wrote {
		b.WriteString("Aucun contrôle passif exécuté.\n")
	}
	out := b.String()
	const maxChars = 4000
	if len(out) > maxChars {
		out = out[:maxChars] + "\n… [tronqué]\n"
	}
	return out
}

// RunPassiveChecks executes non-intrusive, read-only local checks against opt.Root
// and (optionally) a strictly loopback opt.LocalURL.
func RunPassiveChecks(ctx context.Context, opt PassiveCheckOptions) (PassiveCheckResult, error) {
	var res PassiveCheckResult
	if !opt.Enabled {
		res.Notes = append(res.Notes, "Contrôles passifs désactivés (--no-passive-checks).")
		return res, nil
	}

	// Validate LocalURL early so invalid non-loopback targets fail fast.
	if strings.TrimSpace(opt.LocalURL) != "" {
		httpRes, err := CheckLocalHTTP(ctx, opt.LocalURL)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "loopback") ||
				strings.Contains(strings.ToLower(err.Error()), "scheme") {
				return res, err
			}
			res.Notes = append(res.Notes, fmt.Sprintf("Serveur local %s inaccessible: %v", opt.LocalURL, err))
		} else {
			res.LocalHTTP = &httpRes
		}
	}

	if opt.Root == "" {
		return res, nil
	}

	if dep := runDepAudit(ctx, opt.Root); dep != "" {
		res.DepAudit = dep
	}
	if sg := runLocalSemgrep(ctx, opt.Root, opt.Allow); sg != "" {
		res.Semgrep = sg
	}
	if gl := runLocalGitleaks(ctx, opt.Root, opt.Allow); gl != "" {
		res.Gitleaks = gl
	}
	return res, nil
}

func validateLoopbackURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid local URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("local URL scheme %q not allowed (only http/https)", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return nil, fmt.Errorf("local URL missing host (loopback required)")
	}
	if host == "localhost" {
		return u, nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("refusing non-loopback URL host %q: passive HTTP check only allows localhost, 127.0.0.1, or ::1", host)
	}
	return u, nil
}

// CheckLocalHTTP sends passive GET and OPTIONS requests to a strictly loopback
// URL and reports missing security headers, permissive CORS, cookie flags, and
// server version disclosure.
func CheckLocalHTTP(ctx context.Context, rawURL string) (HTTPCheckResult, error) {
	u, err := validateLoopbackURL(rawURL)
	if err != nil {
		return HTTPCheckResult{}, err
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return HTTPCheckResult{}, err
	}
	req.Header.Set("Origin", "https://example.invalid")
	resp, err := client.Do(req)
	if err != nil {
		return HTTPCheckResult{}, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16*1024))
	resp.Body.Close()

	res := HTTPCheckResult{
		URL:        u.String(),
		StatusCode: resp.StatusCode,
	}

	checkMissing := func(header, label string) {
		if strings.TrimSpace(resp.Header.Get(header)) == "" {
			res.Findings = append(res.Findings, fmt.Sprintf("En-tête manquant: `%s` (%s)", header, label))
		}
	}
	checkMissing("Content-Security-Policy", "protection XSS/injection de scripts")
	checkMissing("X-Content-Type-Options", "empêche le MIME sniffing")
	checkMissing("X-Frame-Options", "protection clickjacking")
	checkMissing("Referrer-Policy", "limite la fuite d'URLs sensibles")
	checkMissing("Permissions-Policy", "restreint caméra/micro/géolocalisation")
	if u.Scheme == "https" {
		checkMissing("Strict-Transport-Security", "HSTS")
	}

	if xpb := strings.TrimSpace(resp.Header.Get("X-Powered-By")); xpb != "" {
		res.Findings = append(res.Findings, fmt.Sprintf("Divulgation d'en-tête `X-Powered-By: %s`", xpb))
	}
	if srv := strings.TrimSpace(resp.Header.Get("Server")); srv != "" {
		res.Findings = append(res.Findings, fmt.Sprintf("Divulgation d'en-tête `Server: %s`", srv))
	}

	// Inspect CORS on GET and passive OPTIONS.
	checkCORS := func(h http.Header, method string) {
		acao := strings.TrimSpace(h.Get("Access-Control-Allow-Origin"))
		acac := strings.EqualFold(strings.TrimSpace(h.Get("Access-Control-Allow-Credentials")), "true")
		if acao == "*" && acac {
			res.Findings = append(res.Findings, fmt.Sprintf("CORS critique (%s): `Access-Control-Allow-Origin: *` combiné avec `Access-Control-Allow-Credentials: true`", method))
		} else if acao == "https://example.invalid" {
			res.Findings = append(res.Findings, fmt.Sprintf("CORS permissif (%s): `Access-Control-Allow-Origin` reflète une origine arbitraire", method))
		}
	}
	checkCORS(resp.Header, "GET")

	optReq, err := http.NewRequestWithContext(ctx, http.MethodOptions, u.String(), nil)
	if err == nil {
		optReq.Header.Set("Origin", "https://example.invalid")
		optReq.Header.Set("Access-Control-Request-Method", "GET")
		if optResp, oerr := client.Do(optReq); oerr == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(optResp.Body, 4*1024))
			optResp.Body.Close()
			checkCORS(optResp.Header, "OPTIONS")
		}
	}

	for _, sc := range resp.Header.Values("Set-Cookie") {
		cookieName := strings.SplitN(sc, "=", 2)[0]
		lower := strings.ToLower(sc)
		var missing []string
		if !strings.Contains(lower, "httponly") {
			missing = append(missing, "HttpOnly")
		}
		if !strings.Contains(lower, "secure") {
			missing = append(missing, "Secure")
		}
		if !strings.Contains(lower, "samesite") {
			missing = append(missing, "SameSite")
		}
		if len(missing) > 0 {
			res.Findings = append(res.Findings, fmt.Sprintf("Cookie `%s` sans attributs: %s", strings.TrimSpace(cookieName), strings.Join(missing, ", ")))
		}
	}
	return res, nil
}

// toolEnv is what external tools get: they read the audited repository, so none
// of our API keys. Never run a program the repository supplies.
func toolEnv() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "COREPACK_ENABLE_PROJECT_SPEC=0"}
}

func runBoundedCmd(ctx context.Context, dir string, timeout time.Duration, name string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	cmd.Dir = dir
	cmd.Env = toolEnv()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.Bytes(), err
}

func runDepAudit(ctx context.Context, root string) string {
	for _, m := range []struct{ tool, lockfile string }{
		{"pnpm", "pnpm-lock.yaml"},
		{"npm", "package-lock.json"},
	} {
		if _, err := exec.LookPath(m.tool); err != nil {
			continue
		}
		if s := auditLockfile(ctx, root, m.tool, m.lockfile); s != "" {
			return s
		}
	}
	return ""
}

// auditLockfile runs the package manager on a copy of the lockfile in an empty
// directory: inside the repository, its configuration (packageManager, .npmrc,
// pnpmfile) can make the package manager run code.
func auditLockfile(ctx context.Context, root, tool, lockfile string) string {
	lock, err := readRegular(filepath.Join(root, lockfile))
	if err != nil {
		return ""
	}
	raw, err := readRegular(filepath.Join(root, "package.json"))
	if err != nil {
		return ""
	}
	var pkg map[string]json.RawMessage
	if json.Unmarshal(raw, &pkg) != nil {
		return ""
	}
	clean := map[string]json.RawMessage{}
	for _, k := range []string{"name", "version", "dependencies", "devDependencies", "optionalDependencies", "peerDependencies"} {
		if v, ok := pkg[k]; ok {
			clean[k] = v
		}
	}
	manifest, err := json.Marshal(clean)
	if err != nil {
		return ""
	}
	// Package managers read the parent directories too, so the copy goes under a
	// directory only this user can write to, not the shared temporary one.
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	parent := filepath.Join(cache, "free-llm-proxy")
	if os.MkdirAll(parent, 0o700) != nil {
		return ""
	}
	dir, err := os.MkdirTemp(parent, "audit-deps-*")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	if os.WriteFile(filepath.Join(dir, "package.json"), manifest, 0o600) != nil ||
		os.WriteFile(filepath.Join(dir, lockfile), lock, 0o600) != nil {
		return ""
	}
	args := []string{"audit", "--json"}
	if tool == "pnpm" {
		args = append(args, "--ignore-workspace")
	}
	out, _ := runBoundedCmd(ctx, dir, 45*time.Second, tool, args...)
	return SummarizeNPMAuditJSON(out)
}

// readRegular refuses symlinks, which could point outside the repository.
func readRegular(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return os.ReadFile(path)
}

// SummarizeNPMAuditJSON extracts severity totals and top high/critical package
// names from npm/pnpm audit JSON output.
func SummarizeNPMAuditJSON(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var doc struct {
		Metadata struct {
			Vulnerabilities map[string]int `json:"vulnerabilities"`
		} `json:"metadata"`
		Vulnerabilities map[string]struct {
			Name     string `json:"name"`
			Severity string `json:"severity"`
		} `json:"vulnerabilities"`
		Advisories map[string]struct {
			ModuleName string `json:"module_name"`
			Severity   string `json:"severity"`
			Title      string `json:"title"`
		} `json:"advisories"`
	}
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return ""
	}
	counts := doc.Metadata.Vulnerabilities
	crit := counts["critical"]
	high := counts["high"]
	mod := counts["moderate"]
	low := counts["low"]

	var top []string
	for name, v := range doc.Vulnerabilities {
		sev := strings.ToLower(v.Severity)
		if sev == "critical" || sev == "high" {
			n := v.Name
			if n == "" {
				n = name
			}
			top = append(top, fmt.Sprintf("%s (%s)", n, sev))
		}
	}
	for _, a := range doc.Advisories {
		sev := strings.ToLower(a.Severity)
		if sev == "critical" || sev == "high" {
			top = append(top, fmt.Sprintf("%s (%s: %s)", a.ModuleName, sev, a.Title))
		}
	}
	sort.Strings(top)
	if len(top) > 12 {
		top = top[:12]
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Totaux: critical=%d, high=%d, moderate=%d, low=%d", crit, high, mod, low))
	if len(top) > 0 {
		b.WriteString("\nPaquets critiques/hauts: " + strings.Join(top, ", "))
	}
	return b.String()
}

// reportable turns a path printed by a tool into a root-relative one, and says
// whether it may be reported.
func reportable(root, path string, allow func(string) bool) (string, bool) {
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return "", false
		}
		path = rel
	}
	path = filepath.ToSlash(filepath.Clean(path))
	if !filepath.IsLocal(path) {
		return "", false
	}
	return path, allow == nil || allow(path)
}

func runLocalSemgrep(ctx context.Context, root string, allow func(string) bool) string {
	bin, err := exec.LookPath("semgrep")
	if err != nil {
		return ""
	}
	// Stay strictly offline: only run when the repo provides local Semgrep rules.
	var localCfg string
	for _, candidate := range []string{".semgrep.yml", ".semgrep.yaml", ".semgrep"} {
		p := filepath.Join(root, candidate)
		if _, statErr := os.Stat(p); statErr == nil {
			localCfg = p
			break
		}
	}
	if localCfg == "" {
		return ""
	}
	// Only the rule, file and line are kept: Semgrep's text output quotes source
	// lines, including from files that must not reach a model.
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "scan", "--config", localCfg, "--json", "--quiet", "--metrics=off", root)
	cmd.Dir = root
	cmd.Env = toolEnv()
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	_ = cmd.Run()
	var doc struct {
		Results []struct {
			CheckID string `json:"check_id"`
			Path    string `json:"path"`
			Start   struct {
				Line int `json:"line"`
			} `json:"start"`
		} `json:"results"`
	}
	if json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &doc) != nil {
		return ""
	}
	var lines []string
	for _, r := range doc.Results {
		if rel, ok := reportable(root, r.Path, allow); ok {
			lines = append(lines, fmt.Sprintf("%s:%d [%s]", rel, r.Start.Line, r.CheckID))
		}
	}
	if len(lines) == 0 {
		return "OK (0 alerte Semgrep locale)"
	}
	return capLines(strings.Join(lines, "\n"), 30)
}

func runLocalGitleaks(ctx context.Context, root string, allow func(string) bool) string {
	bin, err := exec.LookPath("gitleaks")
	if err != nil {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "detect", "--source", root, "--no-git", "--redact", "--no-banner", "--log-level", "error", "--report-format", "json", "--report-path", "-")
	cmd.Env = toolEnv()
	cmd.Dir = root
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	err = cmd.Run()
	if err == nil {
		return "OK (aucun secret détecté)"
	}
	var leaks []struct {
		RuleID    string `json:"RuleID"`
		File      string `json:"File"`
		StartLine int    `json:"StartLine"`
	}
	if jerr := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &leaks); jerr != nil || len(leaks) == 0 {
		return ""
	}
	var lines []string
	for _, l := range leaks {
		if rel, ok := reportable(root, l.File, allow); ok {
			lines = append(lines, fmt.Sprintf("%s:%d [%s] (valeur masquée)", rel, l.StartLine, l.RuleID))
		}
	}
	if len(lines) == 0 {
		return "OK (aucun secret détecté dans les fichiers analysés)"
	}
	return capLines(strings.Join(lines, "\n"), 20)
}

func capLines(s string, maxLines int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) <= maxLines {
		return strings.TrimSpace(s)
	}
	return strings.Join(lines[:maxLines], "\n") + fmt.Sprintf("\n… (%d lignes supplémentaires)", len(lines)-maxLines)
}
