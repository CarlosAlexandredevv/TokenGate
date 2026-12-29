CREATE INDEX IF NOT EXISTS telemetry_events_provider_created_at_idx
    ON telemetry_events (provider, created_at DESC);

CREATE INDEX IF NOT EXISTS telemetry_events_status_code_created_at_idx
    ON telemetry_events (status_code, created_at DESC);

CREATE INDEX IF NOT EXISTS telemetry_events_request_id_idx
    ON telemetry_events (request_id);

CREATE INDEX IF NOT EXISTS telemetry_events_pii_action_created_at_idx
    ON telemetry_events (pii_action, created_at DESC)
    WHERE pii_action <> '';
