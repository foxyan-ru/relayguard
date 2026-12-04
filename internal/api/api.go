// Package api is the HTTP surface: an OpenAI-compatible chat endpoint plus
// admin, metrics and health endpoints.
package api

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"relayguard/internal/config"
	"relayguard/internal/ledger"
	"relayguard/internal/metrics"
	"relayguard/internal/provider"
	"relayguard/internal/ratelimit"
	"relayguard/internal/redact"
	"relayguard/internal/router"
)

type Server struct {
	cfg     *config.Config
	router  *router.Router
	ledger  ledger.Store
	metrics *metrics.Registry
	limiter *ratelimit.Limiter
	provs   map[string]provider.Provider
	log     *slog.Logger
}

func New(cfg *config.Config, r *router.Router, l ledger.Store, m *metrics.Registry,
	provs map[string]provider.Provider, log *slog.Logger) http.Handler {
	s := &Server{cfg: cfg, router: r, ledger: l, metrics: m, limiter: ratelimit.New(), provs: provs, log: log}
	m.Describe("relayguard_provider_requests_total", "Provider calls by outcome (includes retries).")
	m.Describe("relayguard_provider_latency_seconds", "Provider call latency.")
	m.Describe("relayguard_cost_usd_total", "Estimated spend from configured prices.")
	m.Describe("relayguard_tokens_total", "Tokens reported by providers.")
	m.Describe("relayguard_fallbacks_total", "Requests served by a non-primary provider.")
	m.Describe("relayguard_retries_total", "Retries against the same provider.")
	m.Describe("relayguard_breaker_state", "Circuit breaker state: 0 closed, 1 open, 2 half-open.")
	m.Describe("relayguard_unsafe_retry_blocked_total", "Retries refused because the request had tools.")
	m.Describe("relayguard_requests_total", "Gateway requests by category and result.")
	m.Describe("relayguard_request_latency_seconds", "End-to-end gateway latency.")

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", s.chat)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		m.Render(w)
	})
	mux.HandleFunc("GET /admin/providers", s.admin(s.adminProviders))
	mux.HandleFunc("POST /admin/providers/{name}/mode", s.admin(s.adminMode))
	mux.HandleFunc("GET /admin/ledger", s.admin(s.adminLedger))
	return mux
}

// ---- OpenAI-compatible request/response shapes ----

type chatRequest struct {
	Model      string             `json:"model"`
	Messages   []provider.Message `json:"messages"`
	MaxTokens  int                `json:"max_tokens"`
	Tools      json.RawMessage    `json:"tools"`
	Functions  json.RawMessage    `json:"functions"`
	ToolChoice json.RawMessage    `json:"tool_choice"`
}

func present(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null" && s != "[]" && s != "{}"
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "req_" + hex.EncodeToString(b)
}

func (s *Server) writeErr(w http.ResponseWriter, status int, typ, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": typ, "code": typ}})
}

func (s *Server) authenticate(r *http.Request) (*config.Tenant, bool) {
	if len(s.cfg.Tenants) == 0 {
		return &config.Tenant{Name: "anonymous"}, true // dev mode: no tenants configured
	}
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	for i := range s.cfg.Tenants {
		t := &s.cfg.Tenants[i]
		if t.APIKey != "" && subtle.ConstantTimeCompare([]byte(key), []byte(t.APIKey)) == 1 {
			return t, true
		}
	}
	return nil, false
}

