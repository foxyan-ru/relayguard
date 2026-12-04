// Package health keeps a rolling window of recent provider calls so the router
// can pick the provider with the lowest observed p95 latency.
package health

import (
	"sort"
	"sync"
	"time"
)

type sample struct {
	d  time.Duration
	ok bool
}

type Tracker struct {
	mu   sync.Mutex
	buf  []sample
	next int
	full bool
}

func NewTracker(window int) *Tracker {
	if window < 10 {
		window = 10
	}
	return &Tracker{buf: make([]sample, window)}
}

func (t *Tracker) Record(d time.Duration, ok bool) {
	t.mu.Lock()
	t.buf[t.next] = sample{d, ok}
	t.next = (t.next + 1) % len(t.buf)
	if t.next == 0 {
		t.full = true
	}
	t.mu.Unlock()
}

func (t *Tracker) snapshot() []sample {
	n := t.next
	if t.full {
		n = len(t.buf)
	}
	out := make([]sample, n)
	copy(out, t.buf[:n])
	return out
}

// P95 returns the 95th percentile latency of the window (0 when there is no data).
func (t *Tracker) P95() time.Duration {
	s := t.snapshot()
	if len(s) == 0 {
		return 0
	}
	ds := make([]time.Duration, len(s))
	for i, x := range s {
		ds[i] = x.d
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	idx := int(float64(len(ds))*0.95+0.999999) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(ds) {
		idx = len(ds) - 1
	}
	return ds[idx]
}

// ErrorRate returns the fraction of failed calls in the window.
func (t *Tracker) ErrorRate() float64 {
	s := t.snapshot()
	if len(s) == 0 {
		return 0
	}
	bad := 0
	for _, x := range s {
		if !x.ok {
			bad++
		}
	}
	return float64(bad) / float64(len(s))
}

func (t *Tracker) Samples() int { return len(t.snapshot()) }
