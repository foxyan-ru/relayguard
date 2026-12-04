# RelayGuard for junior developers

## The problem in one paragraph
Your app calls an AI provider over the internet. That call can be slow, can fail, can be rate limited, and costs
money per token. If your code calls the provider directly, every one of those problems lands in your product.

## The idea
Put a small service between your app and the providers. Your app talks to it with the same API it already uses.
The service decides which model to use, handles failures and records what happened.

```mermaid
flowchart LR
  App[Your app] -->|one base URL| RG[RelayGuard]
  RG --> A[OpenAI]
  RG --> B[Anthropic]
  RG --> M[Mock provider]
  RG --> L[(Ledger: cost, latency, retries)]
  RG --> P[/metrics -> Prometheus -> Grafana/]
```

## One request, step by step
```mermaid
flowchart LR
  R[Receive] --> C[Pick route by policy] --> K[Call model with deadline] --> W[Record cost and latency]
  K -- error or timeout --> F{Safe to repeat?}
  F -- yes --> B[Retry or fall back] --> W
  F -- no --> E[Return 502 unsafe_to_retry]
  F -. repeated failures .-> X[Breaker opens, provider skipped for a cooldown]
```

## Worked example: Acme Notes
Acme summarises meeting notes with OpenAI. At 2pm OpenAI starts returning 429s.

```mermaid
sequenceDiagram
  participant App as Acme app
  participant RG as RelayGuard
  participant O as OpenAI
  participant A as Anthropic
  App->>RG: chat request
  RG->>O: try primary
  O-->>RG: 429 after 210 ms
  RG->>A: fall back (no retry)
  A-->>RG: 200 OK after 640 ms
  RG-->>App: answer (910 ms total)
  Note over RG: ledger row: fallback used, about $0.004 estimated
```

Without a gateway the users see an error. With it nothing changes for them, and the on-call engineer can open the
ledger and see exactly why that request took 910 ms.

## Glossary
- **Provider**: a company or server that runs a model (OpenAI, Anthropic, a local model).
- **Route / policy**: rules for one kind of request: which providers, cost cap, timeout, privacy limits.
- **Deadline**: total time budget for a request, including retries and fallback.
- **Retry budget**: max retries per request, so failures cannot multiply load.
- **Backoff with jitter**: wait a random time that grows after each failure, so clients do not retry in lockstep.
- **Circuit breaker**: after N failures stop calling a provider for a cooldown, then let one probe through.
- **Fallback**: send the request to the next provider on the route.
- **Idempotent**: doing it twice has the same effect as once. Plain text generation is; "send this email" is not.
- **p95 latency**: 95% of requests were faster than this number.
- **Ledger**: one record per request, the audit trail.

## Where to read the code, in order
1. `internal/provider/provider.go` the Provider interface and the Error type
2. `internal/provider/mock.go` the free provider that makes demos reproducible
3. `internal/router/router.go` the whole decision logic (start at `Do`, then `safeToRepeat`)
4. `internal/router/router_test.go` each test is one rule written as an example
5. `internal/api/api.go` how HTTP maps onto the router
6. `scripts/demo.sh` the five scenarios, runnable

## First tasks to try
1. Add a mock mode that returns HTTP 503 and write a router test for it.
2. Add a `max_prompt_chars` field to routes and reject longer prompts with 413.
3. Implement `ledger.Store` for PostgreSQL using `migrations/001_ledger.sql`.
4. Add a `cheapest` route to the config and verify the ordering with a test.
