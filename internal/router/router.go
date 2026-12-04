// Package router decides WHERE a request goes and what to do when that fails.
// This is the core of RelayGuard: decision-making under failure.
package router

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"time"

	"relayguard/internal/breaker"
	"relayguard/internal/config"
	"relayguard/internal/cost"
	"relayguard/internal/health"
	"relayguard/internal/ledger"
	"relayguard/internal/metrics"
	"relayguard/internal/provider"
)

// Request is what the API layer hands to the router.
type Request struct {
	provider.Request
	Category string // which route policy applies
	Pin      string // when set, ONLY this provider is used (evals, debugging)
}

// Result is returned even on failure so the ledger can record every attempt.
type Result struct {
	Response          *provider.Response
	Provider          string
	CostUSD           float64
	Attempts          []ledger.Attempt
	Retries           int
	FallbackUsed      bool
	ProviderLatencyMs int64
}

// Error kinds map to HTTP statuses in the API layer.
type Error struct {
	Kind string // budget_exceeded | no_provider | upstream_rejected | unsafe_to_retry | deadline_exceeded | all_providers_failed
	Msg  string
}

func (e *Error) Error() string { return e.Kind + ": " + e.Msg }

type Router struct {
	cfg      *config.Config
	provs    map[string]provider.Provider
	prices   map[string]cost.Price
	breakers map[string]*breaker.Breaker
	tracker  map[string]*health.Tracker
	m        *metrics.Registry

	sleep func(ctx context.Context, d time.Duration) error // injectable for tests
	rnd   func() float64
}

func New(cfg *config.Config, provs map[string]provider.Provider, m *metrics.Registry) *Router {
	r := &Router{cfg: cfg, provs: provs, prices: map[string]cost.Price{}, breakers: map[string]*breaker.Breaker{},
		tracker: map[string]*health.Tracker{}, m: m, sleep: sleepCtx, rnd: rand.Float64}
	for _, p := range cfg.Providers {
		r.prices[p.Name] = p.Price
		r.breakers[p.Name] = breaker.New(cfg.Breaker.FailureThreshold, time.Duration(cfg.Breaker.CooldownMs)*time.Millisecond)
		r.tracker[p.Name] = health.NewTracker(200)
	}
	return r
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ProviderStatus is exposed on the admin API.
type ProviderStatus struct {
	Name       string  `json:"name"`
	Breaker    string  `json:"breaker"`
	P95Ms      float64 `json:"p95_ms"`
	ErrorRate  float64 `json:"error_rate"`
	Samples    int     `json:"samples"`
	PriceIn1K  float64 `json:"price_input_per_1k"`
	PriceOut1K float64 `json:"price_output_per_1k"`
}

func (r *Router) Status() []ProviderStatus {
	out := make([]ProviderStatus, 0, len(r.cfg.Providers))
	for _, p := range r.cfg.Providers {
		t := r.tracker[p.Name]
		out = append(out, ProviderStatus{Name: p.Name, Breaker: r.breakers[p.Name].State().String(),
			P95Ms: float64(t.P95().Microseconds()) / 1000, ErrorRate: t.ErrorRate(), Samples: t.Samples(),
			PriceIn1K: p.Price.InPer1K, PriceOut1K: p.Price.OutPer1K})
	}
	return out
}

func (r *Router) worstCase(name string, req Request) float64 {
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = 512
	}
	return cost.Estimate(r.prices[name], provider.PromptTokens(req.Messages), maxTok)
}

// candidates applies privacy, budget and strategy to produce an ordered list.
func (r *Router) candidates(route config.Route, req Request) ([]string, error) {
	names := append([]string{}, route.Providers...)

	if len(route.AllowedProviders) > 0 {
		allowed := map[string]bool{}
		for _, a := range route.AllowedProviders {
			allowed[a] = true
		}
		kept := names[:0]
		for _, n := range names {
			if allowed[n] {
				kept = append(kept, n)
			}
		}
		names = kept
	}
	if req.Pin != "" {
		found := false
		for _, n := range names {
			if n == req.Pin {
				found = true
			}
		}
		if !found {
			return nil, &Error{"no_provider", fmt.Sprintf("pinned provider %q is not permitted on route %q", req.Pin, req.Category)}
		}
		names = []string{req.Pin}
	}
	if len(names) == 0 {
		return nil, &Error{"no_provider", "no provider is permitted for this request"}
	}

	if route.MaxCostUSD > 0 {
		kept := names[:0]
		cheapest := -1.0
		for _, n := range names {
			c := r.worstCase(n, req)
			if cheapest < 0 || c < cheapest {
				cheapest = c
			}
			if c <= route.MaxCostUSD {
				kept = append(kept, n)
			}
		}
		if len(kept) == 0 {
			return nil, &Error{"budget_exceeded", fmt.Sprintf(
				"worst-case cost of $%.4f (cheapest permitted provider) exceeds the route limit of $%.4f; lower max_tokens or shorten the prompt",
				cheapest, route.MaxCostUSD)}
		}
		names = kept
	}

	switch route.Strategy {
	case "cheapest":
		sort.SliceStable(names, func(i, j int) bool { return r.worstCase(names[i], req) < r.worstCase(names[j], req) })
	case "lowest_p95":
		sort.SliceStable(names, func(i, j int) bool { return r.tracker[names[i]].P95() < r.tracker[names[j]].P95() })
	}
	return names, nil
}

// safeToRepeat is the most important rule in the project.
//
// Repeating a request is always safe if it has no tools. If it HAS tools, the
// first attempt might already have triggered a side effect (sent an email,
// charged a card). We then only repeat when the provider provably never started
// the work (NotProcessed) or the caller supplied an idempotency key.
func safeToRepeat(req provider.Request, e *provider.Error) bool {
	if !e.Transient() {
		return false
	}
	if !req.HasTools {
		return true
	}
	return e.NotProcessed || req.IdempotencyKey != ""
}

