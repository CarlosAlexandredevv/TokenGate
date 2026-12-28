CREATE TABLE IF NOT EXISTS telemetry_events (
    event_id           TEXT PRIMARY KEY,
    request_id         TEXT NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL,
    tenant_id          TEXT NOT NULL DEFAULT '',
    api_key_id         TEXT NOT NULL DEFAULT '',
    api_key_prefix     TEXT NOT NULL DEFAULT '',
    model              TEXT NOT NULL DEFAULT '',
    provider           TEXT NOT NULL DEFAULT '',
    stream             BOOLEAN NOT NULL DEFAULT FALSE,
    status_code        INTEGER NOT NULL DEFAULT 0 CHECK (status_code >= 0),
    outcome            TEXT NOT NULL,
    error_type         TEXT NOT NULL DEFAULT '',
    error_code         TEXT NOT NULL DEFAULT '',
    prompt_tokens      INTEGER NOT NULL DEFAULT 0 CHECK (prompt_tokens >= 0),
    completion_tokens  INTEGER NOT NULL DEFAULT 0 CHECK (completion_tokens >= 0),
    total_tokens       INTEGER NOT NULL DEFAULT 0 CHECK (total_tokens >= 0),
    usage_source       TEXT NOT NULL DEFAULT '',
    cost_micro_usd     BIGINT NOT NULL DEFAULT 0 CHECK (cost_micro_usd >= 0),
    latency_ms         BIGINT NOT NULL DEFAULT 0 CHECK (latency_ms >= 0),
    ttft_ms            BIGINT CHECK (ttft_ms IS NULL OR ttft_ms >= 0),
    fallback_count     INTEGER NOT NULL DEFAULT 0 CHECK (fallback_count >= 0),
    skipped_open_count INTEGER NOT NULL DEFAULT 0 CHECK (skipped_open_count >= 0),
    pii_action         TEXT NOT NULL DEFAULT '',
    pii_entities_count INTEGER NOT NULL DEFAULT 0 CHECK (pii_entities_count >= 0),
    pii_types          TEXT[] NOT NULL DEFAULT '{}'
);

CREATE INDEX IF NOT EXISTS telemetry_events_created_at_idx
    ON telemetry_events (created_at DESC);

CREATE INDEX IF NOT EXISTS telemetry_events_api_key_id_created_at_idx
    ON telemetry_events (api_key_id, created_at DESC);

CREATE INDEX IF NOT EXISTS telemetry_events_tenant_id_created_at_idx
    ON telemetry_events (tenant_id, created_at DESC);

CREATE INDEX IF NOT EXISTS telemetry_events_model_created_at_idx
    ON telemetry_events (model, created_at DESC);
