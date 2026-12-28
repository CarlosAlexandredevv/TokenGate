package telemetry

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store persists batches of telemetry events idempotently.
type Store interface {
	InsertBatch(ctx context.Context, events []Event) error
}

// PostgresStore batch-inserts telemetry events into PostgreSQL inside a single
// transaction using ON CONFLICT (event_id) DO NOTHING for idempotency.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore creates a PostgreSQL-backed telemetry Store.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

const insertTelemetryEventSQL = `
INSERT INTO telemetry_events (
    event_id,
    request_id,
    created_at,
    tenant_id,
    api_key_id,
    api_key_prefix,
    model,
    provider,
    stream,
    status_code,
    outcome,
    error_type,
    error_code,
    prompt_tokens,
    completion_tokens,
    total_tokens,
    usage_source,
    cost_micro_usd,
    latency_ms,
    ttft_ms,
    fallback_count,
    skipped_open_count,
    pii_action,
    pii_entities_count,
    pii_types
) VALUES (
    $1, $2, $3,
    $4, $5, $6,
    $7, $8, $9,
    $10, $11, $12, $13,
    $14, $15, $16, $17,
    $18, $19, $20,
    $21, $22,
    $23, $24, $25
)
ON CONFLICT (event_id) DO NOTHING
`

// InsertBatch persists all events atomically. Duplicate event_ids are ignored.
func (s *PostgresStore) InsertBatch(ctx context.Context, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	if s == nil || s.pool == nil {
		return errors.New("telemetry postgres pool is nil")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin telemetry batch tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	batch := &pgx.Batch{}
	for _, ev := range events {
		piiTypes := ev.PIITypes
		if piiTypes == nil {
			piiTypes = []string{}
		}
		batch.Queue(
			insertTelemetryEventSQL,
			ev.EventID,
			ev.RequestID,
			ev.Timestamp.UTC(),
			ev.TenantID,
			ev.APIKeyID,
			ev.APIKeyPrefix,
			ev.Model,
			ev.Provider,
			ev.Stream,
			ev.StatusCode,
			ev.Outcome,
			ev.ErrorType,
			ev.ErrorCode,
			ev.PromptTokens,
			ev.CompletionTokens,
			ev.TotalTokens,
			ev.UsageSource,
			ev.CostMicroUSD,
			ev.LatencyMS,
			ev.TTFTMS,
			ev.FallbackCount,
			ev.SkippedOpenCount,
			ev.PIIAction,
			ev.PIIEntitiesCount,
			piiTypes,
		)
	}

	br := tx.SendBatch(ctx, batch)
	for i := range events {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return fmt.Errorf("insert telemetry event %d (%s): %w", i, events[i].EventID, err)
		}
	}
	if err := br.Close(); err != nil {
		return fmt.Errorf("close telemetry batch results: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit telemetry batch tx: %w", err)
	}
	return nil
}