// classify decides which route policy applies. An explicit header wins;
// otherwise requests containing personal data go to the "sensitive" route.
func (s *Server) classify(r *http.Request, prompt string) string {
	if t := r.Header.Get("X-RelayGuard-Task"); t != "" {
		if _, ok := s.cfg.Routes[t]; ok {
			return t
		}
	}
	if _, ok := s.cfg.Routes["sensitive"]; ok && redact.HasPII(prompt) {
		return "sensitive"
	}
	return "default"
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	reqID := r.Header.Get("X-Request-ID")
	if reqID == "" {
		reqID = newID()
	}
	w.Header().Set("X-Request-ID", reqID)

	tenant, ok := s.authenticate(r)
	if !ok {
		s.writeErr(w, http.StatusUnauthorized, "invalid_api_key", "missing or invalid API key")
		return
	}
	if !s.limiter.Allow(tenant.Name, tenant.RPS, tenant.Burst) {
		s.metrics.Inc("relayguard_requests_total", metrics.L("category", "-", "result", "rate_limited"))
		w.Header().Set("Retry-After", "1")
		s.writeErr(w, http.StatusTooManyRequests, "rate_limited", "tenant rate limit exceeded")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		s.writeErr(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body exceeds 1 MiB")
		return
	}
	var cr chatRequest
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&cr); err != nil || len(cr.Messages) == 0 {
		s.writeErr(w, http.StatusBadRequest, "invalid_request", "body must be JSON with a non-empty messages array")
		return
	}

	prompt := provider.PromptText(cr.Messages)
	category := s.classify(r, prompt)
	pin := ""
	if _, isProvider := s.provs[cr.Model]; isProvider {
		pin = cr.Model // model names a provider: pin to it (no fallback)
	}
	hasTools := present(cr.Tools) || present(cr.Functions) || present(cr.ToolChoice)

	res, rerr := s.router.Do(r.Context(), router.Request{
		Request: provider.Request{Model: cr.Model, Messages: cr.Messages, MaxTokens: cr.MaxTokens,
			HasTools: hasTools, IdempotencyKey: r.Header.Get("Idempotency-Key")},
		Category: category, Pin: pin,
	})

	total := time.Since(start)
	entry := ledger.Entry{Time: start.UTC(), RequestID: reqID, Tenant: tenant.Name, Category: category,
		Provider: res.Provider, TotalLatencyMs: total.Milliseconds(), ProviderLatencyMs: res.ProviderLatencyMs,
		Retries: res.Retries, FallbackUsed: res.FallbackUsed, Attempts: res.Attempts, CostUSD: res.CostUSD, Outcome: "ok"}
	if route, ok := s.cfg.Routes[category]; ok && route.LogContent {
		p := redact.Redact(prompt)
		if len(p) > 200 {
			p = p[:200]
		}
		entry.PromptPreview = p
	}
	if res.Response != nil {
		entry.Model, entry.InputTokens, entry.OutputTokens = res.Response.Model, res.Response.InputTokens, res.Response.OutputTokens
	}

	if rerr != nil {
		kind, status := "internal_error", http.StatusInternalServerError
		if re, ok := rerr.(*router.Error); ok {
			kind = re.Kind
			status = map[string]int{"budget_exceeded": 422, "no_provider": 503, "upstream_rejected": 400,
				"unsafe_to_retry": 502, "deadline_exceeded": 504, "all_providers_failed": 502}[re.Kind]
		}
		entry.Outcome = kind
		s.ledger.Add(entry)
		s.metrics.Inc("relayguard_requests_total", metrics.L("category", category, "result", kind))
		s.metrics.Observe("relayguard_request_latency_seconds", metrics.L("category", category), total.Seconds())
		s.log.Warn("request failed", "request_id", reqID, "tenant", tenant.Name, "category", category,
			"kind", kind, "attempts", len(res.Attempts), "latency_ms", total.Milliseconds())
		s.writeErr(w, status, kind, rerr.Error())
		return
	}

	s.ledger.Add(entry)
	s.metrics.Inc("relayguard_requests_total", metrics.L("category", category, "result", "ok"))
	s.metrics.Observe("relayguard_request_latency_seconds", metrics.L("category", category), total.Seconds())
	s.log.Info("request ok", "request_id", reqID, "tenant", tenant.Name, "category", category,
		"provider", res.Provider, "retries", res.Retries, "fallback", res.FallbackUsed,
		"cost_usd", res.CostUSD, "latency_ms", total.Milliseconds())

	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("X-RelayGuard-Provider", res.Provider)
	h.Set("X-RelayGuard-Category", category)
	h.Set("X-RelayGuard-Fallback", strconv.FormatBool(res.FallbackUsed))
	h.Set("X-RelayGuard-Retries", strconv.Itoa(res.Retries))
	h.Set("X-RelayGuard-Cost-USD", strconv.FormatFloat(res.CostUSD, 'f', 6, 64))
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "chatcmpl-" + reqID, "object": "chat.completion", "created": start.Unix(), "model": res.Response.Model,
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
			"message": map[string]string{"role": "assistant", "content": res.Response.Content}}},
		"usage": map[string]int{"prompt_tokens": res.Response.InputTokens, "completion_tokens": res.Response.OutputTokens,
			"total_tokens": res.Response.InputTokens + res.Response.OutputTokens},
	})
}

// ---- admin ----

func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.AdminKey == "" {
			http.NotFound(w, r)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Admin-Key")), []byte(s.cfg.AdminKey)) != 1 {
			s.writeErr(w, http.StatusUnauthorized, "invalid_admin_key", "missing or invalid X-Admin-Key")
			return
		}
		next(w, r)
	}
}

func (s *Server) adminProviders(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.router.Status())
}

func (s *Server) adminMode(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	p, ok := s.provs[name]
	c, isCtl := p.(provider.Controllable)
	if !ok || !isCtl {
		s.writeErr(w, http.StatusNotFound, "not_controllable", fmt.Sprintf("provider %q not found or not a mock", name))
		return
	}
	delay, _ := strconv.Atoi(r.URL.Query().Get("delay_ms"))
	if err := c.SetMode(r.URL.Query().Get("mode"), time.Duration(delay)*time.Millisecond); err != nil {
		s.writeErr(w, http.StatusBadRequest, "bad_mode", err.Error())
		return
	}
	mode, d := c.Mode()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"provider": name, "mode": mode, "delay_ms": d.Milliseconds()})
}

func (s *Server) adminLedger(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 {
		n = 20
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.ledger.Recent(n))
}
