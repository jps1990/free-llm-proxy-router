package doctor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/config"
)

func TestCheckClassifiesKeys(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer good":
			w.WriteHeader(http.StatusOK)
		case "Bearer bad":
			w.WriteHeader(http.StatusUnauthorized)
		case "Bearer busy":
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
		case "Bearer moved":
			w.Header().Set("Location", "http://elsewhere.invalid/")
			w.WriteHeader(http.StatusMovedPermanently)
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	defer srv.Close()

	t.Setenv("DOCTOR_KEY_GOOD", "good")
	t.Setenv("DOCTOR_KEY_BAD", "bad")
	t.Setenv("DOCTOR_KEY_BUSY", "busy")
	t.Setenv("DOCTOR_KEY_MOVED", "moved")
	providers := []config.ProviderConfig{
		{ID: "good", Enabled: true, BaseURL: srv.URL, APIKeyEnv: "DOCTOR_KEY_GOOD"},
		{ID: "bad", Enabled: true, BaseURL: srv.URL, APIKeyEnv: "DOCTOR_KEY_BAD"},
		{ID: "busy", Enabled: true, BaseURL: srv.URL, APIKeyEnv: "DOCTOR_KEY_BUSY"},
		{ID: "unset", Enabled: true, BaseURL: srv.URL, APIKeyEnv: "DOCTOR_KEY_UNSET_XYZ"},
		{ID: "off", Enabled: false, BaseURL: srv.URL, APIKeyEnv: "DOCTOR_KEY_GOOD"},
		{ID: "moved", Enabled: true, BaseURL: srv.URL, APIKeyEnv: "DOCTOR_KEY_MOVED"},
		{ID: "local", Enabled: true, BaseURL: srv.URL},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := map[string]Result{}
	for _, r := range Check(ctx, srv.Client(), providers) {
		got[r.Provider] = r
	}

	want := map[string]string{
		"good": "ok", "bad": "rejected", "busy": "rate_limited",
		"unset": "no_key", "moved": "redirect", "local": "http_418",
	}
	for id, status := range want {
		if got[id].Status != status {
			t.Errorf("%s: status %q, want %q", id, got[id].Status, status)
		}
	}
	if _, ok := got["off"]; ok {
		t.Error("disabled provider was checked")
	}
	if got["busy"].Detail != "retry after 30s" {
		t.Errorf("busy detail = %q", got["busy"].Detail)
	}
	if got["good"].Key != "DOCTOR_KEY_GOOD" {
		t.Errorf("key column should be the variable name, got %q", got["good"].Key)
	}
}
