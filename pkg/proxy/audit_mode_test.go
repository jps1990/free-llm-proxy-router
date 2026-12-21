package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/catalog"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/ratelimit"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/reliability"
	"github.com/kaiser-data/free-llm-proxy-router/pkg/strategy"
)

func newAuditTestServer(upstreamURL string, strictAgents, singleModel bool) *Server {
	cfg := &config.Config{
		Providers: []config.ProviderConfig{{
			ID:      "ollama-local",
			BaseURL: upstreamURL + "/v1",
			APIKey:  "ollama",
			Enabled: true,
			Timeout: "5s",
		}},
		Fallback: config.FallbackConfig{MaxAttempts: 2, RequestTimeout: 10 * time.Second},
	}
	cfg.Proxy.Strategy = "reliable"
	cfg.Proxy.StrictAgents = strictAgents
	cfg.Proxy.SingleModelOllama = singleModel
	cfg.Proxy.Agents = map[string]config.AgentProfile{
		"audit-sast":   {Model: "ollama-local/m1"},
		"audit-crypto": {Model: "ollama-local/m2"},
	}
	cat := &catalog.Catalog{Entries: []catalog.CatalogEntry{
		{ProviderID: "ollama-local", ModelID: "m1", IsFree: true},
		{ProviderID: "ollama-local", ModelID: "m2", IsFree: true},
	}}
	rl, rel := ratelimit.NewGlobalTracker(), reliability.New()
	reg := strategy.NewRegistry(rel, rl, "", "", 3, 5, strategy.LongContextOptions{})
	s, err := NewServer(cfg, cat, reg, rl, nil, rel)
	if err != nil {
		panic(err)
	}
	return s
}

func TestStrictAgents_ReturnsUpstreamErrorWithoutFallbackOrCooldown(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, `{"error":"model crashed in ollama"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"model":"m1","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	s := newAuditTestServer(upstream.URL, true, false)

	// Call 1 fails upstream -> must return 502 with upstream error, no fallback to m2.
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"audit-sast","messages":[{"role":"user","content":"scan"}]}`))
	s.handleChatCompletions(rec1, req1)
	if rec1.Code != http.StatusBadGateway {
		t.Fatalf("call 1 status = %d, want 502; body=%s", rec1.Code, rec1.Body.String())
	}
	if !strings.Contains(rec1.Body.String(), "model crashed in ollama") {
		t.Fatalf("call 1 body = %q, want upstream error", rec1.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("calls after call 1 = %d, want 1 (no fallback to strategy chain)", calls.Load())
	}

	// Call 2 must succeed immediately (no 5-minute cooldown recorded).
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"audit-sast","messages":[{"role":"user","content":"scan again"}]}`))
	s.handleChatCompletions(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("call 2 status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}
}

func TestStrictAgents_TransportErrorReturns502(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := upstream.URL
	upstream.Close()

	s := newAuditTestServer(deadURL, true, false)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"audit-sast","messages":[{"role":"user","content":"scan"}]}`))
	s.handleChatCompletions(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502; body=%s", rec.Code, rec.Body.String())
	}
	body := strings.ToLower(rec.Body.String())
	if strings.Contains(body, "rate-limited") {
		t.Fatalf("must not return misleading rate-limited error: %s", rec.Body.String())
	}
	if !strings.Contains(body, "connect") && !strings.Contains(body, "refused") {
		t.Fatalf("expected transport error detail, got: %s", rec.Body.String())
	}
}

func TestSingleModelOllama_SerializesAndUnloadsPreviousModel(t *testing.T) {
	var inFlight atomic.Int32
	var maxConcurrent atomic.Int32
	var mu sync.Mutex
	var events []string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		model, _ := payload["model"].(string)

		if r.URL.Path == "/api/generate" {
			ka, _ := payload["keep_alive"].(float64)
			mu.Lock()
			events = append(events, fmt.Sprintf("unload:%s:%.0f", model, ka))
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, `{"done":true}`)
			return
		}

		cur := inFlight.Add(1)
		for {
			prev := maxConcurrent.Load()
			if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}
		mu.Lock()
		events = append(events, "chat:"+model)
		mu.Unlock()
		time.Sleep(80 * time.Millisecond)
		inFlight.Add(-1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"model":"`+model+`","choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	s := newAuditTestServer(upstream.URL, true, true)
	var wg sync.WaitGroup
	wg.Add(2)
	for _, agent := range []string{"audit-sast", "audit-crypto"} {
		agent := agent
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
				strings.NewReader(`{"model":"`+agent+`","messages":[{"role":"user","content":"hi"}]}`))
			s.handleChatCompletions(rec, req)
			if rec.Code != http.StatusOK {
				t.Errorf("%s status = %d; body=%s", agent, rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()

	if maxConcurrent.Load() != 1 {
		t.Fatalf("maxConcurrent = %d, want 1", maxConcurrent.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 3 {
		t.Fatalf("events = %v, want 3 (chat first, unload first, chat second)", events)
	}
	firstModel := strings.TrimPrefix(events[0], "chat:")
	if events[1] != "unload:"+firstModel+":0" {
		t.Fatalf("events = %v, want unload:%s:0 between chats", events, firstModel)
	}
}

func TestSingleModelOllama_RespectsContextCancelWhileWaiting(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/generate" {
			w.WriteHeader(http.StatusOK)
			return
		}
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"model":"m1","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	s := newAuditTestServer(upstream.URL, true, true)
	done1 := make(chan struct{})
	go func() {
		defer close(done1)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
			strings.NewReader(`{"model":"audit-sast","messages":[{"role":"user","content":"slow"}]}`))
		s.handleChatCompletions(rec, req)
	}()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"audit-crypto","messages":[{"role":"user","content":"waiting"}]}`)).WithContext(ctx)
	start := time.Now()
	s.handleChatCompletions(rec2, req2)
	elapsed := time.Since(start)

	close(release)
	<-done1

	if elapsed > 2*time.Second {
		t.Fatalf("waiter blocked for %v, expected prompt cancellation", elapsed)
	}
	if rec2.Code != http.StatusGatewayTimeout && rec2.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 504/502 on cancelled wait; body=%s", rec2.Code, rec2.Body.String())
	}
}

func TestStrictAgents_MissingCatalogModelReturns404(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("upstream must not be called when strict agent model is missing from catalog")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	s := newAuditTestServer(upstream.URL, true, false)
	cfg := s.config()
	cfg.Proxy.Agents["audit-broken"] = config.AgentProfile{Model: "ollama-local/missing-model"}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"audit-broken","messages":[{"role":"user","content":"hi"}]}`))
	s.handleChatCompletions(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "missing-model") {
		t.Fatalf("body = %q, want missing-model detail", rec.Body.String())
	}
}

func TestSingleModelOllama_StreamReleasesGateAfterStreamClose(t *testing.T) {
	var order []string
	var mu sync.Mutex
	record := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}

	st := &upstreamStream{}
	st.onClose(func() { record("close_body") })
	st.onCloseLast(func() { record("release_gate") })
	st.Close()

	if len(order) != 2 || order[0] != "close_body" || order[1] != "release_gate" {
		t.Fatalf("close order = %v, want [close_body release_gate]", order)
	}
}

