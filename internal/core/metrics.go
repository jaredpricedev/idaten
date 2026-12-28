package core

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
)

// Metrics is a small Prometheus text exporter: counters, gauges and histograms, with no dependencies.
type Metrics struct {
	mu      sync.Mutex
	c, g    map[string]map[string]float64
	h       map[string]map[string]*hist
	collect []func(set func(name string, v float64, labels ...string))
}
type hist struct {
	b   [len(bounds)]uint64
	n   uint64
	sum float64
}

var bounds = [...]float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}

func newMetrics() *Metrics {
	return &Metrics{c: map[string]map[string]float64{}, g: map[string]map[string]float64{}, h: map[string]map[string]*hist{}}
}
func lbl(kv []string) string {
	p := make([]string, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		p = append(p, fmt.Sprintf("%s=%q", kv[i], kv[i+1]))
	}
	return strings.Join(p, ",")
}
func bump(m map[string]map[string]float64, n, l string, v float64, set bool) {
	if m[n] == nil {
		m[n] = map[string]float64{}
	}
	if set {
		m[n][l] = v
	} else {
		m[n][l] += v
	}
}
func (m *Metrics) Inc(name string, labels ...string) { m.Add(name, 1, labels...) }
func (m *Metrics) Add(name string, v float64, labels ...string) {
	m.mu.Lock()
	bump(m.c, name, lbl(labels), v, false)
	m.mu.Unlock()
}
func (m *Metrics) Set(name string, v float64, labels ...string) {
	m.mu.Lock()
	bump(m.g, name, lbl(labels), v, true)
	m.mu.Unlock()
}
func (m *Metrics) Observe(name string, v float64, labels ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.h[name] == nil {
		m.h[name] = map[string]*hist{}
	}
	l := lbl(labels)
	h := m.h[name][l]
	if h == nil {
		h = &hist{}
		m.h[name][l] = h
	}
	h.n++
	h.sum += v
	for i, b := range bounds {
		if v <= b {
			h.b[i]++
		}
	}
}

// Collect registers a function run at scrape time for gauges.
func (m *Metrics) Collect(f func(set func(name string, v float64, labels ...string))) {
	m.collect = append(m.collect, f)
}
func (m *Metrics) Write(w io.Writer) {
	for _, f := range m.collect {
		f(m.Set)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	simple := func(kind string, src map[string]map[string]float64) {
		for _, n := range keys(src) {
			fmt.Fprintf(w, "# TYPE %s %s\n", n, kind)
			for _, l := range keys(src[n]) {
				if l == "" {
					fmt.Fprintf(w, "%s %g\n", n, src[n][l])
				} else {
					fmt.Fprintf(w, "%s{%s} %g\n", n, l, src[n][l])
				}
			}
		}
	}
	simple("counter", m.c)
	simple("gauge", m.g)
	for _, n := range keys(m.h) {
		fmt.Fprintf(w, "# TYPE %s histogram\n", n)
		for _, l := range keys(m.h[n]) {
			h := m.h[n][l]
			sep := ""
			if l != "" {
				sep = ","
			}
			for i, b := range bounds {
				fmt.Fprintf(w, "%s_bucket{%s%sle=\"%g\"} %d\n", n, l, sep, b, h.b[i])
			}
			fmt.Fprintf(w, "%s_bucket{%s%sle=\"+Inf\"} %d\n%s_sum{%s} %g\n%s_count{%s} %d\n", n, l, sep, h.n, n, l, h.sum, n, l, h.n)
		}
	}
}
func keys[V any](m map[string]V) []string {
	k := make([]string, 0, len(m))
	for s := range m {
		k = append(k, s)
	}
	sort.Strings(k)
	return k
}
