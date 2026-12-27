package handler

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/budget"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type stubUsageStore struct {
	mu          sync.Mutex
	rows        map[string]budget.UsageRecord
	getErr      error
	addErr      error
	addCalls    atomic.Int32
	lastAlerted *time.Time
}

func newStubUsageStore() *stubUsageStore {
	return &stubUsageStore{rows: make(map[string]budget.UsageRecord)}
}

func (s *stubUsageStore) GetUsage(_ context.Context, keyID, billingMonth string) (budget.UsageRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return budget.UsageRecord{}, s.getErr
	}
	return s.rows[keyID+":"+billingMonth], nil
}

func (s *stubUsageStore) AddUsage(_ context.Context, keyID, billingMonth string, delta int64, softAlertedAt *time.Time) error {
	s.addCalls.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addErr != nil {
		return s.addErr
	}
	k := keyID + ":" + billingMonth
	rec := s.rows[k]
	rec.SpentMicroUSD += delta
	if rec.SoftLimitAlertedAt == nil && softAlertedAt != nil {
		t := softAlertedAt.UTC()
		rec.SoftLimitAlertedAt = &t
		s.lastAlerted = &t
	}
	s.rows[k] = rec
	return nil
}

type stubPricingStore struct {
	data map[string]budget.Price
}

func (s *stubPricingStore) ListActivePrices(_ context.Context, _ time.Time) (map[string]budget.Price, error) {
	return s.data, nil
}

type budgetCountingProvider struct {
	name  string
	calls atomic.Int32
	resp  provider.ChatResponse
	err   error
}

func (p *budgetCountingProvider) Name() string { return p.name }
func (p *budgetCountingProvider) ChatCompletion(_ context.Context, _ provider.ChatRequest) (provider.ChatResponse, error) {
	p.calls.Add(1)
	if p.err != nil {
		return provider.ChatResponse{}, p.err
	}
	return p.resp, nil
}

func newBudgetChatReq(body, auth string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	return req
}

func newBudgetTestEnv(t *testing.T, capMicro int64, price budget.Price, prov provider.Provider, usage *stubUsageStore, clock func() time.Time) (*http.ServeMux, *miniredis.Miniredis, string) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	rl, err := ratelimit.NewRedisLimiter(rdb, ratelimit.Config{Clock: clock})
	if err != nil {
		t.Fatalf("NewRedisLimiter: %v", err)
	}
	cache := budget.NewPricingCache(&stubPricingStore{data: map[string]budget.Price{"gpt-4o-mini": price}}, budget.PricingConfig{
		Fallback: price,
		Clock:    clock,
	})
	enf, err := budget.NewRedisEnforcer(rdb, usage, cache, budget.Config{Clock: clock})
	if err != nil {
		t.Fatalf("NewRedisEnforcer: %v", err)
	}

	plain := "sk-gw-budget-test-key-0123456789abcdefghijk"
	rec := apikey.Record{
		ID:                    "k-bud",
		TenantID:              "tenant-b",
		Name:                  "budget-key",
		KeyPrefix:             plain[:12],
		KeyHash:               apikey.Hash(plain),
		AllowedModels:         []string{"gpt-4o-mini"},
		Status:                apikey.StatusActive,
		CreatedAt:             clock(),
		MonthlyBudgetMicroUSD: &capMicro,
	}
	keys := newMemoryKeyStore(rec)
	mux := NewMux(
		newTestExecutor(t, prov),
		keys,
		testAdminKey,
		WithClock(clock),
		WithRateLimiter(rl, ratelimit.Limits{RPM: 1, TPM: 10000}),
		WithBudgetEnforcer(enf, budget.Defaults{}),
	)
	return mux, mr, plain
}