func (r *Router) backoff(attempt int) time.Duration {
	base := time.Duration(r.cfg.Retry.BaseMs) * time.Millisecond
	max := time.Duration(r.cfg.Retry.MaxMs) * time.Millisecond
	ceil := base << uint(attempt)
	if ceil > max || ceil <= 0 {
		ceil = max
	}
	return time.Duration(r.rnd() * float64(ceil)) // "full jitter"
}

func asProviderError(name string, err error) *provider.Error {
	var pe *provider.Error
	if errors.As(err, &pe) {
		return pe
	}
	return &provider.Error{Provider: name, Kind: provider.KindTransient, Err: err}
}

func outcomeOf(e *provider.Error) string {
	switch {
	case errors.Is(e.Err, context.DeadlineExceeded):
		return "timeout"
	case e.Transient():
		return "transient_error"
	}
	return "permanent_error"
}

// Do executes a request under the route policy. The returned Result is never nil.
func (r *Router) Do(ctx context.Context, req Request) (*Result, error) {
	res := &Result{Attempts: []ledger.Attempt{}}
	route, ok := r.cfg.Routes[req.Category]
	if !ok {
		route = r.cfg.Routes["default"]
	}
	names, err := r.candidates(route, req)
	if err != nil {
		return res, err
	}

	ctx, cancel := context.WithTimeout(ctx, time.Duration(route.TimeoutMs)*time.Millisecond)
	defer cancel()
	retriesLeft := r.cfg.Retry.Budget

	for _, name := range names {
		br := r.breakers[name]
		for attempt := 0; ; attempt++ {
			if !br.Allow() {
				res.Attempts = append(res.Attempts, ledger.Attempt{Provider: name, Outcome: "circuit_open"})
				r.m.Inc("relayguard_provider_requests_total", metrics.L("provider", name, "outcome", "circuit_open"))
				break // next provider
			}

			actx := ctx
			var acancel context.CancelFunc = func() {}
			if route.AttemptTimeoutMs > 0 {
				actx, acancel = context.WithTimeout(ctx, time.Duration(route.AttemptTimeoutMs)*time.Millisecond)
			}
			start := time.Now()
			resp, callErr := r.provs[name].Complete(actx, req.Request)
			acancel()
			lat := time.Since(start)
			r.m.Observe("relayguard_provider_latency_seconds", metrics.L("provider", name), lat.Seconds())

			if callErr == nil {
				br.Success()
				r.tracker[name].Record(lat, true)
				c := cost.Estimate(r.prices[name], resp.InputTokens, resp.OutputTokens)
				res.Attempts = append(res.Attempts, ledger.Attempt{Provider: name, Outcome: "ok", LatencyMs: lat.Milliseconds()})
				res.Response, res.Provider, res.CostUSD = resp, name, c
				res.ProviderLatencyMs = lat.Milliseconds()
				res.FallbackUsed = name != names[0]
				r.m.Inc("relayguard_provider_requests_total", metrics.L("provider", name, "outcome", "ok"))
				r.m.Add("relayguard_cost_usd_total", metrics.L("provider", name), c)
				r.m.Add("relayguard_tokens_total", metrics.L("provider", name, "direction", "input"), float64(resp.InputTokens))
				r.m.Add("relayguard_tokens_total", metrics.L("provider", name, "direction", "output"), float64(resp.OutputTokens))
				if res.FallbackUsed {
					r.m.Inc("relayguard_fallbacks_total", metrics.L("to", name))
				}
				r.m.Set("relayguard_breaker_state", metrics.L("provider", name), float64(br.State()))
				return res, nil
			}

			pe := asProviderError(name, callErr)
			br.Failure()
			r.tracker[name].Record(lat, false)
			oc := outcomeOf(pe)
			res.Attempts = append(res.Attempts, ledger.Attempt{Provider: name, Outcome: oc, LatencyMs: lat.Milliseconds(), Error: pe.Error()})
			r.m.Inc("relayguard_provider_requests_total", metrics.L("provider", name, "outcome", oc))
			r.m.Set("relayguard_breaker_state", metrics.L("provider", name), float64(br.State()))

			if !pe.Transient() {
				return res, &Error{"upstream_rejected", pe.Error()}
			}
			if ctx.Err() != nil {
				return res, &Error{"deadline_exceeded", fmt.Sprintf("request deadline of %dms exceeded", route.TimeoutMs)}
			}
			if !safeToRepeat(req.Request, pe) {
				r.m.Inc("relayguard_unsafe_retry_blocked_total", metrics.L("provider", name))
				return res, &Error{"unsafe_to_retry", "request has tools and the provider may already have acted; not repeating without an idempotency key"}
			}
			// Retry the same provider only while attempts, budget and breaker allow.
			// A timeout means the provider is slow, not flaky: retrying would just burn the
			// request deadline, so we go straight to the next provider instead.
			if oc != "timeout" && attempt+1 < r.cfg.Retry.MaxAttemptsPerProvider && retriesLeft > 0 && br.State() == breaker.Closed {
				retriesLeft--
				res.Retries++
				r.m.Inc("relayguard_retries_total", metrics.L("provider", name))
				if err := r.sleep(ctx, r.backoff(attempt)); err != nil {
					return res, &Error{"deadline_exceeded", fmt.Sprintf("request deadline of %dms exceeded", route.TimeoutMs)}
				}
				continue
			}
			break // give up on this provider, fall back to the next
		}
	}
	return res, &Error{"all_providers_failed", fmt.Sprintf("%d provider(s) tried, none succeeded", len(names))}
}
