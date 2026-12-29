package analytics

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultWindow       = "24h"
	MaxWindowDuration   = 90 * 24 * time.Hour
	DefaultLogsLimit    = 50
	MaxLogsLimit        = 200
	MaxLogsOffset       = 100000
	MaxFilterFieldBytes = 128
)

// Reader queries aggregated metrics and privacy-safe request telemetry logs.
type Reader interface {
	Overview(ctx context.Context, query OverviewQuery) (OverviewResult, error)
	ListLogs(ctx context.Context, query LogsQuery) (LogsPage, error)
}

// OverviewQuery holds validated time-window parameters for GET /admin/metrics/overview.
type OverviewQuery struct {
	From           time.Time
	To             time.Time
	Preset         string
	BucketInterval string
	BucketDuration time.Duration
	BillingMonth   string
}

// ResolveOverviewQuery validates window or from/to query parameters against now.
func ResolveOverviewQuery(windowRaw, fromRaw, toRaw string, now time.Time) (OverviewQuery, error) {
	now = now.UTC()
	windowStr := strings.TrimSpace(windowRaw)
	fromStr := strings.TrimSpace(fromRaw)
	toStr := strings.TrimSpace(toRaw)

	if windowStr != "" && (fromStr != "" || toStr != "") {
		return OverviewQuery{}, errors.New("cannot specify both window and from/to parameters")
	}

	var from, to time.Time
	preset := ""

	if fromStr != "" || toStr != "" {
		if fromStr == "" || toStr == "" {
			return OverviewQuery{}, errors.New("both from and to are required when specifying a custom time range")
		}
		var err error
		from, err = time.Parse(time.RFC3339, fromStr)
		if err != nil {
			return OverviewQuery{}, errors.New("from must be a valid RFC3339 timestamp")
		}
		to, err = time.Parse(time.RFC3339, toStr)
		if err != nil {
			return OverviewQuery{}, errors.New("to must be a valid RFC3339 timestamp")
		}
		from = from.UTC()
		to = to.UTC()
		if !to.After(from) {
			return OverviewQuery{}, errors.New("to must be strictly after from")
		}
		if to.Sub(from) > MaxWindowDuration {
			return OverviewQuery{}, errors.New("time range must not exceed 90 days")
		}
	} else {
		if windowStr == "" {
			windowStr = DefaultWindow
		}
		var dur time.Duration
		switch windowStr {
		case "24h":
			dur = 24 * time.Hour
		case "7d":
			dur = 7 * 24 * time.Hour
		case "30d":
			dur = 30 * 24 * time.Hour
		default:
			return OverviewQuery{}, fmt.Errorf("invalid window %q: must be one of 24h, 7d, 30d", windowStr)
		}
		preset = windowStr
		to = now
		from = now.Add(-dur)
	}

	interval, bucketDur := selectBucketInterval(to.Sub(from))
	return OverviewQuery{
		From:           from,
		To:             to,
		Preset:         preset,
		BucketInterval: interval,
		BucketDuration: bucketDur,
		BillingMonth:   to.UTC().Format("2006-01"),
	}, nil
}

func selectBucketInterval(span time.Duration) (string, time.Duration) {
	switch {
	case span <= 48*time.Hour:
		return "1h", time.Hour
	case span <= 14*24*time.Hour:
		return "6h", 6 * time.Hour
	default:
		return "1d", 24 * time.Hour
	}
}

// OverviewResult is the JSON response payload for GET /admin/metrics/overview.
type OverviewResult struct {
	Window     OverviewWindow     `json:"window"`
	Summary    OverviewSummary    `json:"summary"`
	Breakdowns OverviewBreakdowns `json:"breakdowns"`
	Timeseries []TimeseriesBucket `json:"timeseries"`
}

type OverviewWindow struct {
	From           time.Time `json:"from"`
	To             time.Time `json:"to"`
	Preset         string    `json:"preset,omitempty"`
	BucketInterval string    `json:"bucket_interval"`
}

type OverviewSummary struct {
	TotalRequests     int64         `json:"total_requests"`
	ErrorCount        int64         `json:"error_count"`
	FallbackCount     int64         `json:"fallback_count"`
	ErrorRate         float64       `json:"error_rate"`
	FallbackRate      float64       `json:"fallback_rate"`
	TotalCostMicroUSD int64         `json:"total_cost_micro_usd"`
	TotalCostUSD      float64       `json:"total_cost_usd"`
	LatencyP50Ms      int64         `json:"latency_p50_ms"`
	LatencyP95Ms      int64         `json:"latency_p95_ms"`
	PromptTokens      int64         `json:"prompt_tokens"`
	CompletionTokens  int64         `json:"completion_tokens"`
	TotalTokens       int64         `json:"total_tokens"`
	BudgetSummary     BudgetSummary `json:"budget_summary"`
}

type BudgetSummary struct {
	BillingMonth         string  `json:"billing_month"`
	ActiveKeysWithBudget int64   `json:"active_keys_with_budget"`
	TotalBudgetMicroUSD  int64   `json:"total_budget_micro_usd"`
	TotalBudgetUSD       float64 `json:"total_budget_usd"`
	TotalSpentMicroUSD   int64   `json:"total_spent_micro_usd"`
	TotalSpentUSD        float64 `json:"total_spent_usd"`
	UtilizationPct       float64 `json:"utilization_pct"`
}

type OverviewBreakdowns struct {
	ByProvider []ProviderBreakdown `json:"by_provider"`
	ByModel    []ModelBreakdown    `json:"by_model"`
	ByStatus   []StatusBreakdown   `json:"by_status"`
}

