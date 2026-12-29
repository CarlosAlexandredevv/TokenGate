package analytics

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresReader executes read-only analytics and log queries against PostgreSQL.
type PostgresReader struct {
	pool *pgxpool.Pool
}

// NewPostgresReader returns a PostgreSQL-backed analytics Reader.
func NewPostgresReader(pool *pgxpool.Pool) *PostgresReader {
	return &PostgresReader{pool: pool}
}

func postgresBucketInterval(interval string) string {
	switch interval {
	case "1h":
		return "1 hour"
	case "6h":
		return "6 hours"
	default:
		return "1 day"
	}
}

// Overview queries aggregated metrics, breakdowns, timeseries, and spend-vs-budget summary.
func (r *PostgresReader) Overview(ctx context.Context, q OverviewQuery) (OverviewResult, error) {
	if r == nil || r.pool == nil {
		return OverviewResult{}, errors.New("analytics postgres pool is nil")
	}

	res := OverviewResult{
		Window: OverviewWindow{
			From:           q.From.UTC(),
			To:             q.To.UTC(),
			Preset:         q.Preset,
			BucketInterval: q.BucketInterval,
		},
		Breakdowns: OverviewBreakdowns{
			ByProvider: []ProviderBreakdown{},
			ByModel:    []ModelBreakdown{},
			ByStatus:   []StatusBreakdown{},
		},
		Timeseries: []TimeseriesBucket{},
	}

	// 1. Summary KPIs
	const summarySQL = `
SELECT
    COUNT(*)::BIGINT AS total_requests,
    COALESCE(SUM(CASE WHEN status_code >= 400 OR outcome <> 'success' THEN 1 ELSE 0 END), 0)::BIGINT AS error_count,
    COALESCE(SUM(CASE WHEN fallback_count > 0 THEN 1 ELSE 0 END), 0)::BIGINT AS fallback_count,
    COALESCE(SUM(cost_micro_usd), 0)::BIGINT AS total_cost_micro_usd,
    COALESCE(PERCENTILE_CONT(0.50) WITHIN GROUP (ORDER BY latency_ms), 0)::DOUBLE PRECISION AS p50_ms,
    COALESCE(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY latency_ms), 0)::DOUBLE PRECISION AS p95_ms,
    COALESCE(SUM(prompt_tokens), 0)::BIGINT AS prompt_tokens,
    COALESCE(SUM(completion_tokens), 0)::BIGINT AS completion_tokens,
    COALESCE(SUM(total_tokens), 0)::BIGINT AS total_tokens
FROM telemetry_events
WHERE created_at >= $1 AND created_at < $2
`
	var p50, p95 float64
	if err := r.pool.QueryRow(ctx, summarySQL, q.From.UTC(), q.To.UTC()).Scan(
		&res.Summary.TotalRequests,
		&res.Summary.ErrorCount,
		&res.Summary.FallbackCount,
		&res.Summary.TotalCostMicroUSD,
		&p50,
		&p95,
		&res.Summary.PromptTokens,
		&res.Summary.CompletionTokens,
		&res.Summary.TotalTokens,
	); err != nil {
		return OverviewResult{}, fmt.Errorf("query metrics summary: %w", err)
	}
	res.Summary.TotalCostUSD = MicroUSDToUSD(res.Summary.TotalCostMicroUSD)
	res.Summary.ErrorRate = roundRate(res.Summary.ErrorCount, res.Summary.TotalRequests)
	res.Summary.FallbackRate = roundRate(res.Summary.FallbackCount, res.Summary.TotalRequests)
	res.Summary.LatencyP50Ms = int64(math.Round(p50))
	res.Summary.LatencyP95Ms = int64(math.Round(p95))

	// 2. Spend vs Budget summary across active keys for the billing month
	const budgetSQL = `
SELECT
    COUNT(k.id)::BIGINT AS active_keys_with_budget,
    COALESCE(SUM(k.monthly_budget_micro_usd), 0)::BIGINT AS total_budget_micro_usd,
    COALESCE(SUM(COALESCE(u.spent_micro_usd, 0)), 0)::BIGINT AS total_spent_micro_usd
FROM api_keys k
LEFT JOIN budget_usage u
    ON u.key_id = k.id AND u.billing_month = $1
WHERE k.status = 'active' AND k.monthly_budget_micro_usd IS NOT NULL
`
	var bs BudgetSummary
	bs.BillingMonth = q.BillingMonth
	if err := r.pool.QueryRow(ctx, budgetSQL, q.BillingMonth).Scan(
		&bs.ActiveKeysWithBudget,
		&bs.TotalBudgetMicroUSD,
		&bs.TotalSpentMicroUSD,
	); err != nil {
		return OverviewResult{}, fmt.Errorf("query budget summary: %w", err)
	}
	bs.TotalBudgetUSD = MicroUSDToUSD(bs.TotalBudgetMicroUSD)
	bs.TotalSpentUSD = MicroUSDToUSD(bs.TotalSpentMicroUSD)
	bs.UtilizationPct = roundPct(bs.TotalSpentMicroUSD, bs.TotalBudgetMicroUSD)
	res.Summary.BudgetSummary = bs

	// 3. Breakdown by provider
	const providerSQL = `
SELECT
    COALESCE(NULLIF(provider, ''), 'none') AS provider,
    COUNT(*)::BIGINT AS requests,
    COALESCE(SUM(CASE WHEN status_code >= 400 OR outcome <> 'success' THEN 1 ELSE 0 END), 0)::BIGINT AS errors,
    COALESCE(SUM(cost_micro_usd), 0)::BIGINT AS cost_micro_usd,
    COALESCE(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY latency_ms), 0)::DOUBLE PRECISION AS p95_ms
FROM telemetry_events
WHERE created_at >= $1 AND created_at < $2
GROUP BY 1
ORDER BY requests DESC, 1 ASC
`
	provRows, err := r.pool.Query(ctx, providerSQL, q.From.UTC(), q.To.UTC())
	if err != nil {
		return OverviewResult{}, fmt.Errorf("query provider breakdown: %w", err)
	}
	defer provRows.Close()
	for provRows.Next() {
		var row ProviderBreakdown
		var rowP95 float64
		if err := provRows.Scan(&row.Provider, &row.Requests, &row.Errors, &row.CostMicroUSD, &rowP95); err != nil {
			return OverviewResult{}, fmt.Errorf("scan provider breakdown: %w", err)
		}
		row.CostUSD = MicroUSDToUSD(row.CostMicroUSD)
		row.LatencyP95Ms = int64(math.Round(rowP95))
		res.Breakdowns.ByProvider = append(res.Breakdowns.ByProvider, row)
	}
	if err := provRows.Err(); err != nil {
		return OverviewResult{}, fmt.Errorf("iterate provider breakdown: %w", err)
	}

	// 4. Breakdown by model
	const modelSQL = `
SELECT
    COALESCE(NULLIF(model, ''), 'unknown') AS model,
    COUNT(*)::BIGINT AS requests,
    COALESCE(SUM(CASE WHEN status_code >= 400 OR outcome <> 'success' THEN 1 ELSE 0 END), 0)::BIGINT AS errors,
    COALESCE(SUM(cost_micro_usd), 0)::BIGINT AS cost_micro_usd,
    COALESCE(SUM(total_tokens), 0)::BIGINT AS total_tokens
FROM telemetry_events
WHERE created_at >= $1 AND created_at < $2
GROUP BY 1
ORDER BY requests DESC, 1 ASC
`
	modelRows, err := r.pool.Query(ctx, modelSQL, q.From.UTC(), q.To.UTC())
	if err != nil {
		return OverviewResult{}, fmt.Errorf("query model breakdown: %w", err)
	}
	defer modelRows.Close()
	for modelRows.Next() {
		var row ModelBreakdown
		if err := modelRows.Scan(&row.Model, &row.Requests, &row.Errors, &row.CostMicroUSD, &row.TotalTokens); err != nil {
			return OverviewResult{}, fmt.Errorf("scan model breakdown: %w", err)
		}
		row.CostUSD = MicroUSDToUSD(row.CostMicroUSD)
		res.Breakdowns.ByModel = append(res.Breakdowns.ByModel, row)
	}
	if err := modelRows.Err(); err != nil {
		return OverviewResult{}, fmt.Errorf("iterate model breakdown: %w", err)
	}

	// 5. Breakdown by status
	const statusSQL = `
SELECT
    status_code,
    COUNT(*)::BIGINT AS requests
FROM telemetry_events
WHERE created_at >= $1 AND created_at < $2
GROUP BY status_code
ORDER BY status_code ASC
`
	statusRows, err := r.pool.Query(ctx, statusSQL, q.From.UTC(), q.To.UTC())
	if err != nil {
		return OverviewResult{}, fmt.Errorf("query status breakdown: %w", err)
	}
	defer statusRows.Close()
	for statusRows.Next() {
		var row StatusBreakdown
		if err := statusRows.Scan(&row.StatusCode, &row.Requests); err != nil {
			return OverviewResult{}, fmt.Errorf("scan status breakdown: %w", err)
		}
		row.StatusClass = StatusClassForCode(row.StatusCode)
		res.Breakdowns.ByStatus = append(res.Breakdowns.ByStatus, row)
	}
	if err := statusRows.Err(); err != nil {
		return OverviewResult{}, fmt.Errorf("iterate status breakdown: %w", err)
	}

	// 6. Timeseries buckets
	const tsSQL = `
SELECT
    date_bin($3::interval, created_at, $1::timestamptz) AS bucket,
    COUNT(*)::BIGINT AS requests,
    COALESCE(SUM(CASE WHEN status_code >= 400 OR outcome <> 'success' THEN 1 ELSE 0 END), 0)::BIGINT AS errors,
    COALESCE(SUM(CASE WHEN fallback_count > 0 THEN 1 ELSE 0 END), 0)::BIGINT AS fallbacks,
    COALESCE(SUM(cost_micro_usd), 0)::BIGINT AS cost_micro_usd,
    COALESCE(PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY latency_ms), 0)::DOUBLE PRECISION AS p95_ms,
    COALESCE(SUM(total_tokens), 0)::BIGINT AS total_tokens
FROM telemetry_events
WHERE created_at >= $1 AND created_at < $2
GROUP BY 1
ORDER BY 1 ASC
`
	tsRows, err := r.pool.Query(ctx, tsSQL, q.From.UTC(), q.To.UTC(), postgresBucketInterval(q.BucketInterval))
	if err != nil {
		return OverviewResult{}, fmt.Errorf("query timeseries: %w", err)
	}
	defer tsRows.Close()
	for tsRows.Next() {
		var b TimeseriesBucket
		var bP95 float64
		if err := tsRows.Scan(&b.Timestamp, &b.Requests, &b.Errors, &b.Fallbacks, &b.CostMicroUSD, &bP95, &b.TotalTokens); err != nil {
			return OverviewResult{}, fmt.Errorf("scan timeseries: %w", err)
		}
		b.Timestamp = b.Timestamp.UTC()
		b.CostUSD = MicroUSDToUSD(b.CostMicroUSD)
		b.LatencyP95Ms = int64(math.Round(bP95))
		res.Timeseries = append(res.Timeseries, b)
	}
	if err := tsRows.Err(); err != nil {
		return OverviewResult{}, fmt.Errorf("iterate timeseries: %w", err)
	}

	return res, nil
}

