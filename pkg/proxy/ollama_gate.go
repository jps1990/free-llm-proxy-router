package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ollamaGate ensures at most one local Ollama model is active at a time.
// Whenever a request switches to a different model, it sends a best-effort
// keep_alive: 0 unload request for the previous model so RAM/VRAM is freed
// before the next GGUF loads.
type ollamaGate struct {
	sem        chan struct{}
	mu         sync.Mutex
	lastOrigin string
	lastModel  string
}

func newOllamaGate() *ollamaGate {
	return &ollamaGate{sem: make(chan struct{}, 1)}
}

// Acquire waits for exclusive access to the local Ollama instance (respecting
// ctx cancellation), unloads the previously loaded model if modelID changed,
// and returns a release function that must be called once the request finishes.
func (g *ollamaGate) Acquire(ctx context.Context, baseURL, modelID string, client *http.Client) (func(), error) {
	select {
	case g.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	origin := ollamaOrigin(baseURL)
	g.mu.Lock()
	prevOrigin, prevModel := g.lastOrigin, g.lastModel
	g.mu.Unlock()

	if prevModel != "" && (prevModel != modelID || prevOrigin != origin) {
		unloadOllamaModel(ctx, client, prevOrigin, prevModel)
	}

	g.mu.Lock()
	g.lastOrigin = origin
	g.lastModel = modelID
	g.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			<-g.sem
		})
	}, nil
}

func ollamaOrigin(baseURL string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	trimmed = strings.TrimSuffix(trimmed, "/v1")
	return strings.TrimRight(trimmed, "/")
}

func isLoopbackBaseURL(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

func unloadOllamaModel(ctx context.Context, client *http.Client, origin, model string) {
	if origin == "" || model == "" {
		return
	}
	if client == nil {
		client = http.DefaultClient
	}
	unloadCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	body, err := json.Marshal(map[string]any{
		"model":      model,
		"keep_alive": 0,
	})
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(unloadCtx, http.MethodPost, origin+"/api/generate", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("ollama gate: best-effort unload %s failed: %v", model, err)
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
}
