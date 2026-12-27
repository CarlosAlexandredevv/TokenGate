package apikey

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const defaultQueryTimeout = 2 * time.Second

// PostgresStore implements Store backed by PostgreSQL via pgxpool.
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

func (s *PostgresStore) Create(ctx context.Context, rec Record) (Record, error) {
	qctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	models := rec.AllowedModels
	if models == nil {
		models = []string{}
	}

	const query = `
INSERT INTO api_keys (id, tenant_id, name, key_prefix, key_hash, allowed_models, rpm_limit, tpm_limit, monthly_budget_micro_usd, pii_policy, status, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
RETURNING id, tenant_id, name, key_prefix, key_hash, allowed_models, rpm_limit, tpm_limit, monthly_budget_micro_usd, pii_policy, status, created_at, revoked_at, expires_at`

	created, err := scanRecord(s.pool.QueryRow(qctx, query,
		rec.ID,
		rec.TenantID,
		rec.Name,
		rec.KeyPrefix,
		rec.KeyHash,
		models,
		rec.RPMLimit,
		rec.TPMLimit,
		rec.MonthlyBudgetMicroUSD,
		rec.PIIPolicy,
		rec.Status,
		rec.CreatedAt.UTC(),
		rec.ExpiresAt,
	))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return Record{}, ErrAlreadyExists
		}
		return Record{}, fmt.Errorf("insert api key: %w", err)
	}
	return created, nil
}

func (s *PostgresStore) GetByHash(ctx context.Context, hash string) (Record, error) {
	qctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	const query = `
SELECT id, tenant_id, name, key_prefix, key_hash, allowed_models, rpm_limit, tpm_limit, monthly_budget_micro_usd, pii_policy, status, created_at, revoked_at, expires_at
FROM api_keys
WHERE key_hash = $1`

	rec, err := scanRecord(s.pool.QueryRow(qctx, query, hash))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Record{}, ErrNotFound
		}
		return Record{}, fmt.Errorf("get api key by hash: %w", err)
	}
	return rec, nil
}

func (s *PostgresStore) List(ctx context.Context, tenantID string) ([]Record, error) {
	qctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	var (
		rows pgx.Rows
		err  error
	)
	if tenantID != "" {
		const query = `
SELECT id, tenant_id, name, key_prefix, key_hash, allowed_models, rpm_limit, tpm_limit, monthly_budget_micro_usd, pii_policy, status, created_at, revoked_at, expires_at
FROM api_keys
WHERE tenant_id = $1
ORDER BY created_at DESC`
		rows, err = s.pool.Query(qctx, query, tenantID)
	} else {
		const query = `
SELECT id, tenant_id, name, key_prefix, key_hash, allowed_models, rpm_limit, tpm_limit, monthly_budget_micro_usd, pii_policy, status, created_at, revoked_at, expires_at
FROM api_keys
ORDER BY created_at DESC`
		rows, err = s.pool.Query(qctx, query)
	}
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer rows.Close()

	records := []Record{}
	for rows.Next() {
		rec, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("scan api key: %w", err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate api keys: %w", err)
	}
	return records, nil
}

func (s *PostgresStore) Revoke(ctx context.Context, id string, now time.Time) (Record, error) {
	qctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	const query = `
UPDATE api_keys
SET status = 'revoked', revoked_at = COALESCE(revoked_at, $2)
WHERE id = $1
RETURNING id, tenant_id, name, key_prefix, key_hash, allowed_models, rpm_limit, tpm_limit, monthly_budget_micro_usd, pii_policy, status, created_at, revoked_at, expires_at`

	rec, err := scanRecord(s.pool.QueryRow(qctx, query, id, now.UTC()))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Record{}, ErrNotFound
		}
		return Record{}, fmt.Errorf("revoke api key: %w", err)
	}
	return rec, nil
}

func scanRecord(row pgx.Row) (Record, error) {
	var rec Record
	err := row.Scan(
		&rec.ID,
		&rec.TenantID,
		&rec.Name,
		&rec.KeyPrefix,
		&rec.KeyHash,
		&rec.AllowedModels,
		&rec.RPMLimit,
		&rec.TPMLimit,
		&rec.MonthlyBudgetMicroUSD,
		&rec.PIIPolicy,
		&rec.Status,
		&rec.CreatedAt,
		&rec.RevokedAt,
		&rec.ExpiresAt,
	)
	if err != nil {
		return Record{}, err
	}
	if rec.AllowedModels == nil {
		rec.AllowedModels = []string{}
	}
	return rec, nil
}
