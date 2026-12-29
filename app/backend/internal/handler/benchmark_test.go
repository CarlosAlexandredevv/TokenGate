package handler

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/budget"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/pii"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func setupBenchmarkMux(b *testing.B) (*http.ServeMux, string) {
	b.Helper()

	origLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.Cleanup(func() { slog.SetDefault(origLogger) })

	mr, err := miniredis.Run()
	if err != nil {
		b.Fatalf("miniredis.Run: %v", err)
	}
	b.Cleanup(mr.Close)

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	b.Cleanup(func() { _ = rdb.Close() })

	rl, err := ratelimit.NewRedisLimiter(rdb, ratelimit.Config{})
	if err != nil {
		b.Fatalf("NewRedisLimiter: %v", err)
	}
	usageStore := newStubUsageStore()
	price := budget.Price{InputMicroUSDPer1M: 150_000, OutputMicroUSDPer1M: 600_000}
	pricingStore := &stubPricingStore{data: map[string]budget.Price{"gpt-4o-mini": price}}
	pCache := budget.NewPricingCache(pricingStore, budget.PricingConfig{Fallback: price})
	enforcer, err := budget.NewRedisEnforcer(rdb, usageStore, pCache, budget.Config{})
	if err != nil {
		b.Fatalf("NewRedisEnforcer: %v", err)
	}
	br, err := breaker.NewRedisBreaker(rdb, breaker.Config{
		FailureThreshold:  5,
		Cooldown:          30 * time.Second,
		HalfOpenMaxProbes: 1,
		ProbeLease:        20 * time.Second,
	})
	if err != nil {
		b.Fatalf("NewRedisBreaker: %v", err)
	}

	exec, err := fallback.New(
		fallback.Config{AttemptTimeout: 5 * time.Second},
		[]provider.Provider{provider.NewMock(provider.MockConfig{Name: "mock"})},
		br,
	)
	if err != nil {
		b.Fatalf("fallback.New: %v", err)
	}

	rawKey := "sk-gw-go-microbenchmark-key"
	rpm := 10_000_000
	tpm := 1_000_000_000
	monthly := int64(1_000_000_000_000)
	policy := pii.PolicyRedact
	ks := newMemoryKeyStore(apikey.Record{
		ID:                    "key-bench-go",
		TenantID:              "tenant-bench",
		Name:                  "go-bench",
		KeyPrefix:             rawKey[:apikey.KeyDisplayPrefix],
		KeyHash:               apikey.Hash(rawKey),
		AllowedModels:         []string{"gpt-4o-mini"},
		RPMLimit:              &rpm,
		TPMLimit:              &tpm,
		MonthlyBudgetMicroUSD: &monthly,
		PIIPolicy:             &policy,
		Status:                apikey.StatusActive,
		CreatedAt:             time.Now().UTC(),
	})

	mux := NewMux(
		exec, ks, "admin-secret",
		WithRateLimiter(rl, ratelimit.Limits{}),
		WithBudgetEnforcer(enforcer, budget.Defaults{}),
		WithDefaultPIIPolicy(pii.PolicyRedact),
	)
	return mux, rawKey
}

func BenchmarkChatCompletionsNonStreaming(b *testing.B) {
	mux, rawKey := setupBenchmarkMux(b)
	const body = `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Hello TokenGate benchmark"}]}`

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+rawKey)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			b.Fatalf("unexpected status %d: %s", rr.Code, rr.Body.String())
		}
	}
}

func BenchmarkChatCompletionsSSEStreaming(b *testing.B) {
	mux, rawKey := setupBenchmarkMux(b)
	const body = `{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"Hello TokenGate SSE benchmark"}]}`

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+rawKey)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			b.Fatalf("unexpected status %d: %s", rr.Code, rr.Body.String())
		}
	}
}
