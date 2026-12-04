package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"relayguard/internal/config"
	"relayguard/internal/cost"
	"relayguard/internal/ledger"
	"relayguard/internal/metrics"
	"relayguard/internal/provider"
	"relayguard/internal/router"
)

func newTestServer(t *testing.T) (*httptest.Server, map[string]*provider.Mock, *ledger.Memory) {
	t.Helper()
	cfg := &config.Config{
		AdminKey: "adm",
		Providers: []config.Provider{
			{Name: "a", Type: "mock", Price: cost.Price{InPer1K: 0.001, OutPer1K: 0.002}},
			{Name: "b", Type: "mock", Price: cost.Price{InPer1K: 0.01, OutPer1K: 0.02}},
		},
		Routes: map[string]config.Route{
			"default":   {Providers: []string{"a", "b"}, TimeoutMs: 1000, AttemptTimeoutMs: 300, LogContent: true},
			"sensitive": {Providers: []string{"b", "a"}, AllowedProviders: []string{"b"}, TimeoutMs: 1000},
		},
		Tenants: []config.Tenant{{Name: "acme", APIKey: "k", RPS: 100, Burst: 100}},
		Retry:   config.Retry{MaxAttemptsPerProvider: 1, Budget: 0, BaseMs: 1, MaxMs: 2},
		Breaker: config.Breaker{FailureThreshold: 5, CooldownMs: 1000},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	ma, mb := provider.NewMock("a", 0), provider.NewMock("b", 0)
	provs := map[string]provider.Provider{"a": ma, "b": mb}
	reg := metrics.New()
	mem := ledger.NewMemory(100)
	h := New(cfg, router.New(cfg, provs, reg), mem, reg, provs, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return httptest.NewServer(h), map[string]*provider.Mock{"a": ma, "b": mb}, mem
}

func post(t *testing.T, url, key, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("POST", url+"/v1/chat/completions", bytes.NewReader([]byte(body)))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp, out
}

const msg = `{"model":"auto","messages":[{"role":"user","content":"Summarise the plan"}]}`

func TestAuthRequired(t *testing.T) {
	ts, _, _ := newTestServer(t)
	defer ts.Close()
	if resp, _ := post(t, ts.URL, "wrong", msg); resp.StatusCode != 401 {
		t.Fatalf("want 401 got %d", resp.StatusCode)
	}
}

func TestChatRoutesAndFallsBack(t *testing.T) {
	ts, m, mem := newTestServer(t)
	defer ts.Close()
	resp, out := post(t, ts.URL, "k", msg)
	if resp.StatusCode != 200 || resp.Header.Get("X-RelayGuard-Provider") != "a" {
		t.Fatalf("status=%d provider=%s", resp.StatusCode, resp.Header.Get("X-RelayGuard-Provider"))
	}
	if out["object"] != "chat.completion" {
		t.Fatalf("not OpenAI-shaped: %v", out)
	}
	_ = m["a"].SetMode("error500", 0)
	resp, _ = post(t, ts.URL, "k", msg)
	if resp.Header.Get("X-RelayGuard-Provider") != "b" || resp.Header.Get("X-RelayGuard-Fallback") != "true" {
		t.Fatal("expected fallback to b")
	}
	if e := mem.Recent(1)[0]; !e.FallbackUsed || len(e.Attempts) != 2 {
		t.Fatalf("ledger entry wrong: %+v", e)
	}
}

func TestPIIGoesToSensitiveRouteAndIsNotLogged(t *testing.T) {
	ts, _, mem := newTestServer(t)
	defer ts.Close()
	body := `{"model":"auto","messages":[{"role":"user","content":"email me at jane@corp.com"}]}`
	resp, _ := post(t, ts.URL, "k", body)
	if resp.Header.Get("X-RelayGuard-Category") != "sensitive" || resp.Header.Get("X-RelayGuard-Provider") != "b" {
		t.Fatalf("category=%s provider=%s", resp.Header.Get("X-RelayGuard-Category"), resp.Header.Get("X-RelayGuard-Provider"))
	}
	if p := mem.Recent(1)[0].PromptPreview; p != "" {
		t.Fatalf("sensitive route must not log content, got %q", p)
	}
}

func TestPromptPreviewIsRedacted(t *testing.T) {
	ts, _, mem := newTestServer(t)
	defer ts.Close()
	// Header forces the default route (which logs content) even though the prompt has PII.
	req, _ := http.NewRequest("POST", ts.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"auto","messages":[{"role":"user","content":"ping jane@corp.com"}]}`))
	req.Header.Set("Authorization", "Bearer k")
	req.Header.Set("X-RelayGuard-Task", "default")
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()
	if p := mem.Recent(1)[0].PromptPreview; strings.Contains(p, "jane@corp.com") || !strings.Contains(p, "REDACTED") {
		t.Fatalf("preview not redacted: %q", p)
	}
}

func TestMetricsEndpoint(t *testing.T) {
	ts, _, _ := newTestServer(t)
	defer ts.Close()
	post(t, ts.URL, "k", msg)
	time.Sleep(10 * time.Millisecond)
	resp, _ := http.Get(ts.URL + "/metrics")
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), "relayguard_provider_requests_total") {
		t.Fatalf("metrics missing: %s", b)
	}
}
