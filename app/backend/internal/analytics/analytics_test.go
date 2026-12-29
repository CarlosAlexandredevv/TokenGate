package analytics

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
)

func TestResolveOverviewQuery(t *testing.T) {
	now := time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC)

	t.Run("default 24h window uses 1h bucket", func(t *testing.T) {
		q, err := ResolveOverviewQuery("", "", "", now)
		if err != nil {
			t.Fatalf("ResolveOverviewQuery: %v", err)
		}
		if q.Preset != "24h" || q.BucketInterval != "1h" || q.BillingMonth != "2026-12" {
			t.Fatalf("unexpected query: %+v", q)
		}
		if q.To.Sub(q.From) != 24*time.Hour {
			t.Fatalf("span = %v, want 24h", q.To.Sub(q.From))
		}
	})

	t.Run("7d uses 6h and 30d uses 1d", func(t *testing.T) {
		q7, err := ResolveOverviewQuery("7d", "", "", now)
		if err != nil || q7.BucketInterval != "6h" {
			t.Fatalf("7d: %+v err=%v", q7, err)
		}
		q30, err := ResolveOverviewQuery("30d", "", "", now)
		if err != nil || q30.BucketInterval != "1d" {
			t.Fatalf("30d: %+v err=%v", q30, err)
		}
	})

	t.Run("rejects invalid window, mixed params, inverted range, and >90d range", func(t *testing.T) {
		cases := [][3]string{
			{"12h", "", ""},
			{"24h", "2026-12-28T00:00:00Z", "2026-12-29T00:00:00Z"},
			{"", "2026-12-28T00:00:00Z", ""},
			{"", "not-a-date", "2026-12-29T00:00:00Z"},
			{"", "2026-12-29T00:00:00Z", "2026-12-28T00:00:00Z"},
			{"", "2026-01-01T00:00:00Z", "2026-12-29T00:00:00Z"},
		}
		for _, tc := range cases {
			if _, err := ResolveOverviewQuery(tc[0], tc[1], tc[2], now); err == nil {
				t.Errorf("expected error for %v, got nil", tc)
			}
		}
	})
}

func TestBuildLogsWhereParameterized(t *testing.T) {
	status200 := 200
	from := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	where, args := buildLogsWhere(LogsQuery{
		APIKeyID:   "key_1",
		Provider:   "openai-primary",
		Model:      "gpt-4o-mini",
		StatusCode: &status200,
		PIIAction:  "redacted",
		RequestID:  "req_abc",
		From:       &from,
		To:         &to,
	})
	if !strings.HasPrefix(where, "WHERE ") || len(args) != 8 {
		t.Fatalf("unexpected where=%q args=%d", where, len(args))
	}
	if strings.Contains(where, "key_1") || strings.Contains(where, "req_abc") {
		t.Fatalf("SQL must be parameterized, got: %s", where)
	}
}

func TestMemoryReaderOverviewAndListLogs(t *testing.T) {
	now := time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC)
	events := []telemetry.Event{
		{
			EventID: "evt_1", RequestID: "req_1", Timestamp: now.Add(-2 * time.Hour),
			TenantID: "acme", APIKeyID: "key_a", Provider: "openai", Model: "gpt-4o-mini",
			StatusCode: 200, Outcome: telemetry.OutcomeSuccess,
			PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150,
			CostMicroUSD: 250000, LatencyMS: 20, PIIAction: "none",
		},
		{
			EventID: "evt_2", RequestID: "req_2", Timestamp: now.Add(-90 * time.Minute),
			TenantID: "acme", APIKeyID: "key_a", Provider: "mock-fallback", Model: "gpt-4o-mini",
			StatusCode: 200, Outcome: telemetry.OutcomeSuccess,
			PromptTokens: 80, CompletionTokens: 20, TotalTokens: 100,
			CostMicroUSD: 50000, LatencyMS: 40, FallbackCount: 1, PIIAction: "redacted", PIIEntitiesCount: 1, PIITypes: []string{"cpf"},
		},
		{
			EventID: "evt_3", RequestID: "req_3", Timestamp: now.Add(-30 * time.Minute),
			TenantID: "acme", APIKeyID: "key_b", Provider: "openai", Model: "gpt-4o",
			StatusCode: 422, Outcome: telemetry.OutcomePIIBlocked,
			ErrorType: "invalid_request_error", ErrorCode: "pii_detected",
			CostMicroUSD: 0, LatencyMS: 5, PIIAction: "blocked", PIIEntitiesCount: 2, PIITypes: []string{"cpf", "email"},
		},
	}
	budgets := []KeyBudgetRecord{
		{BillingMonth: "2026-12", MonthlyBudgetMicroUSD: 2_000_000, SpentMicroUSD: 500_000},
		{BillingMonth: "2026-12", MonthlyBudgetMicroUSD: 3_000_000, SpentMicroUSD: 500_000},
	}

	reader := NewMemoryReader(events, budgets)
	q, _ := ResolveOverviewQuery("24h", "", "", now)
	ov, err := reader.Overview(context.Background(), q)
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if ov.Summary.TotalRequests != 3 || ov.Summary.ErrorCount != 1 || ov.Summary.FallbackCount != 1 {
		t.Fatalf("unexpected summary: %+v", ov.Summary)
	}
	if ov.Summary.TotalCostMicroUSD != 300000 || ov.Summary.TotalTokens != 250 {
		t.Fatalf("unexpected cost/tokens: %+v", ov.Summary)
	}
	if ov.Summary.BudgetSummary.TotalBudgetMicroUSD != 5_000_000 || ov.Summary.BudgetSummary.TotalSpentMicroUSD != 1_000_000 || ov.Summary.BudgetSummary.UtilizationPct != 20.0 {
		t.Fatalf("unexpected budget summary: %+v", ov.Summary.BudgetSummary)
	}
	if len(ov.Breakdowns.ByProvider) != 2 || len(ov.Breakdowns.ByModel) != 2 || len(ov.Breakdowns.ByStatus) != 2 {
		t.Fatalf("unexpected breakdowns: %+v", ov.Breakdowns)
	}
	if len(ov.Timeseries) < 2 {
		t.Fatalf("expected >= 2 timeseries buckets, got %d", len(ov.Timeseries))
	}

	// Filtered & paginated ListLogs
	page, err := reader.ListLogs(context.Background(), LogsQuery{
		Limit:       1,
		Offset:      0,
		StatusClass: "2xx",
	})
	if err != nil {
		t.Fatalf("ListLogs: %v", err)
	}
	if page.Pagination.Total != 2 || !page.Pagination.HasMore || len(page.Data) != 1 || page.Data[0].EventID != "evt_2" {
		t.Fatalf("unexpected logs page: %+v", page)
	}
}
