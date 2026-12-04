-- Target schema for a PostgreSQL-backed ledger.
-- STATUS: the Go code currently writes to memory and an optional JSONL file
-- (same field names as these columns). A Postgres Store is roadmap week 5-6:
-- implement ledger.Store with database/sql + pgx and use this table.
CREATE TABLE IF NOT EXISTS ledger_entries (
    id                   BIGSERIAL PRIMARY KEY,
    created_at           TIMESTAMPTZ NOT NULL,
    request_id           TEXT        NOT NULL,
    tenant               TEXT        NOT NULL,
    category             TEXT        NOT NULL,
    provider             TEXT,
    model                TEXT,
    input_tokens         INTEGER     NOT NULL DEFAULT 0,
    output_tokens        INTEGER     NOT NULL DEFAULT 0,
    cost_usd             NUMERIC(12,6) NOT NULL DEFAULT 0,   -- estimate from configured prices
    provider_latency_ms  INTEGER     NOT NULL DEFAULT 0,
    total_latency_ms     INTEGER     NOT NULL DEFAULT 0,
    retries              SMALLINT    NOT NULL DEFAULT 0,
    fallback_used        BOOLEAN     NOT NULL DEFAULT FALSE,
    outcome              TEXT        NOT NULL,
    attempts             JSONB       NOT NULL DEFAULT '[]',
    prompt_preview       TEXT                                -- redacted; NULL when content logging is off
);
CREATE INDEX IF NOT EXISTS ledger_tenant_time ON ledger_entries (tenant, created_at DESC);
CREATE INDEX IF NOT EXISTS ledger_provider_time ON ledger_entries (provider, created_at DESC);
