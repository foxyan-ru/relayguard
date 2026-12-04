package breaker

import (
	"testing"
	"time"
)

func TestLifecycle(t *testing.T) {
	now := time.Unix(0, 0)
	b := New(2, 10*time.Second)
	b.now = func() time.Time { return now }

	b.Failure()
	if !b.Allow() {
		t.Fatal("still closed after 1 failure")
	}
	b.Failure()
	if b.State() != Open || b.Allow() {
		t.Fatal("should be open")
	}
	now = now.Add(11 * time.Second)
	if !b.Allow() || b.State() != HalfOpen {
		t.Fatal("first call after cooldown is the probe")
	}
	if b.Allow() {
		t.Fatal("only one probe at a time")
	}
	b.Failure()
	if b.State() != Open {
		t.Fatal("failed probe reopens")
	}
	now = now.Add(11 * time.Second)
	b.Allow()
	b.Success()
	if b.State() != Closed {
		t.Fatal("successful probe closes")
	}
}