type ProviderBreakdown struct {
	Provider     string  `json:"provider"`
	Requests     int64   `json:"requests"`
	Errors       int64   `json:"errors"`
	CostMicroUSD int64   `json:"cost_micro_usd"`
	CostUSD      float64 `json:"cost_usd"`
	LatencyP95Ms int64   `json:"latency_p95_ms"`
}

type ModelBreakdown struct {
	Model        string  `json:"model"`
	Requests     int64   `json:"requests"`
	Errors       int64   `json:"errors"`
	CostMicroUSD int64   `json:"cost_micro_usd"`
	CostUSD      float64 `json:"cost_usd"`
	TotalTokens  int64   `json:"total_tokens"`
}

type StatusBreakdown struct {
	StatusCode  int    `json:"status_code"`
	StatusClass string `json:"status_class"`
	Requests    int64  `json:"requests"`
}

type TimeseriesBucket struct {
	Timestamp    time.Time `json:"timestamp"`
	Requests     int64     `json:"requests"`
	Errors       int64     `json:"errors"`
	Fallbacks    int64     `json:"fallbacks"`
	CostMicroUSD int64     `json:"cost_micro_usd"`
	CostUSD      float64   `json:"cost_usd"`
	LatencyP95Ms int64     `json:"latency_p95_ms"`
	TotalTokens  int64     `json:"total_tokens"`
}

// LogsQuery holds validated filter and pagination parameters for GET /admin/logs.
type LogsQuery struct {
	Limit       int
	Offset      int
	APIKeyID    string
	Provider    string
	Model       string
	StatusCode  *int
	StatusClass string // "2xx", "4xx", "5xx"
	PIIAction   string // "none", "off", "block", "redact"
	RequestID   string
	From        *time.Time
	To          *time.Time
}

// LogsPage is the paginated response for GET /admin/logs.
type LogsPage struct {
	Data       []LogEntry     `json:"data"`
	Pagination LogsPagination `json:"pagination"`
}

type LogsPagination struct {
	Limit   int   `json:"limit"`
	Offset  int   `json:"offset"`
	Total   int64 `json:"total"`
	HasMore bool  `json:"has_more"`
}

// LogEntry is a strictly privacy-safe view of a telemetry_events row.
// It intentionally has no fields for raw prompts, completions, API keys, or raw PII values.
type LogEntry struct {
	EventID          string    `json:"event_id"`
	RequestID        string    `json:"request_id"`
	Timestamp        time.Time `json:"timestamp"`
	TenantID         string    `json:"tenant_id"`
	APIKeyID         string    `json:"api_key_id"`
	APIKeyPrefix     string    `json:"api_key_prefix,omitempty"`
	Provider         string    `json:"provider"`
	Model            string    `json:"model"`
	Stream           bool      `json:"stream"`
	StatusCode       int       `json:"status_code"`
	Outcome          string    `json:"outcome"`
	ErrorType        string    `json:"error_type,omitempty"`
	ErrorCode        string    `json:"error_code,omitempty"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	TotalTokens      int       `json:"total_tokens"`
	UsageSource      string    `json:"usage_source,omitempty"`
	CostMicroUSD     int64     `json:"cost_micro_usd"`
	CostUSD          float64   `json:"cost_usd"`
	LatencyMS        int64     `json:"latency_ms"`
	TTFTMS           *int64    `json:"ttft_ms,omitempty"`
	FallbackUsed     bool      `json:"fallback_used"`
	FallbackCount    int       `json:"fallback_count"`
	SkippedOpenCount int       `json:"skipped_open_count"`
	PIIAction        string    `json:"pii_action,omitempty"`
	PIIEntitiesCount int       `json:"pii_entities_count"`
	PIITypes         []string  `json:"pii_types,omitempty"`
}

// ParseStatusFilter parses either an HTTP status code (100..599) or a status class (2xx, 4xx, 5xx).
func ParseStatusFilter(raw string) (*int, string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return nil, "", nil
	}
	switch s {
	case "2xx", "3xx", "4xx", "5xx":
		return nil, s, nil
	}
	code, err := strconv.Atoi(s)
	if err != nil || code < 100 || code > 599 {
		return nil, "", fmt.Errorf("invalid status %q: must be an HTTP status code (100-599) or class (2xx, 4xx, 5xx)", raw)
	}
	return &code, "", nil
}

// ParsePIIActionFilter validates and normalizes pii_action filter values.
func ParsePIIActionFilter(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", nil
	}
	switch s {
	case "none", "off":
		return s, nil
	case "block", "blocked":
		return "blocked", nil
	case "redact", "redacted":
		return "redacted", nil
	default:
		return "", fmt.Errorf("invalid pii_action %q: must be one of none, off, blocked, redacted", raw)
	}
}

// StatusClassForCode returns "2xx", "4xx", "5xx", etc.
func StatusClassForCode(code int) string {
	if code < 100 || code > 599 {
		return "other"
	}
	return fmt.Sprintf("%dxx", code/100)
}

// MicroUSDToUSD converts integer microdollars to USD rounded to 6 decimal places.
func MicroUSDToUSD(micro int64) float64 {
	return math.Round(float64(micro)) / 1_000_000.0
}

func roundRate(num, denom int64) float64 {
	if denom <= 0 {
		return 0
	}
	return math.Round((float64(num)/float64(denom))*10000) / 10000
}

func roundPct(num, denom int64) float64 {
	if denom <= 0 {
		return 0
	}
	return math.Round((float64(num)/float64(denom))*10000) / 100
}
