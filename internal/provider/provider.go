// Package provider defines the contract every upstream model provider must satisfy.
// The gateway only ever talks to the Provider interface, so adding a new provider
// means writing one adapter file and nothing else.
package provider

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request is the provider-neutral view of a chat request.
type Request struct {
	Model          string
	Messages       []Message
	MaxTokens      int
	HasTools       bool   // request can trigger side effects (tool/function calls)
	IdempotencyKey string // set by the caller when repeating the request is known to be safe
}

type Response struct {
	Content      string
	Model        string
	InputTokens  int
	OutputTokens int
}

type Kind int

const (
	// KindTransient errors may succeed if tried again or elsewhere (429, 5xx, timeouts).
	KindTransient Kind = iota
	// KindPermanent errors will fail the same way again (400, 401, 404...).
	KindPermanent
)

// Error is the only error type adapters return. The router makes its retry and
// fallback decisions purely from these fields.
type Error struct {
	Provider string
	Status   int
	Kind     Kind
	// NotProcessed is true when we are confident the provider never started work
	// (429 rejection, connection refused). Only then is repeating a request that
	// carries tools guaranteed not to duplicate a side effect.
	NotProcessed bool
	Err          error
}

func (e *Error) Error() string {
	return fmt.Sprintf("provider %s: status=%d: %v", e.Provider, e.Status, e.Err)
}
func (e *Error) Unwrap() error   { return e.Err }
func (e *Error) Transient() bool { return e.Kind == KindTransient }

// StatusError converts an HTTP status into a classified *Error.
func StatusError(name string, status int, body string) *Error {
	if len(body) > 200 {
		body = body[:200]
	}
	e := &Error{Provider: name, Status: status, Err: fmt.Errorf("http %d: %s", status, strings.TrimSpace(body))}
	switch {
	case status == 429:
		e.Kind, e.NotProcessed = KindTransient, true
	case status == 408 || status >= 500:
		e.Kind = KindTransient
	default:
		e.Kind = KindPermanent
	}
	return e
}

// Provider is implemented by every adapter (OpenAI, Anthropic, mock...).
type Provider interface {
	Name() string
	Complete(ctx context.Context, req Request) (*Response, error)
}

// Controllable providers (the mock) can be told to misbehave at runtime.
type Controllable interface {
	SetMode(mode string, delay time.Duration) error
	Mode() (string, time.Duration)
}

// EstimateTokens is a deliberately crude 4-chars-per-token estimate used for
// budget checks before a call. Real usage numbers come back from the provider.
func EstimateTokens(s string) int {
	n := (len(s) + 3) / 4
	if n < 1 {
		n = 1
	}
	return n
}

func PromptTokens(msgs []Message) int {
	total := 0
	for _, m := range msgs {
		total += EstimateTokens(m.Content)
	}
	return total
}

func PromptText(msgs []Message) string {
	parts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		parts = append(parts, m.Content)
	}
	return strings.Join(parts, "\n")
}
