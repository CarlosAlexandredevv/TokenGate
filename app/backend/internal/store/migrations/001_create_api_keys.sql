CREATE TABLE IF NOT EXISTS api_keys (
    id             TEXT PRIMARY KEY,
    tenant_id      TEXT NOT NULL,
    name           TEXT NOT NULL,
    key_prefix     TEXT NOT NULL,
    key_hash       TEXT NOT NULL UNIQUE,
    allowed_models TEXT[] NOT NULL DEFAULT '{}',
    status         TEXT NOT NULL CHECK (status IN ('active', 'revoked')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revoked_at     TIMESTAMPTZ,
    expires_at     TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS api_keys_tenant_id_created_at_idx
    ON api_keys (tenant_id, created_at DESC);

CREATE INDEX IF NOT EXISTS api_keys_created_at_idx
    ON api_keys (created_at DESC);
