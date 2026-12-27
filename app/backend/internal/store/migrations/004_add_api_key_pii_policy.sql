ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS pii_policy TEXT
        CHECK (pii_policy IS NULL OR pii_policy IN ('off', 'block', 'redact'));
