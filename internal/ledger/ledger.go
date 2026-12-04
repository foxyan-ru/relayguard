// Package ledger records one row per gateway request: who, where it went, what
// it cost, how long it took and what happened. It is the audit trail.
package ledger

import (
	"encoding/json"
	"io"
	"sync"
	"time"
)

type Attempt struct {
	Provider  string `json:"provider"`
	Outcome   string `json:"outcome"` // ok | transient_error | permanent_error | circuit_open | timeout
	LatencyMs int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

type Entry struct {
	Time              time.Time `json:"time"`
	RequestID         string    `json:"request_id"`
	Tenant            string    `json:"tenant"`
	Category          string    `json:"category"`
	Provider          string    `json:"provider"`
	Model             string    `json:"model"`
	InputTokens       int       `json:"input_tokens"`
	OutputTokens      int       `json:"output_tokens"`
	CostUSD           float64   `json:"cost_usd"` // ESTIMATE from configured prices
	ProviderLatencyMs int64     `json:"provider_latency_ms"`
	TotalLatencyMs    int64     `json:"total_latency_ms"`
	Retries           int       `json:"retries"`
	FallbackUsed      bool      `json:"fallback_used"`
	Outcome           string    `json:"outcome"`
	Attempts          []Attempt `json:"attempts"`
	PromptPreview     string    `json:"prompt_preview,omitempty"` // redacted; empty when content logging is off
}

type Store interface {
	Add(Entry)
	Recent(n int) []Entry
}

// Memory is a fixed-size in-process ring buffer.
type Memory struct {
	mu   sync.Mutex
	buf  []Entry
	next int
	full bool
}

func NewMemory(size int) *Memory {
	if size < 1 {
		size = 1000
	}
	return &Memory{buf: make([]Entry, size)}
}

func (m *Memory) Add(e Entry) {
	m.mu.Lock()
	m.buf[m.next] = e
	m.next = (m.next + 1) % len(m.buf)
	if m.next == 0 {
		m.full = true
	}
	m.mu.Unlock()
}

// Recent returns up to n entries, newest first.
func (m *Memory) Recent(n int) []Entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	total := m.next
	if m.full {
		total = len(m.buf)
	}
	if n <= 0 || n > total {
		n = total
	}
	out := make([]Entry, 0, n)
	for i := 0; i < n; i++ {
		idx := (m.next - 1 - i + len(m.buf)) % len(m.buf)
		out = append(out, m.buf[idx])
	}
	return out
}

// JSONL appends each entry as one JSON line (easy to load into Postgres later).
type JSONL struct {
	mu  sync.Mutex
	enc *json.Encoder
}

func NewJSONL(w io.Writer) *JSONL { return &JSONL{enc: json.NewEncoder(w)} }

func (j *JSONL) Add(e Entry) {
	j.mu.Lock()
	_ = j.enc.Encode(e)
	j.mu.Unlock()
}
func (j *JSONL) Recent(int) []Entry { return nil }

// Multi fans out writes to several stores; reads come from the first.
type Multi []Store

func (m Multi) Add(e Entry) {
	for _, s := range m {
		s.Add(e)
	}
}
func (m Multi) Recent(n int) []Entry {
	if len(m) == 0 {
		return nil
	}
	return m[0].Recent(n)
}
