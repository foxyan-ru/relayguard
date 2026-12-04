package router

import (
	"context"
	"errors"
	"testing"
	"time"

	"relayguard/internal/config"
	"relayguard/internal/cost"
	"relayguard/internal/metrics"
	"relayguard/internal/provider"
)

func testRouter(t *testing.T, routes map[string]config.Route) (*Router, map[string]*provider.Mock) {
	t.Helper()
	cfg := &config.Config{
		Providers: []config.Provider{
			{Name: "a", Type: "mock", Price: cost.Price{InPer1K: 0.001, OutPer1K: 0.002}},
			{Name: "b", Type: "mock", Price: cost.Price{InPer1K: 0.01, OutPer1K: 0.02}},
		},
		Routes:  routes,
		Retry:   config.Retry{MaxAttemptsPerProvider: 2, Budget: 2, BaseMs: 1, MaxMs: 2},
		Breaker: config.Breaker{FailureThreshold: 3, CooldownMs: 60000},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	mocks := map[string]*provider.Mock{"a": provider.NewMock("a", 0), "b": provider.NewMock("b", 0)}
	provs := map[string]provider.Provider{"a": mocks["a"], "b": mocks["b"]}
	r := New(cfg, provs, metrics.New())
	r.sleep = func(context.Context, time.Duration) error { return nil } // no real sleeping in tests
	return r, mocks
}

func defaultRoutes() map[string]config.Route {
	return map[string]config.Route{"default": {Providers: []string{"a", "b"}, TimeoutMs: 1000, AttemptTimeoutMs: 200}}
}

func req(tools bool) Request {
	return Request{Category: "default", Request: provider.Request{
		Messages: []provider.Message{{Role: "user", Content: "hello world"}}, MaxTokens: 50, HasTools: tools}}
}

func TestHappyPathUsesPrimary(t *testing.T) {
	r, _ := testRouter(t, defaultRoutes())
	res, err := r.Do(context.Background(), req(false))
	if err != nil || res.Provider != "a" || res.FallbackUsed {
		t.Fatalf("got provider=%s fallback=%v err=%v", res.Provider, res.FallbackUsed, err)
	}
}

func TestFallbackOn500AfterRetry(t *testing.T) {
	r, m := testRouter(t, defaultRoutes())
	_ = m["a"].SetMode("error500", 0)
	res, err := r.Do(context.Background(), req(false))
	if err != nil {
		t.Fatal(err)
	}
	if res.Provider != "b" || !res.FallbackUsed || res.Retries != 1 {
		t.Fatalf("provider=%s fallback=%v retries=%d", res.Provider, res.FallbackUsed, res.Retries)
	}
}

func TestToolRequestNotRepeatedAfter500(t *testing.T) {
	r, m := testRouter(t, defaultRoutes())
	_ = m["a"].SetMode("error500", 0) // provider may have acted -> unsafe
	res, err := r.Do(context.Background(), req(true))
	var re *Error
	if !errors.As(err, &re) || re.Kind != "unsafe_to_retry" {
		t.Fatalf("want unsafe_to_retry, got %v", err)
	}
	if len(res.Attempts) != 1 {
		t.Fatalf("must not repeat: %d attempts", len(res.Attempts))
	}
}

func TestToolRequestMayFallBackOn429(t *testing.T) {
	r, m := testRouter(t, defaultRoutes())
	_ = m["a"].SetMode("rate_limit", 0) // rejected before processing -> safe
	res, err := r.Do(context.Background(), req(true))
	if err != nil || res.Provider != "b" {
		t.Fatalf("provider=%s err=%v", res.Provider, err)
	}
}

func TestBreakerOpensAndSkipsProvider(t *testing.T) {
	r, m := testRouter(t, defaultRoutes())
	_ = m["a"].SetMode("error500", 0)
	for i := 0; i < 3; i++ {
		if _, err := r.Do(context.Background(), req(false)); err != nil {
			t.Fatal(err)
		}
	}
	res, err := r.Do(context.Background(), req(false))
	if err != nil {
		t.Fatal(err)
	}
	if res.Attempts[0].Outcome != "circuit_open" || res.Provider != "b" {
		t.Fatalf("attempts=%+v", res.Attempts)
	}
}

func TestAttemptTimeoutFallsBack(t *testing.T) {
	r, m := testRouter(t, defaultRoutes())
	_ = m["a"].SetMode("timeout", 0)
	res, err := r.Do(context.Background(), req(false))
	if err != nil || res.Provider != "b" {
		t.Fatalf("provider=%s err=%v", res.Provider, err)
	}
}

func TestBudgetDowngradesThenRejects(t *testing.T) {
	routes := map[string]config.Route{"default": {Providers: []string{"b", "a"}, MaxCostUSD: 0.001, TimeoutMs: 1000}}
	r, _ := testRouter(t, routes)
	res, err := r.Do(context.Background(), req(false))
	if err != nil || res.Provider != "a" {
		t.Fatalf("want downgrade to a, got %s %v", res.Provider, err)
	}
	big := req(false)
	big.MaxTokens = 100000
	_, err = r.Do(context.Background(), big)
	var re *Error
	if !errors.As(err, &re) || re.Kind != "budget_exceeded" {
		t.Fatalf("want budget_exceeded, got %v", err)
	}
}

func TestPrivacyAllowlist(t *testing.T) {
	routes := map[string]config.Route{"default": {Providers: []string{"a", "b"}, AllowedProviders: []string{"b"}, TimeoutMs: 1000}}
	r, m := testRouter(t, routes)
	_ = m["b"].SetMode("error500", 0)
	_, err := r.Do(context.Background(), req(false))
	if err == nil {
		t.Fatal("must fail rather than leak to provider a")
	}
	if got := len(m); got != 2 {
		t.Fatal("setup")
	}
}

func TestPermanentErrorIsNotRetried(t *testing.T) {
	r, _ := testRouter(t, defaultRoutes())
	r.provs["a"] = failing{}
	res, err := r.Do(context.Background(), req(false))
	var re *Error
	if !errors.As(err, &re) || re.Kind != "upstream_rejected" || len(res.Attempts) != 1 {
		t.Fatalf("err=%v attempts=%d", err, len(res.Attempts))
	}
}

type failing struct{}

func (failing) Name() string { return "a" }
func (failing) Complete(context.Context, provider.Request) (*provider.Response, error) {
	return nil, provider.StatusError("a", 400, "bad request")
}

func TestTimeoutSkipsSameProviderRetry(t *testing.T) {
	r, m := testRouter(t, defaultRoutes())
	_ = m["a"].SetMode("timeout", 0)
	res, err := r.Do(context.Background(), req(false))
	if err != nil || res.Retries != 0 || len(res.Attempts) != 2 {
		t.Fatalf("retries=%d attempts=%d err=%v", res.Retries, len(res.Attempts), err)
	}
}
