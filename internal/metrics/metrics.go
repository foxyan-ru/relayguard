// Package metrics is a tiny dependency-free Prometheus text-format registry.
// If you later want the official client library, only this package changes.
package metrics

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

var buckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10}

type hist struct {
	counts []float64
	sum    float64
	n      float64
}

type Registry struct {
	mu       sync.Mutex
	counters map[string]map[string]float64 // name -> labels -> value
	gauges   map[string]map[string]float64
	hists    map[string]map[string]*hist
	help     map[string]string
}

func New() *Registry {
	return &Registry{counters: map[string]map[string]float64{}, gauges: map[string]map[string]float64{},
		hists: map[string]map[string]*hist{}, help: map[string]string{}}
}

// L builds a label string: L("provider","a","outcome","ok") -> provider="a",outcome="ok"
func L(kv ...string) string {
	parts := make([]string, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		parts = append(parts, fmt.Sprintf(`%s=%q`, kv[i], kv[i+1]))
	}
	return strings.Join(parts, ",")
}

func (r *Registry) Describe(name, help string) {
	r.mu.Lock()
	r.help[name] = help
	r.mu.Unlock()
}

func (r *Registry) Add(name, labels string, v float64) {
	r.mu.Lock()
	if r.counters[name] == nil {
		r.counters[name] = map[string]float64{}
	}
	r.counters[name][labels] += v
	r.mu.Unlock()
}

func (r *Registry) Inc(name, labels string) { r.Add(name, labels, 1) }

func (r *Registry) Set(name, labels string, v float64) {
	r.mu.Lock()
	if r.gauges[name] == nil {
		r.gauges[name] = map[string]float64{}
	}
	r.gauges[name][labels] = v
	r.mu.Unlock()
}

func (r *Registry) Observe(name, labels string, seconds float64) {
	r.mu.Lock()
	if r.hists[name] == nil {
		r.hists[name] = map[string]*hist{}
	}
	h := r.hists[name][labels]
	if h == nil {
		h = &hist{counts: make([]float64, len(buckets))}
		r.hists[name][labels] = h
	}
	for i, b := range buckets {
		if seconds <= b {
			h.counts[i]++
		}
	}
	h.sum += seconds
	h.n++
	r.mu.Unlock()
}

func wrap(name, labels string) string {
	if labels == "" {
		return name
	}
	return name + "{" + labels + "}"
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// Render writes the Prometheus exposition format.
func (r *Registry) Render(w io.Writer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	head := func(name, typ string) {
		if h, ok := r.help[name]; ok {
			fmt.Fprintf(w, "# HELP %s %s\n", name, h)
		}
		fmt.Fprintf(w, "# TYPE %s %s\n", name, typ)
	}
	for _, name := range sortedKeys(r.counters) {
		head(name, "counter")
		for _, l := range sortedKeys(r.counters[name]) {
			fmt.Fprintf(w, "%s %g\n", wrap(name, l), r.counters[name][l])
		}
	}
	for _, name := range sortedKeys(r.gauges) {
		head(name, "gauge")
		for _, l := range sortedKeys(r.gauges[name]) {
			fmt.Fprintf(w, "%s %g\n", wrap(name, l), r.gauges[name][l])
		}
	}
	for _, name := range sortedKeys(r.hists) {
		head(name, "histogram")
		for _, l := range sortedKeys(r.hists[name]) {
			h := r.hists[name][l]
			sep := ""
			if l != "" {
				sep = ","
			}
			for i, b := range buckets {
				fmt.Fprintf(w, "%s_bucket{%s%sle=\"%g\"} %g\n", name, l, sep, b, h.counts[i])
			}
			fmt.Fprintf(w, "%s_bucket{%s%sle=\"+Inf\"} %g\n", name, l, sep, h.n)
			fmt.Fprintf(w, "%s %g\n", wrap(name+"_sum", l), h.sum)
			fmt.Fprintf(w, "%s %g\n", wrap(name+"_count", l), h.n)
		}
	}
}
