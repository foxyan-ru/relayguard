package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Mock is a free, offline provider whose behaviour can be changed while the
// gateway is running. It is what makes every demo reproducible without API keys.
//
// Modes: ok, slow, rate_limit, error500, timeout, malformed, expensive, low_quality
type Mock struct {
	name      string
	baseDelay time.Duration
	mu        sync.RWMutex
	mode      string
	delay     time.Duration
}

var validModes = map[string]bool{"ok": true, "slow": true, "rate_limit": true, "error500": true,
	"timeout": true, "malformed": true, "expensive": true, "low_quality": true}

func NewMock(name string, baseDelay time.Duration) *Mock {
	return &Mock{name: name, baseDelay: baseDelay, mode: "ok"}
}

func (m *Mock) Name() string { return m.name }

func (m *Mock) SetMode(mode string, delay time.Duration) error {
	if !validModes[mode] {
		return fmt.Errorf("unknown mode %q", mode)
	}
	m.mu.Lock()
	m.mode, m.delay = mode, delay
	m.mu.Unlock()
	return nil
}

func (m *Mock) Mode() (string, time.Duration) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.mode, m.delay
}

func (m *Mock) wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return &Error{Provider: m.name, Kind: KindTransient, Err: ctx.Err()}
	}
}

func (m *Mock) Complete(ctx context.Context, req Request) (*Response, error) {
	mode, delay := m.Mode()
	if err := m.wait(ctx, m.baseDelay); err != nil {
		return nil, err
	}
	switch mode {
	case "slow":
		if delay <= 0 {
			delay = 2 * time.Second
		}
		if err := m.wait(ctx, delay); err != nil {
			return nil, err
		}
	case "rate_limit":
		return nil, StatusError(m.name, 429, "mock: rate limited")
	case "error500":
		return nil, StatusError(m.name, 500, "mock: internal error")
	case "timeout":
		<-ctx.Done()
		return nil, &Error{Provider: m.name, Kind: KindTransient, Err: ctx.Err()}
	case "malformed":
		return nil, &Error{Provider: m.name, Status: 200, Kind: KindTransient, Err: fmt.Errorf("malformed response: unexpected EOF")}
	}

	in := PromptTokens(req.Messages)
	last := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			last = req.Messages[i].Content
			break
		}
	}
	content := fmt.Sprintf("[%s] Summary: %s", m.name, firstWords(last, 40))
	if mode == "low_quality" {
		content = "I don't know."
	}
	out := EstimateTokens(content)
	if mode == "expensive" {
		out *= 10
	}
	return &Response{Content: content, Model: m.name, InputTokens: in, OutputTokens: out}, nil
}

func firstWords(s string, n int) string {
	w := strings.Fields(s)
	if len(w) > n {
		w = w[:n]
	}
	return strings.Join(w, " ")
}
