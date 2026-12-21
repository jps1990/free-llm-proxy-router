package proxy

import (
	"net/http"
	"testing"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/metrics"
)

func TestObserveUpstreamCountsByProviderOutcomeAndStatus(t *testing.T) {
	before := metrics.Default.Value("router_upstream_calls_total",
		"provider", "testprov", "outcome", "model_fail", "status", "429")

	observeUpstream("testprov", attemptResult{
		outcome: outModelFail,
		resp:    &Response{StatusCode: http.StatusTooManyRequests},
	})

	after := metrics.Default.Value("router_upstream_calls_total",
		"provider", "testprov", "outcome", "model_fail", "status", "429")
	if after != before+1 {
		t.Fatalf("counter went %d -> %d, want +1", before, after)
	}
	if got := metrics.Default.Value("router_upstream_calls_total",
		"provider", "testprov", "outcome", "model_fail", "status", "none"); got != 0 {
		t.Fatalf("unexpected series without status: %d", got)
	}
}
