package audit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultOllamaURL is the standard local Ollama HTTP API endpoint.
const DefaultOllamaURL = "http://127.0.0.1:11434"

// OllamaTag represents one installed model returned by GET /api/tags.
type OllamaTag struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// OllamaClient talks to Ollama's native API for model discovery, health checks,
// and explicit unloading (keep_alive: 0) between sequential audit roles.
type OllamaClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewOllamaClient creates a client for baseURL (default DefaultOllamaURL).
func NewOllamaClient(baseURL string) *OllamaClient {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = DefaultOllamaURL
	}
	return &OllamaClient{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		HTTPClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// Tags returns all models currently installed in Ollama indexed by tag name.
func (c *OllamaClient) Tags(ctx context.Context) (map[string]OllamaTag, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama /api/tags: HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Models []OllamaTag `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode ollama /api/tags: %w", err)
	}
	out := make(map[string]OllamaTag, len(payload.Models))
	for _, m := range payload.Models {
		out[m.Name] = m
	}
	return out, nil
}

// Reachable verifies that Ollama answers /api/tags with HTTP 200.
func (c *OllamaClient) Reachable(ctx context.Context) error {
	_, err := c.Tags(ctx)
	return err
}

// Unload asks Ollama to immediately evict model from RAM/VRAM (keep_alive: 0).
// Best-effort: callers may log or ignore errors if Ollama already unloaded it.
func (c *OllamaClient) Unload(ctx context.Context, model string) error {
	model = strings.TrimPrefix(strings.TrimSpace(model), "ollama-local/")
	if model == "" {
		return nil
	}
	unloadCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := json.Marshal(map[string]any{
		"model":      model,
		"keep_alive": 0,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(unloadCtx, http.MethodPost, c.BaseURL+"/api/generate", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama unload %s: HTTP %d", model, resp.StatusCode)
	}
	return nil
}

// HasTag checks whether a requested model tag exists in Ollama's installed map,
// accepting implicit ":latest" equivalence.
func HasTag(tags map[string]OllamaTag, model string) (OllamaTag, bool) {
	m := strings.TrimPrefix(strings.TrimSpace(model), "ollama-local/")
	if t, ok := tags[m]; ok {
		return t, true
	}
	if !strings.Contains(m, ":") {
		if t, ok := tags[m+":latest"]; ok {
			return t, true
		}
	}
	return OllamaTag{}, false
}

// AvailableRAMBytes returns Linux MemAvailable in bytes (0 if unavailable).
var AvailableRAMBytes = readLinuxMemAvailable

func readLinuxMemAvailable() uint64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			if kb, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				return kb * 1024
			}
		}
	}
	return 0
}
