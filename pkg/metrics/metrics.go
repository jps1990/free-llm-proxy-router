// Package metrics keeps process-wide counters for the router and renders them
// in the Prometheus text exposition format. It has no dependencies and no
// labels beyond the ones the router records itself, so no key or prompt
// content can end up in a metric.
package metrics

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// Registry is a set of labelled counters, safe for concurrent use.
type Registry struct {
	mu       sync.Mutex
	counters map[string]map[string]uint64 // metric name -> label string -> value
	help     map[string]string
}

// Default is the registry the router records into and serves at /metrics.
var Default = New()

// New returns an empty registry.
func New() *Registry {
	return &Registry{counters: map[string]map[string]uint64{}, help: map[string]string{}}
}

// Describe sets the HELP text of a metric.
func (r *Registry) Describe(name, help string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.help[name] = help
}

// Inc adds one to the counter name with the given labels (name/value pairs).
// Odd-length label lists are ignored rather than panicking in the request path.
func (r *Registry) Inc(name string, labels ...string) {
	if len(labels)%2 != 0 {
		return
	}
	key := renderLabels(labels)
	r.mu.Lock()
	defer r.mu.Unlock()
	series := r.counters[name]
	if series == nil {
		series = map[string]uint64{}
		r.counters[name] = series
	}
	series[key]++
}

// Value returns the current value of one series; used by tests.
func (r *Registry) Value(name string, labels ...string) uint64 {
	if len(labels)%2 != 0 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counters[name][renderLabels(labels)]
}

// WriteTo writes every counter in the Prometheus text format, sorted so the
// output is stable between scrapes.
func (r *Registry) WriteTo(w io.Writer) (int64, error) {
	r.mu.Lock()
	names := make([]string, 0, len(r.counters))
	for name := range r.counters {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		if h := r.help[name]; h != "" {
			fmt.Fprintf(&b, "# HELP %s %s\n", name, h)
		}
		fmt.Fprintf(&b, "# TYPE %s counter\n", name)
		series := r.counters[name]
		keys := make([]string, 0, len(series))
		for k := range series {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s%s %d\n", name, k, series[k])
		}
	}
	r.mu.Unlock()
	n, err := io.WriteString(w, b.String())
	return int64(n), err
}

func renderLabels(pairs []string) string {
	if len(pairs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i < len(pairs); i += 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(pairs[i])
		b.WriteString(`="`)
		b.WriteString(escape(pairs[i+1]))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

var escaper = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)

func escape(v string) string { return escaper.Replace(v) }
