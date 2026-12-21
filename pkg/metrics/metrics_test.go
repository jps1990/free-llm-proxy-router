package metrics

import (
	"strings"
	"testing"
)

func TestCountersAndExposition(t *testing.T) {
	r := New()
	r.Describe("router_upstream_calls_total", "Upstream calls by provider and outcome.")
	r.Inc("router_upstream_calls_total", "provider", "groq", "outcome", "success")
	r.Inc("router_upstream_calls_total", "provider", "groq", "outcome", "success")
	r.Inc("router_upstream_calls_total", "provider", `we"ird\`, "outcome", "fail")

	if got := r.Value("router_upstream_calls_total", "provider", "groq", "outcome", "success"); got != 2 {
		t.Fatalf("value = %d, want 2", got)
	}
	var b strings.Builder
	if _, err := r.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"# HELP router_upstream_calls_total Upstream calls by provider and outcome.",
		"# TYPE router_upstream_calls_total counter",
		`router_upstream_calls_total{provider="groq",outcome="success"} 2`,
		`router_upstream_calls_total{provider="we\"ird\\",outcome="fail"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestOddLabelsAreIgnored(t *testing.T) {
	r := New()
	r.Inc("x", "only-a-name")
	if r.Value("x", "only-a-name") != 0 {
		t.Fatal("odd label list was recorded")
	}
}
