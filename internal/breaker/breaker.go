// Package breaker implements a small circuit breaker.
//
//	Closed    -> normal; consecutive failures are counted
//	Open      -> provider is skipped until the cooldown passes
//	HalfOpen  -> exactly one probe request is let through to test recovery
package breaker

import (
	"sync"
	"time"
)

type State int

const (
	Closed State = iota
	Open
	HalfOpen
)

func (s State) String() string {
	switch s {
	case Open:
		return "open"
	case HalfOpen:
		return "half_open"
	}
	return "closed"
}

type Breaker struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	failures  int
	state     State
	openedAt  time.Time
	probing   bool
	now       func() time.Time
}

func New(threshold int, cooldown time.Duration) *Breaker {
	if threshold < 1 {
		threshold = 1
	}
	return &Breaker{threshold: threshold, cooldown: cooldown, now: time.Now}
}

// Allow reports whether a request may be sent to the provider right now.
func (b *Breaker) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch b.state {
	case Closed:
		return true
	case Open:
		if b.now().Sub(b.openedAt) >= b.cooldown {
			b.state, b.probing = HalfOpen, true
			return true
		}
		return false
	default: // HalfOpen: only the single probe is allowed
		return false
	}
}

func (b *Breaker) Success() {
	b.mu.Lock()
	b.state, b.failures, b.probing = Closed, 0, false
	b.mu.Unlock()
}

func (b *Breaker) Failure() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == HalfOpen {
		b.state, b.openedAt, b.probing = Open, b.now(), false
		return
	}
	b.failures++
	if b.failures >= b.threshold {
		b.state, b.openedAt = Open, b.now()
	}
}

func (b *Breaker) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}