func TestBUD09BUD10BUD15BudgetPreFlight(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	t.Run("BUD-09 returns 402 budget_exceeded without calling upstream and refunds TPM", func(t *testing.T) {
		prov := &budgetCountingProvider{name: "primary", resp: provider.ChatResponse{Model: "gpt-4o-mini"}}
		usage := newStubUsageStore()
		usage.rows["k-bud:2026-12"] = budget.UsageRecord{SpentMicroUSD: 100}
		// Price $1/token-ish: 1_000_000 microUSD per 1M -> prompt estimate >= 1 microUSD
		mux, mr, plain := newBudgetTestEnv(t, 100, budget.Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 1_000_000}, prov, usage, func() time.Time { return now })

		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newBudgetChatReq(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hello"}]}`, "Bearer "+plain))
		if rr.Code != http.StatusPaymentRequired {
			t.Fatalf("status = %d, want 402; body=%s", rr.Code, rr.Body.String())
		}
		assertErrorEnvelope(t, rr, "insufficient_quota", "budget_exceeded")
		if rr.Header().Get("X-Budget-Limit-Micro-USD") != "100" || rr.Header().Get("X-Budget-Remaining-Micro-USD") != "0" || rr.Header().Get("X-Budget-Billing-Month") != "2026-12" {
			t.Errorf("unexpected budget headers: limit=%q rem=%q month=%q",
				rr.Header().Get("X-Budget-Limit-Micro-USD"),
				rr.Header().Get("X-Budget-Remaining-Micro-USD"),
				rr.Header().Get("X-Budget-Billing-Month"))
		}
		if prov.calls.Load() != 0 {
			t.Errorf("upstream calls = %d, want 0", prov.calls.Load())
		}
		// Rate limiter TPM must be refunded on 402.
		if rem := rr.Header().Get("X-RateLimit-Remaining-Tokens"); rem != "10000" {
			t.Errorf("X-RateLimit-Remaining-Tokens = %q, want 10000 (refunded)", rem)
		}
		if got := mr.HGet("budget:k-bud:2026-12", "spent_micro_usd"); got != "100" {
			t.Errorf("redis spent_micro_usd = %q, want 100 (unchanged)", got)
		}
	})

	t.Run("BUD-10 401, 400, 413, 403, and 429 never debit budget", func(t *testing.T) {
		prov := &budgetCountingProvider{name: "primary", resp: provider.ChatResponse{Model: "gpt-4o-mini"}}
		usage := newStubUsageStore()
		mux, mr, plain := newBudgetTestEnv(t, 1000, budget.Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 1_000_000}, prov, usage, func() time.Time { return now })

		// 401
		rr401 := httptest.NewRecorder()
		mux.ServeHTTP(rr401, newBudgetChatReq(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`, "Bearer invalid"))
		if rr401.Code != http.StatusUnauthorized {
			t.Fatalf("401 status = %d", rr401.Code)
		}
		// 400
		rr400 := httptest.NewRecorder()
		mux.ServeHTTP(rr400, newBudgetChatReq(`{"model":"gpt-4o-mini","messages":[]}`, "Bearer "+plain))
		if rr400.Code != http.StatusBadRequest {
			t.Fatalf("400 status = %d", rr400.Code)
		}
		// 413
		rr413 := httptest.NewRecorder()
		big := `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"` + strings.Repeat("a", maxRequestBodyBytes) + `"}]}`
		mux.ServeHTTP(rr413, newBudgetChatReq(big, "Bearer "+plain))
		if rr413.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("413 status = %d", rr413.Code)
		}
		// 403
		rr403 := httptest.NewRecorder()
		mux.ServeHTTP(rr403, newBudgetChatReq(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`, "Bearer "+plain))
		if rr403.Code != http.StatusForbidden {
			t.Fatalf("403 status = %d", rr403.Code)
		}
		if mr.Exists("budget:k-bud:2026-12") {
			t.Fatal("budget hash must not exist after 401/400/413/403")
		}

		// Consume the 1 RPM slot with a valid request, then hit 429 and confirm spent stays unchanged.
		rrOK := httptest.NewRecorder()
		mux.ServeHTTP(rrOK, newBudgetChatReq(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`, "Bearer "+plain))
		if rrOK.Code != http.StatusOK {
			t.Fatalf("first ok status = %d", rrOK.Code)
		}
		spentBefore429 := mr.HGet("budget:k-bud:2026-12", "spent_micro_usd")
		rr429 := httptest.NewRecorder()
		mux.ServeHTTP(rr429, newBudgetChatReq(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`, "Bearer "+plain))
		if rr429.Code != http.StatusTooManyRequests {
			t.Fatalf("429 status = %d", rr429.Code)
		}
		if got := mr.HGet("budget:k-bud:2026-12", "spent_micro_usd"); got != spentBefore429 {
			t.Errorf("429 changed spent_micro_usd from %q to %q", spentBefore429, got)
		}
	})

	t.Run("BUD-15 fails closed with 503 budget_unavailable when Redis fails without leaking secret or prompt", func(t *testing.T) {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
		defer slog.SetDefault(prev)

		prov := &budgetCountingProvider{name: "primary", resp: provider.ChatResponse{Model: "gpt-4o-mini"}}
		usage := newStubUsageStore()
		mux, mr, plain := newBudgetTestEnv(t, 1000, budget.Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 1_000_000}, prov, usage, func() time.Time { return now })
		mr.Close()

		secretPrompt := "SECRET_PROMPT_DO_NOT_LOG"
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newBudgetChatReq(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"`+secretPrompt+`"}]}`, "Bearer "+plain))
		if rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", rr.Code, rr.Body.String())
		}
		assertErrorEnvelope(t, rr, "server_error", "budget_unavailable")
		if prov.calls.Load() != 0 {
			t.Errorf("upstream calls = %d, want 0 on fail-closed 503", prov.calls.Load())
		}
		logs := buf.String()
		if strings.Contains(logs, plain) || strings.Contains(logs, secretPrompt) {
			t.Errorf("logs leaked api key or prompt: %s", logs)
		}
	})
}
