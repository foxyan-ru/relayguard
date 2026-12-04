// Package ratelimit is a per-key token bucket (used per tenant).
package ratelimit

import (
	"sync"
	"time"
)

type bucket struct {
	tokens float64
	last   time.Time
}

type Limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	now     func() time.Time
}

func New() *Limiter { return &Limiter{buckets: map[string]*bucket{}, now: time.Now} }

// Allow consumes one token for key. rps is the refill rate, burst the bucket size.
// rps <= 0 means unlimited.
func (l *Limiter) Allow(key string, rps float64, burst int) bool {
	if rps <= 0 {
		return true
	}
	if burst < 1 {
		burst = 1
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: float64(burst), last: now}
		l.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * rps
	if b.tokens > float64(burst) {
		b.tokens = float64(burst)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
