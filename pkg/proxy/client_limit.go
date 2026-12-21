package proxy

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/accesskeys"
)

// Each admitted request occupies one slot in the key's rolling minute,
// independent of the model, client IP or authentication header.
type clientRateLimiter struct {
	mu        sync.Mutex
	requests  map[string][]time.Time
	lastSweep time.Time
	now       func() time.Time
}

func newClientRateLimiter() *clientRateLimiter {
	return &clientRateLimiter{
		requests: make(map[string][]time.Time),
		now:      time.Now,
	}
}

func (limiter *clientRateLimiter) retryAfter(key accesskeys.Key) time.Duration {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()

	now := limiter.now()
	cutoff := now.Add(-time.Minute)
	// Drop idle keys, including ones that have been revoked. No background
	// worker or state is needed for callers who never authenticate.
	if now.Sub(limiter.lastSweep) >= time.Minute {
		for name, requests := range limiter.requests {
			if !requests[len(requests)-1].After(cutoff) {
				delete(limiter.requests, name)
			}
		}
		limiter.lastSweep = now
	}

	requests := limiter.requests[key.Name]
	for len(requests) > 0 && !requests[0].After(cutoff) {
		requests = requests[1:]
	}
	if len(requests) >= key.RequestsPerMinute {
		// The limit may have been lowered since these requests were admitted.
		limiter.requests[key.Name] = requests
		return requests[len(requests)-key.RequestsPerMinute].Add(time.Minute).Sub(now)
	}
	limiter.requests[key.Name] = append(requests, now)
	return 0
}

func (limiter *clientRateLimiter) allow(w http.ResponseWriter, key accesskeys.Key) bool {
	wait := limiter.retryAfter(key)
	if wait == 0 {
		return true
	}
	seconds := (wait + time.Second - 1) / time.Second
	w.Header().Set("Retry-After", strconv.FormatInt(int64(seconds), 10))
	w.Header().Set("Cache-Control", "no-store")
	writeError(w, http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded",
		"API key request limit exceeded; retry after the Retry-After interval")
	return false
}