// buildLogsWhere constructs a parameterized WHERE clause for telemetry_events.
func buildLogsWhere(q LogsQuery) (string, []any) {
	var clauses []string
	var args []any
	add := func(cond string, val any) {
		args = append(args, val)
		clauses = append(clauses, fmt.Sprintf(cond, len(args)))
	}

	if q.APIKeyID != "" {
		add("api_key_id = $%d", q.APIKeyID)
	}
	if q.Provider != "" {
		add("provider = $%d", q.Provider)
	}
	if q.Model != "" {
		add("model = $%d", q.Model)
	}
	if q.StatusCode != nil {
		add("status_code = $%d", *q.StatusCode)
	} else if q.StatusClass != "" {
		lo := int(q.StatusClass[0]-'0') * 100
		hi := lo + 99
		args = append(args, lo, hi)
		clauses = append(clauses, fmt.Sprintf("status_code BETWEEN $%d AND $%d", len(args)-1, len(args)))
	}
	if q.PIIAction != "" {
		if q.PIIAction == "none" {
			clauses = append(clauses, "(pii_action = '' OR pii_action = 'none')")
		} else {
			add("pii_action = $%d", q.PIIAction)
		}
	}
	if q.RequestID != "" {
		add("request_id = $%d", q.RequestID)
	}
	if q.From != nil {
		add("created_at >= $%d", q.From.UTC())
	}
	if q.To != nil {
		add("created_at <= $%d", q.To.UTC())
	}

	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

// ListLogs returns paginated privacy-safe telemetry_events rows matching q.
func (r *PostgresReader) ListLogs(ctx context.Context, q LogsQuery) (LogsPage, error) {
	if r == nil || r.pool == nil {
		return LogsPage{}, errors.New("analytics postgres pool is nil")
	}

	whereSQL, args := buildLogsWhere(q)

	var total int64
	countSQL := "SELECT COUNT(*)::BIGINT FROM telemetry_events " + whereSQL
	if err := r.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return LogsPage{}, fmt.Errorf("count telemetry logs: %w", err)
	}

	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	listSQL := fmt.Sprintf(`
SELECT
    event_id,
    request_id,
    created_at,
    tenant_id,
    api_key_id,
    api_key_prefix,
    provider,
    model,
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
FROM telemetry_events
%s
ORDER BY created_at DESC, event_id DESC
LIMIT $%d OFFSET $%d
`, whereSQL, limitArg, offsetArg)

	listArgs := append(append([]any{}, args...), q.Limit, q.Offset)
	rows, err := r.pool.Query(ctx, listSQL, listArgs...)
	if err != nil {
		return LogsPage{}, fmt.Errorf("query telemetry logs: %w", err)
	}
	defer rows.Close()

	entries := make([]LogEntry, 0)
	for rows.Next() {
		var e LogEntry
		var createdAt time.Time
		if err := rows.Scan(
			&e.EventID,
			&e.RequestID,
			&createdAt,
			&e.TenantID,
			&e.APIKeyID,
			&e.APIKeyPrefix,
			&e.Provider,
			&e.Model,
			&e.Stream,
			&e.StatusCode,
			&e.Outcome,
			&e.ErrorType,
			&e.ErrorCode,
			&e.PromptTokens,
			&e.CompletionTokens,
			&e.TotalTokens,
			&e.UsageSource,
			&e.CostMicroUSD,
			&e.LatencyMS,
			&e.TTFTMS,
			&e.FallbackCount,
			&e.SkippedOpenCount,
			&e.PIIAction,
			&e.PIIEntitiesCount,
			&e.PIITypes,
		); err != nil {
			return LogsPage{}, fmt.Errorf("scan telemetry log: %w", err)
		}
		e.Timestamp = createdAt.UTC()
		e.CostUSD = MicroUSDToUSD(e.CostMicroUSD)
		e.FallbackUsed = e.FallbackCount > 0
		if len(e.PIITypes) == 0 {
			e.PIITypes = nil
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return LogsPage{}, fmt.Errorf("iterate telemetry logs: %w", err)
	}

	return LogsPage{
		Data: entries,
		Pagination: LogsPagination{
			Limit:   q.Limit,
			Offset:  q.Offset,
			Total:   total,
			HasMore: int64(q.Offset+len(entries)) < total,
		},
	}, nil
}
