package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestAuditStatusJSON(t *testing.T) {
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			io.WriteString(w, `{"status":"ok"}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer proxySrv.Close()

	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			io.WriteString(w, `{"models":[{"name":"IHA089/drana-infinity-3b:3b","size":2100000000},{"name":"h4cker/hacker-ai:latest","size":4800000000}]}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ollamaSrv.Close()

	cmd := auditCommand()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{
		"status",
		"--proxy", proxySrv.URL,
		"--ollama", ollamaSrv.URL,
		"--skills-dir", filepath.Join("..", "..", "skills"),
		"--json",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("audit status --json failed: %v\nout=%s", err, buf.String())
	}

	var out struct {
		Running           bool `json:"running"`
		OllamaReachable   bool `json:"ollama_reachable"`
		AvailableRAMBytes uint64 `json:"available_ram_bytes"`
		Skills            []struct {
			ID        string `json:"id"`
			Agent     string `json:"agent"`
			Model     string `json:"model"`
			Installed bool   `json:"installed"`
			Heavy     bool   `json:"heavy"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON: %v\nraw=%s", err, buf.String())
	}
	if !out.Running || !out.OllamaReachable {
		t.Fatalf("expected running=true and ollama_reachable=true, got %+v", out)
	}
	if len(out.Skills) != 6 {
		t.Fatalf("got %d skills, want 6", len(out.Skills))
	}
	if !out.Skills[0].Installed || !out.Skills[1].Installed || out.Skills[2].Installed {
		t.Fatalf("unexpected installed flags: %+v", out.Skills)
	}
}

func TestAuditSkillsJSON(t *testing.T) {
	cmd := auditCommand()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{
		"skills",
		"--skills-dir", filepath.Join("..", "..", "skills"),
		"--ollama", "http://127.0.0.1:1", // unreachable is fine for listing
		"--json",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("audit skills --json failed: %v", err)
	}
	var skills []struct {
		ID    string `json:"id"`
		Agent string `json:"agent"`
		Model string `json:"model"`
		Order int    `json:"order"`
		Heavy bool   `json:"heavy"`
	}
	if err := json.Unmarshal(buf.Bytes(), &skills); err != nil {
		t.Fatalf("invalid JSON: %v\nraw=%s", err, buf.String())
	}
	if len(skills) != 6 || skills[0].ID != "triage" || !skills[4].Heavy {
		t.Fatalf("unexpected skills list: %+v", skills)
	}
}
