package proxy

import (
	"testing"

	"github.com/kaiser-data/free-llm-proxy-router/pkg/strategy"
)

func TestCapCandidates(t *testing.T) {
	ranked := []strategy.RankedEntry{{ModelID: "a"}, {ModelID: "b"}, {ModelID: "c"}}
	for _, tc := range []struct {
		n    int
		want int
	}{{0, 3}, {-1, 3}, {2, 2}, {3, 3}, {10, 3}} {
		if got := len(capCandidates(ranked, tc.n)); got != tc.want {
			t.Errorf("capCandidates(n=%d) len = %d, want %d", tc.n, got, tc.want)
		}
	}
	if got := capCandidates(ranked, 2); got[0].ModelID != "a" || got[1].ModelID != "b" {
		t.Errorf("cap did not keep the top of the ranking: %+v", got)
	}
}
