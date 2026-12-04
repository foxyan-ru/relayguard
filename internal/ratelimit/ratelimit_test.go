package ratelimit

import (
	"testing"
	"time"
)

func TestBucket(t *testing.T) {
	now := time.Unix(0, 0)
	l := New()
	l.now = func() time.Time { return now }
	for i := 0; i < 2; i++ {
		if !l.Allow("t", 1, 2) {
			t.Fatal("burst should pass")
		}
	}
	if l.Allow("t", 1, 2) {
		t.Fatal("bucket empty")
	}
	now = now.Add(time.Second)
	if !l.Allow("t", 1, 2) {
		t.Fatal("refilled one token")
	}
}
