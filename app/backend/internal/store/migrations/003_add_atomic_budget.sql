ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS monthly_budget_micro_usd BIGINT
        CHECK (monthly_budget_micro_usd IS NULL OR monthly_budget_micro_usd > 0);

CREATE TABLE IF NOT EXISTS model_pricing (
    model                   TEXT NOT NULL,
    input_micro_usd_per_1m  BIGINT NOT NULL CHECK (input_micro_usd_per_1m >= 0),
    output_micro_usd_per_1m BIGINT NOT NULL CHECK (output_micro_usd_per_1m >= 0),
    effective_from          TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (model, effective_from)
);

INSERT INTO model_pricing (model, input_micro_usd_per_1m, output_micro_usd_per_1m, effective_from)
VALUES
    ('mock', 0, 0, '2026-01-01T00:00:00Z'),
    ('gpt-4o-mini', 150000, 600000, '2026-01-01T00:00:00Z'),
    ('gpt-4o', 2500000, 10000000, '2026-01-01T00:00:00Z'),
    ('gpt-4.1-mini', 400000, 1600000, '2026-01-01T00:00:00Z')
ON CONFLICT (model, effective_from) DO NOTHING;

CREATE TABLE IF NOT EXISTS budget_usage (
    key_id                TEXT NOT NULL REFERENCES api_keys(id) ON DELETE CASCADE,
    billing_month         TEXT NOT NULL CHECK (billing_month ~ '^[0-9]{4}-[0-9]{2}$'),
    spent_micro_usd       BIGINT NOT NULL DEFAULT 0 CHECK (spent_micro_usd >= 0),
    soft_limit_alerted_at TIMESTAMPTZ,
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (key_id, billing_month)
);
