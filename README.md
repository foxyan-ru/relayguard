# RelayGuard

A reliability and cost control plane for AI applications, written in Go with **zero third-party dependencies**.

Your app sends one OpenAI-style request to RelayGuard. RelayGuard picks a provider by policy, enforces a cost cap
and deadline, retries only when it is safe, falls back when a provider fails, and records one ledger row per request.

```
                      +-------------------------- RelayGuard ---------------------------+
 Your app             |                                                                  |        +-----------+
 (change base URL) -> |  auth + rate limit -> classify -> policy/route -> retry+breaker -+--> A -> | OpenAI    |
                      |                          |             |              |         |        +-----------+
                      |                      PII check     budget cap     fallback ------+--> B -> | Anthropic |
                      |                                                       |         |        +-----------+
                      |        ledger (cost, latency, retries)  +  /metrics  <-+         |        | Mock      |
                      +------------------------------------------------------------------+        +-----------+
```

## Quick start (60 seconds, no API keys, no cloud bill)

```bash
go run ./cmd/relayguard -config config/relayguard.json     # terminal 1
bash scripts/demo.sh                                       # terminal 2: five scenarios
go run ./cmd/relayguard-eval -min-pass 0.9                 # regression check across providers
```

Needs Go 1.22+. Run tests with `make test`.

Call it like OpenAI:

```bash
curl -s localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer demo-key" -H "Content-Type: application/json" \
  -d '{"model":"auto","max_tokens":100,"messages":[{"role":"user","content":"Summarise: sales grew"}]}' -i
```

Response headers tell you what happened: `X-RelayGuard-Provider`, `-Fallback`, `-Retries`, `-Cost-USD`, `X-Request-Id`.

## What the demo proves

| Scenario | What you see |
|---|---|
| Normal routing | Served by the primary provider, cost and latency recorded |
| Provider returns 500 | One safe retry, then fallback; after 3 failures the circuit breaker opens and the provider is skipped |
| Breaker recovery | After the cooldown one probe request closes the breaker |
| Provider slowdown | Per-attempt timeout triggers fallback inside the overall deadline (no pointless retry on a slow provider) |
| Cost policy | Over-budget provider is skipped (downgrade); impossible budget is rejected with an explanation |
| Privacy | A prompt containing an email is routed only to the allowlisted provider and its content is never logged |
| Quality regression | `relayguard-eval` fails CI if a provider's pass rate drops |

## The rule that makes this more than a proxy

Requests that carry `tools` / `functions` can cause side effects. RelayGuard repeats them only if the provider
**provably never started** (HTTP 429, connection refused) or the caller sent an `Idempotency-Key`. Otherwise it returns
`502 unsafe_to_retry` instead of risking a duplicate action. See `internal/router/router.go` (`safeToRepeat`) and its tests.

## Endpoints

| Endpoint | Purpose |
|---|---|
| `POST /v1/chat/completions` | OpenAI-compatible chat (string `content` only, non-streaming) |
| `GET /metrics` | Prometheus metrics |
| `GET /healthz` | Liveness |
| `GET /admin/providers` | Breaker state, p95, error rate (header `X-Admin-Key`) |
| `POST /admin/providers/{name}/mode?mode=error500&delay_ms=2000` | Break a mock provider live |
| `GET /admin/ledger?limit=20` | Recent ledger rows |

Mock modes: `ok slow rate_limit error500 timeout malformed expensive low_quality`.

## Using real providers

Copy `config/relayguard.real.example.json`, set model IDs and your own price estimates, export `OPENAI_API_KEY` /
`ANTHROPIC_API_KEY`. Keys are read from environment variables, never from the file. Prices are estimates you supply:
label any cost report as estimated.

## Honest status

| Area | State |
|---|---|
| Gateway, routing, retry budget, backoff with jitter, circuit breaker, deadlines, fallback | Done and tested |
| Cost cap, privacy allowlist, PII redaction, tenant API keys, per-tenant rate limit | Done and tested |
| Ledger | In-memory ring + optional JSONL file. **PostgreSQL store not implemented** (schema in `migrations/`) |
| Metrics, Grafana dashboard, Docker Compose | Written; **Docker files were not run in the build environment**, expect small fixes |
| OpenAI and Anthropic adapters | Written to the public API shapes; **not tested against live APIs** |
| Redis (shared limits / breaker state), OpenTelemetry traces, streaming responses | Not implemented (single-instance only) |

## Not a compliance product

PII redaction, provider allowlists and no-content logging are technical controls that can support a compliance
architecture. They do not make an application GDPR compliant. The regexes are simple and will miss things.

## Layout

```
cmd/relayguard        gateway binary          internal/router    policy, retry, fallback
cmd/relayguard-eval   regression evaluator    internal/provider  adapters + mock
internal/api          HTTP layer              internal/breaker   circuit breaker
internal/ledger       audit trail             internal/health    rolling p95 / error rate
internal/metrics      Prometheus text         internal/redact    PII redaction
config/               sample configs          deploy/            Docker, Prometheus, Grafana
docs/                 junior guide + roadmap  migrations/        Postgres schema
```
