package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func makeTempExpoRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func makeTempSkills(t *testing.T, roles []Role) string {
	t.Helper()
	dir := t.TempDir()
	for _, r := range roles {
		sdir := filepath.Join(dir, "audit-"+r.ID)
		if err := os.MkdirAll(sdir, 0o755); err != nil {
			t.Fatal(err)
		}
		md := fmt.Sprintf(`---
name: audit-%s
description: %s
role_id: %s
agent: %s
model: %s
title: %s
order: %d
mode: %s
context_budget_chars: %d
max_output_tokens: %d
heavy: %t
---

%s
`, r.ID, r.Title, r.ID, r.Agent, r.Model, r.Title, r.Order, r.Mode, r.ContextBudgetChars, r.MaxOutputTokens, r.Heavy, r.SystemBrief)
		if err := os.WriteFile(filepath.Join(sdir, "SKILL.md"), []byte(md), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRun_PreflightFailsWithMissingModelHint(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			io.WriteString(w, `{"models":[{"name":"IHA089/drana-infinity-3b:3b","size":2000000000}]}`)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ollama.Close()

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			io.WriteString(w, `{"status":"ok"}`)
			return
		}
		t.Errorf("proxy should not be called when preflight fails")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer proxy.Close()

	repo := makeTempExpoRepo(t, map[string]string{"app.json": `{"expo":{"name":"demo"}}`})
	skillsDir := makeTempSkills(t, []Role{
		{ID: "triage", Agent: "audit-triage", Model: "IHA089/drana-infinity-3b:3b", Title: "Triage", Order: 1, Mode: "manifest", ContextBudgetChars: 8000, MaxOutputTokens: 512, SystemBrief: "triage"},
		{ID: "sast", Agent: "audit-sast", Model: "h4cker/hacker-ai:latest", Title: "SAST", Order: 2, Mode: "batched_code", ContextBudgetChars: 8000, MaxOutputTokens: 512, SystemBrief: "sast"},
	})

	_, err := Run(context.Background(), ScanOptions{
		Root:          repo,
		ProxyURL:      proxy.URL,
		OllamaURL:     ollama.URL,
		SkillsDir:     skillsDir,
		OutDir:        t.TempDir(),
		PassiveChecks: false,
	})
	if err == nil {
		t.Fatal("expected preflight error for missing model, got nil")
	}
	if !strings.Contains(err.Error(), "ollama pull h4cker/hacker-ai:latest") {
		t.Fatalf("error = %q, want ollama pull hint", err.Error())
	}
}

func TestRun_BatchesCodeWithinContextBudgetAndUnloadsBetweenRoles(t *testing.T) {
	var mu sync.Mutex
	var unloads []string
	var sastBatchLengths []int

	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			io.WriteString(w, `{"models":[{"name":"m-triage","size":1000},{"name":"m-sast","size":1000}]}`)
		case "/api/generate":
			var p map[string]any
			_ = json.NewDecoder(r.Body).Decode(&p)
			mu.Lock()
			unloads = append(unloads, fmt.Sprintf("%v:%.0f", p["model"], p["keep_alive"]))
			mu.Unlock()
			io.WriteString(w, `{"done":true}`)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer ollama.Close()

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			io.WriteString(w, `{"status":"ok"}`)
			return
		}
		var req struct {
			Model     string        `json:"model"`
			MaxTokens int           `json:"max_tokens"`
			Messages  []chatMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		userLen := len(req.Messages[1].Content)
		if req.Model == "audit-sast" {
			mu.Lock()
			sastBatchLengths = append(sastBatchLengths, userLen)
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"- **Finding test** — [Haute] src/f0.tsx:1 preuve"}}]}`)
	}))
	defer proxy.Close()

	files := map[string]string{}
	bigChunk := strings.Repeat("export const x = 'hello';\n", 140) // ~3640 bytes each
	for i := 0; i < 6; i++ {
		files[fmt.Sprintf("src/f%d.tsx", i)] = bigChunk
	}
	repo := makeTempExpoRepo(t, files)
	skillsDir := makeTempSkills(t, []Role{
		{ID: "triage", Agent: "audit-triage", Model: "m-triage", Title: "Triage", Order: 1, Mode: "manifest", ContextBudgetChars: 7000, MaxOutputTokens: 512, SystemBrief: "triage"},
		{ID: "sast", Agent: "audit-sast", Model: "m-sast", Title: "SAST", Order: 2, Mode: "batched_code", ContextBudgetChars: 7000, MaxOutputTokens: 512, SystemBrief: "sast"},
	})

	res, err := Run(context.Background(), ScanOptions{
		Root:          repo,
		ProxyURL:      proxy.URL,
		OllamaURL:     ollama.URL,
		SkillsDir:     skillsDir,
		OutDir:        t.TempDir(),
		MaxFiles:      10,
		PassiveChecks: false,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(sastBatchLengths) < 2 {
		t.Fatalf("expected >=2 sast batches for 6x3.6KB files with 7000 budget, got %d (%v)", len(sastBatchLengths), sastBatchLengths)
	}
	for i, n := range sastBatchLengths {
		if n > 7500 {
			t.Errorf("batch %d payload length = %d, exceeded budget", i, n)
		}
	}
	if len(unloads) < 2 || unloads[0] != "m-triage:0" || unloads[1] != "m-sast:0" {
		t.Fatalf("unloads = %v, want m-triage:0 then m-sast:0", unloads)
	}
	if _, err := os.Stat(filepath.Join(res.RunDir, "findings.json")); err != nil {
		t.Fatalf("expected findings.json in %s: %v", res.RunDir, err)
	}
	if _, err := os.Stat(filepath.Join(res.RunDir, "status.json")); err != nil {
		t.Fatalf("expected status.json in %s: %v", res.RunDir, err)
	}
}

func TestRun_HandlesOversizedSingleFileWithoutLoop(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			io.WriteString(w, `{"models":[{"name":"m-sast","size":1000}]}`)
			return
		}
		io.WriteString(w, `{"done":true}`)
	}))
	defer ollama.Close()

	calls := 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			io.WriteString(w, `{"status":"ok"}`)
			return
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"Aucun finding"}}]}`)
	}))
	defer proxy.Close()

	repo := makeTempExpoRepo(t, map[string]string{
		"src/huge.tsx": strings.Repeat("const line = 1234567890;\n", 800), // ~20 KB
	})
	skillsDir := makeTempSkills(t, []Role{
		{ID: "sast", Agent: "audit-sast", Model: "m-sast", Title: "SAST", Order: 1, Mode: "batched_code", ContextBudgetChars: 4000, MaxOutputTokens: 512, SystemBrief: "sast"},
	})

	_, err := Run(context.Background(), ScanOptions{
		Root:          repo,
		ProxyURL:      proxy.URL,
		OllamaURL:     ollama.URL,
		SkillsDir:     skillsDir,
		OutDir:        t.TempDir(),
		PassiveChecks: false,
	})
	if err != nil {
		t.Fatalf("Run failed on oversized file: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestRun_CheckpointsAndResumesAfterMidRunOllamaCrash(t *testing.T) {
	var mu sync.Mutex
	ollamaDown := false
	calledRoles := map[string]int{}

	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		down := ollamaDown
		mu.Unlock()
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/api/tags" {
			io.WriteString(w, `{"models":[{"name":"m1","size":100},{"name":"m2","size":100},{"name":"m3","size":100}]}`)
			return
		}
		io.WriteString(w, `{"done":true}`)
	}))
	defer ollama.Close()

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			io.WriteString(w, `{"status":"ok"}`)
			return
		}
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		calledRoles[req.Model]++
		if req.Model == "audit-sast" {
			ollamaDown = true // simulate Ollama crashing right after sast
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"ok from `+req.Model+`"}}]}`)
	}))
	defer proxy.Close()

	repo := makeTempExpoRepo(t, map[string]string{"src/app.tsx": "export default function App(){return null;}"})
	skillsDir := makeTempSkills(t, []Role{
		{ID: "triage", Agent: "audit-triage", Model: "m1", Title: "Triage", Order: 1, Mode: "manifest", ContextBudgetChars: 8000, MaxOutputTokens: 512, SystemBrief: "triage"},
		{ID: "sast", Agent: "audit-sast", Model: "m2", Title: "SAST", Order: 2, Mode: "batched_code", ContextBudgetChars: 8000, MaxOutputTokens: 512, SystemBrief: "sast"},
		{ID: "report", Agent: "audit-report", Model: "m3", Title: "Report", Order: 3, Mode: "synthesis", ContextBudgetChars: 8000, MaxOutputTokens: 512, SystemBrief: "report"},
	})
	outDir := t.TempDir()

	res1, err := Run(context.Background(), ScanOptions{
		Root:          repo,
		ProxyURL:      proxy.URL,
		OllamaURL:     ollama.URL,
		SkillsDir:     skillsDir,
		OutDir:        outDir,
		PassiveChecks: false,
	})
	if err == nil {
		t.Fatal("expected error when Ollama becomes unreachable mid-run")
	}
	if res1.RunDir == "" {
		t.Fatal("expected partial RunDir to be returned for resume")
	}
	if _, err := os.Stat(filepath.Join(res1.RunDir, "01-triage.md")); err != nil {
		t.Fatalf("missing checkpoint 01-triage.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(res1.RunDir, "02-sast.md")); err != nil {
		t.Fatalf("missing checkpoint 02-sast.md: %v", err)
	}

	// Bring Ollama back online and resume -> triage & sast must NOT be called again!
	mu.Lock()
	ollamaDown = false
	mu.Unlock()

	res2, err := Run(context.Background(), ScanOptions{
		Root:          repo,
		ProxyURL:      proxy.URL,
		OllamaURL:     ollama.URL,
		SkillsDir:     skillsDir,
		ResumeDir:     res1.RunDir,
		PassiveChecks: false,
	})
	if err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	if calledRoles["audit-triage"] != 1 || calledRoles["audit-sast"] != 1 || calledRoles["audit-report"] != 1 {
		t.Fatalf("unexpected call counts after resume: %v", calledRoles)
	}
	if _, err := os.Stat(res2.ReportPath); err != nil {
		t.Fatalf("missing final report after resume: %v", err)
	}
}

func TestRun_SkipHeavyAndModelOverrides(t *testing.T) {
	calledModels := []string{}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			io.WriteString(w, `{"status":"ok"}`)
			return
		}
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		calledModels = append(calledModels, req.Model)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer proxy.Close()

	repo := makeTempExpoRepo(t, map[string]string{"src/app.tsx": "export default 1;"})
	skillsDir := makeTempSkills(t, []Role{
		{ID: "triage", Agent: "audit-triage", Model: "m1", Title: "Triage", Order: 1, Mode: "manifest", ContextBudgetChars: 8000, MaxOutputTokens: 512, SystemBrief: "triage"},
		{ID: "deep", Agent: "audit-deep", Model: "m-huge", Title: "Deep", Order: 2, Mode: "synthesis", ContextBudgetChars: 8000, MaxOutputTokens: 512, Heavy: true, SystemBrief: "deep"},
	})

	res, err := Run(context.Background(), ScanOptions{
		Root:           repo,
		ProxyURL:       proxy.URL,
		SkipOllama:     true,
		SkipHeavy:      true,
		SkillsDir:      skillsDir,
		OutDir:         t.TempDir(),
		PassiveChecks:  false,
		ModelOverrides: map[string]string{"triage": "coding"},
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if len(calledModels) != 1 || calledModels[0] != "coding" {
		t.Fatalf("calledModels = %v, want [coding] (deep skipped, triage overridden)", calledModels)
	}
	if len(res.Warnings) == 0 {
		t.Fatal("expected warning noting heavy role was skipped")
	}
}

func TestRun_RejectsUnknownRoles(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"status":"ok"}`)
	}))
	defer proxy.Close()

	repo := makeTempExpoRepo(t, map[string]string{"src/app.tsx": "export default 1;"})
	_, err := Run(context.Background(), ScanOptions{
		Root:          repo,
		ProxyURL:      proxy.URL,
		SkipOllama:    true,
		Roles:         []string{"nonexistent-role"},
		OutDir:        t.TempDir(),
		PassiveChecks: false,
	})
	if err == nil {
		t.Fatal("expected error for unknown role name, got nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "unknown") {
		t.Fatalf("error = %q, want unknown role message", err.Error())
	}
}

