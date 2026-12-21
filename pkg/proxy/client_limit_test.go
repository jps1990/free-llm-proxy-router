package proxy

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/accesskeys"
)

func TestManagedClientLimit(t *testing.T) {
	store := accesskeys.Store(filepath.Join(t.TempDir(), accesskeys.Filename))
	first, err := store.Issue(context.Background(), "cursor", false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Issue(context.Background(), "other", false)
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	previousLog := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previousLog) })
	handler := managedAuthMiddleware(store, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	call := func(header, token string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/openai/deployments/jpcode/chat/completions", nil)
		req.Header.Set(header, token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("got %d, want %d", rec.Code, want)
		}
		if want == http.StatusTooManyRequests {
			seconds, err := strconv.Atoi(rec.Header().Get("Retry-After"))
			if err != nil || seconds < 1 || seconds > 60 {
				t.Fatalf("invalid Retry-After: %q", rec.Header().Get("Retry-After"))
			}
		}
	}
	call("api-key", "unknown", http.StatusUnauthorized)
	for i := 0; i < accesskeys.DefaultRequestsPerMinute; i++ {
		call("Authorization", "Bearer "+first, http.StatusNoContent)
	}
	call("api-key", first, http.StatusTooManyRequests)
	call("api-key", second, http.StatusNoContent)
	rotated, err := store.Issue(context.Background(), "cursor", true)
	if err != nil {
		t.Fatal(err)
	}
	call("api-key", first, http.StatusUnauthorized)
	call("api-key", rotated, http.StatusTooManyRequests)
	if err := store.SetLimit(context.Background(), "cursor", accesskeys.DefaultRequestsPerMinute+1); err != nil {
		t.Fatal(err)
	}
	call("api-key", rotated, http.StatusNoContent)
	call("api-key", rotated, http.StatusTooManyRequests)
	log.SetOutput(previousLog)
	if !strings.Contains(logs.String(), `client_key="cursor"`) || !strings.Contains(logs.String(), `client_key="other"`) {
		t.Fatal("missing named key audit events")
	}
	for _, secret := range []string{first, second, rotated} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("found a client secret in the logs")
		}
	}
}

func TestClientLimitRollingWindow(t *testing.T) {
	limiter := newClientRateLimiter()
	now := time.Now()
	limiter.now = func() time.Time { return now }
	key := accesskeys.Key{Name: "cursor", RequestsPerMinute: 2}
	if wait := limiter.retryAfter(key); wait != 0 {
		t.Fatal(wait)
	}
	now = now.Add(30 * time.Second)
	if wait := limiter.retryAfter(key); wait != 0 {
		t.Fatal(wait)
	}
	// A lowered limit must wait for both previously admitted requests to expire.
	key.RequestsPerMinute = 1
	if wait := limiter.retryAfter(key); wait != time.Minute {
		t.Fatalf("wait after lowering limit = %s", wait)
	}
	now = now.Add(30 * time.Second)
	if wait := limiter.retryAfter(key); wait != 30*time.Second {
		t.Fatalf("wait at first expiration = %s", wait)
	}
	now = now.Add(30 * time.Second)
	if wait := limiter.retryAfter(key); wait != 0 {
		t.Fatalf("wait after window expires = %s", wait)
	}
}

func TestClientLimitConcurrentRequests(t *testing.T) {
	limiter := newClientRateLimiter()
	key := accesskeys.Key{Name: "cursor", RequestsPerMinute: 5}
	var group sync.WaitGroup
	var admitted atomic.Int32
	for i := 0; i < 40; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if limiter.retryAfter(key) == 0 {
				admitted.Add(1)
			}
		}()
	}
	group.Wait()
	if admitted.Load() != 5 {
		t.Fatalf("admitted %d, want 5", admitted.Load())
	}
}

func TestStaticAuthClientLimit(t *testing.T) {
	h := authMiddleware("legacy-test", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for i := 0; i <= accesskeys.DefaultRequestsPerMinute; i++ {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("api-key", "legacy-test")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		want := http.StatusNoContent
		if i == accesskeys.DefaultRequestsPerMinute {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("request %d: got %d, want %d", i+1, rec.Code, want)
		}
	}
}
