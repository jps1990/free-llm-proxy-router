package selector

import (
	"encoding/json"
	"testing"
)

const metricsYAML = `
agents:
  default: {}
metrics:
  requests_total:
    type: counter
    help: Requests.
    labels: {agent: Agent, status: Status}
  latency_seconds:
    type: histogram
    unit: seconds
    help: Latency.
    selectors: ["LatencyMs / 1000.0"]
    buckets: [0.5, 1]
  provider_up:
    type: stateset
    states: {up: "!CooldownActive", cooling: CooldownActive}
    labels: {provider: Provider}
  success_ratio:
    type: gauge
    unit: ratio
    chart: bar
    selectors: [SuccessRate]
    labels: {provider: Provider}
`

func recordFixture(e *Engine) {
	e.Record(&Env{Agent: "default", Status: 200, LatencyMs: 500})
	e.Record(&Env{Agent: "default", Status: 200, LatencyMs: 1000})
	e.Record(&Env{Agent: "x", Status: 500, LatencyMs: 2000})
}

func TestQuantileInterpolates(t *testing.T) {
	m := &metric{buckets: []float64{1, 2}}
	sr := seriesSnap{counts: []uint64{0, 10, 0}, n: 10}
	if got := quantile(m, sr, 0.5); got != 1.5 {
		t.Errorf("median = %v, want 1.5", got)
	}
}

func TestChartValidation(t *testing.T) {
	msg := compileErr(t, "agents: {default: {}}\nmetrics:\n  m: {type: counter, chart: pie}\n")
	if msg == "" {
		t.Error("expected an error for an unknown chart hint")
	}
}

func TestCardinalityGuard(t *testing.T) {
	cfg, err := ParseConfig([]byte(`
agents: {default: {}}
metrics:
  by_provider_total:
    type: counter
    labels: {provider: Provider}
`))
	if err != nil {
		t.Fatal(err)
	}
	e, err := Compile(cfg, WithCardinalityLimit(2))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a", "b", "c", "a", "d"} {
		e.Record(&Env{Provider: p})
	}
	if got := e.DroppedSeries(); got != 2 {
		t.Errorf("dropped = %d, want 2 (c and d)", got)
	}
	if got := e.Stats(nil).DroppedSeries; got != 2 {
		t.Errorf("Stats dropped_series = %d, want 2", got)
	}
	rows := seriesOf(e, "by_provider_total")
	if len(rows) != 2 {
		t.Errorf("guard kept %d series, want 2 (a, b): %v", len(rows), rows)
	}
}

// statsMetrics returns the /stats document of e, keyed by metric name.
func statsMetrics(e *Engine) map[string]StatsMetric {
	out := map[string]StatsMetric{}
	for _, m := range e.Stats(e.ProviderEnvs([]string{"groq"})).Metrics {
		out[m.Name] = m
	}
	return out
}

func seriesOf(e *Engine, name string) []StatsSeries {
	return statsMetrics(e)[name].Series
}

func TestFalseSelectorSkipsRecord(t *testing.T) {
	e := mustCompile(t, `
agents: {default: {}}
metrics:
  errors_total:
    type: counter
    selectors: ["Status >= 500"]
`)
	e.Record(&Env{Status: 200})
	e.Record(&Env{Status: 503})
	rows := seriesOf(e, "errors_total")
	if len(rows) != 1 || rows[0].Value == nil || *rows[0].Value != 1 {
		t.Errorf("only the 503 should count: %v", rows)
	}
}

func TestReloadKeepsSeriesOfUnchangedMetrics(t *testing.T) {
	e := mustCompile(t, metricsYAML)
	recordFixture(e)
	cfg, _ := ParseConfig([]byte(metricsYAML))
	if err := e.Reload(cfg); err != nil {
		t.Fatal(err)
	}
	rows := seriesOf(e, "requests_total")
	if len(rows) != 2 || rows[0].Value == nil || *rows[0].Value != 2 {
		t.Errorf("series lost on reload: %v", rows)
	}
}

func TestStatsJSONHasChartHints(t *testing.T) {
	e := mustCompile(t, metricsYAML)
	recordFixture(e)
	raw, err := json.Marshal(e.Stats(e.ProviderEnvs([]string{"groq"})))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Metrics []struct {
			Name  string `json:"name"`
			Chart string `json:"chart"`
		} `json:"metrics"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"latency_seconds": "band", "provider_up": "heatmap", "requests_total": "line", "success_ratio": "bar"}
	if len(doc.Metrics) != len(want) {
		t.Fatalf("metrics = %+v", doc.Metrics)
	}
	for _, m := range doc.Metrics {
		if want[m.Name] != m.Chart {
			t.Errorf("%s chart = %q, want %q", m.Name, m.Chart, want[m.Name])
		}
	}
}

func TestDefaultMetricsCompile(t *testing.T) {
	e := MustDefaultEngine()
	e.Record(&Env{Agent: "default", Provider: "groq", ModelID: "m", Status: 200, LatencyMs: 300, Attempts: 1})
	metrics := statsMetrics(e)
	for _, name := range []string{"requests_total", "request_duration_seconds", "model_request_duration_seconds",
		"request_attempts", "fallbacks_total", "request_errors_total", "provider_success_ratio", "provider_cooldown"} {
		if _, ok := metrics[name]; !ok {
			t.Errorf("default metrics lack %q", name)
		}
	}
}
