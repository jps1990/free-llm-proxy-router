package proxy

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/accesskeys"
)

// authMiddleware checks the optional proxy auth token.
// If no token is configured, all requests pass through.
// API keys from upstream providers are NEVER logged.
func authMiddleware(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	rawToken := sha256.Sum256([]byte(token))
	bearerToken := sha256.Sum256([]byte("Bearer " + token))
	limiter := newClientRateLimiter()
	key := accesskeys.Key{Name: "default", RequestsPerMinute: accesskeys.DefaultRequestsPerMinute}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		azure := sha256.Sum256([]byte(r.Header.Get("api-key")))
		allowed := subtle.ConstantTimeCompare(auth[:], bearerToken[:]) |
			subtle.ConstantTimeCompare(auth[:], rawToken[:]) |
			subtle.ConstantTimeCompare(azure[:], rawToken[:])
		if allowed == 1 {
			if limiter.allow(w, key) {
				log.Printf("client_key=%q outcome=admitted", key.Name)
				next.ServeHTTP(w, r)
			}
			return
		}
		writeError(w, http.StatusUnauthorized, "authentication_error", "invalid_api_key", "invalid or missing proxy auth token")
	})
}

func managedAuthMiddleware(store accesskeys.Store, next http.Handler) http.Handler {
	limiter := newClientRateLimiter()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key, ok := store.Authenticate(r.Header.Get("Authorization"), r.Header.Get("api-key")); ok {
			if limiter.allow(w, key) {
				log.Printf("client_key=%q outcome=admitted", key.Name)
				next.ServeHTTP(w, r)
			}
			return
		}
		writeError(w, http.StatusUnauthorized, "authentication_error", "invalid_api_key", "invalid or missing proxy auth token")
	})
}

// loggingMiddleware logs request method, path, status, duration and, for a
// chat answer, the model that gave it (X-Used-Model).
// It does NOT log Authorization headers, request bodies, or API keys.
func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &responseWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)
		model := ""
		if m := w.Header().Get("X-Used-Model"); m != "" {
			model = fmt.Sprintf(" model=%q", m) // quoted: the provider chose the name
		}
		log.Printf("%s %s %d %v%s", r.Method, r.URL.Path, rw.status, time.Since(start), model)
	})
}

// recoveryMiddleware catches panics and returns a 500.
func recoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic: %v", rec)
				writeError(w, http.StatusInternalServerError, "server_error", "internal_error", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// responseWriter wraps http.ResponseWriter to capture the status code.
type responseWriter struct {
	http.ResponseWriter
	status int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.status = code
	rw.ResponseWriter.WriteHeader(code)
}

// Flush lets streaming handlers push SSE chunks through the wrapper.
func (rw *responseWriter) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the underlying writer to http.ResponseController.
func (rw *responseWriter) Unwrap() http.ResponseWriter { return rw.ResponseWriter }
