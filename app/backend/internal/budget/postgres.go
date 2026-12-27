package budget

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const defaultQueryTimeout = 2 * time.Second

// PostgresStore implements UsageStore and PricingStore backed by PostgreSQL via pgxpool.
type PostgresStore struct {
	pool    *pgxpool.Pool
	timeout time.Duration
}

// NewPostgresStore creates a PostgresStore with a 2s per-query timeout.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{
		pool:    pool,
		timeout: defaultQueryTimeout,
	}
}

// GetUsage returns the persisted monthly spend and soft-limit timestamp for (keyID, billingMonth).
// Missing rows return a zero UsageRecord with nil error.
func (s *PostgresStore) GetUsage(ctx context.Context, keyID, billingMonth string) (UsageRecord, error) {
	qctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	const query = `
SELECT spent_micro_usd, soft_limit_alerted_at
FROM budget_usage
WHERE key_id = $1 AND billing_month = $2`

	var rec UsageRecord
	err := s.pool.QueryRow(qctx, query, keyID, billingMonth).Scan(&rec.SpentMicroUSD, &rec.SoftLimitAlertedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return UsageRecord{}, nil
		}
		return UsageRecord{}, fmt.Errorf("get budget usage: %w", err)
	}
	return rec, nil
}

// AddUsage atomically increments monthly spend and records soft_limit_alerted_at once via COALESCE.
func (s *PostgresStore) AddUsage(ctx context.Context, keyID, billingMonth string, spentDeltaMicroUSD int64, softAlertedAt *time.Time) error {
	if spentDeltaMicroUSD < 0 {
		spentDeltaMicroUSD = 0
	}
	qctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	const query = `
INSERT INTO budget_usage (key_id, billing_month, spent_micro_usd, soft_limit_alerted_at, updated_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (key_id, billing_month) DO UPDATE SET
    spent_micro_usd = budget_usage.spent_micro_usd + EXCLUDED.spent_micro_usd,
    soft_limit_alerted_at = COALESCE(budget_usage.soft_limit_alerted_at, EXCLUDED.soft_limit_alerted_at),
    updated_at = EXCLUDED.updated_at`

	var alerted *time.Time
	if softAlertedAt != nil {
		utc := softAlertedAt.UTC()
		alerted = &utc
	}
	if _, err := s.pool.Exec(qctx, query, keyID, billingMonth, spentDeltaMicroUSD, alerted, time.Now().UTC()); err != nil {
		return fmt.Errorf("add budget usage: %w", err)
	}
	return nil
}

// ListActivePrices loads the latest effective price row per model as of at.
func (s *PostgresStore) ListActivePrices(ctx context.Context, at time.Time) (map[string]Price, error) {
	qctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	const query = `
SELECT DISTINCT ON (model) model, input_micro_usd_per_1m, output_micro_usd_per_1m
FROM model_pricing
WHERE effective_from <= $1
ORDER BY model, effective_from DESC`

	rows, err := s.pool.Query(qctx, query, at.UTC())
	if err != nil {
		return nil, fmt.Errorf("list active model prices: %w", err)
	}
	defer rows.Close()

	prices := make(map[string]Price)
	for rows.Next() {
		var (
			model string
			p     Price
		)
		if err := rows.Scan(&model, &p.InputMicroUSDPer1M, &p.OutputMicroUSDPer1M); err != nil {
			return nil, fmt.Errorf("scan model price: %w", err)
		}
		prices[model] = p
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate model prices: %w", err)
	}
	return prices, nil
}