func TestRun_SubtractsSystemPromptFromContextBudget(t *testing.T) {
	var maxUserLen int
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			io.WriteString(w, `{"status":"ok"}`)
			return
		}
		var req struct {
			Messages []chatMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		total := len(req.Messages[0].Content) + len(req.Messages[1].Content)
		if total > maxUserLen {
			maxUserLen = total
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer proxy.Close()

	files := map[string]string{
		"src/a.tsx": strings.Repeat("const a = 1;\n", 300),
		"src/b.tsx": strings.Repeat("const b = 2;\n", 300),
	}
	repo := makeTempExpoRepo(t, files)
	bigSystem := strings.Repeat("S", 2500)
	skillsDir := makeTempSkills(t, []Role{
		{ID: "sast", Agent: "audit-sast", Model: "m1", Title: "SAST", Order: 1, Mode: "batched_code", ContextBudgetChars: 6000, MaxOutputTokens: 512, SystemBrief: bigSystem},
	})

	_, err := Run(context.Background(), ScanOptions{
		Root:          repo,
		ProxyURL:      proxy.URL,
		SkipOllama:    true,
		SkillsDir:     skillsDir,
		OutDir:        t.TempDir(),
		PassiveChecks: false,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if maxUserLen > 6200 {
		t.Fatalf("combined system+user length = %d, exceeded 6000 context budget", maxUserLen)
	}
}

