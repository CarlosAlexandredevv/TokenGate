package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/budget"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/handler"
	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/CarlosAlexandredevv/TokenGate/internal/pii"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// benchserver runs the real TokenGate HTTP handler stack (auth, PII guardrail,
// RPM/TPM rate limiter, atomic budget enforcer, circuit breaker, fallback executor,
// and Mock Provider) against an in-process miniredis instance so k6 load benchmarks
// can be executed locally without Docker.
func main() {
	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("benchserver stopped with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	addr := envOr("BENCH_ADDR", "127.0.0.1:18080")
	rawKey := envOr("BENCH_API_KEY", "sk-gw-bench-local-key")
	piiPolicy := envOr("PII_POLICY", pii.PolicyRedact)
	mockLatencyMS := envIntOr("MOCK_LATENCY_MS", 0)
	logLevel := parseLogLevel(envOr("LOG_LEVEL", "warn"))

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)

	mr, err := miniredis.Run()
	if err != nil {
		return err
	}
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{
		Addr:         mr.Addr(),
		PoolSize:     64,
		DialTimeout:  1 * time.Second,
		ReadTimeout:  500 * time.Millisecond,
		WriteTimeout: 500 * time.Millisecond,
	})
	defer func() { _ = rdb.Close() }()

	rl, err := ratelimit.NewRedisLimiter(rdb, ratelimit.Config{})
	if err != nil {
		return err
	}

	usageStore := &memUsageStore{rows: make(map[string]budget.UsageRecord)}
	price := budget.Price{InputMicroUSDPer1M: 150_000, OutputMicroUSDPer1M: 600_000}
	pricingStore := &memPricingStore{data: map[string]budget.Price{"gpt-4o-mini": price}}
	pCache := budget.NewPricingCache(pricingStore, budget.PricingConfig{Fallback: price})
	enforcer, err := budget.NewRedisEnforcer(rdb, usageStore, pCache, budget.Config{})
	if err != nil {
		return err
	}

	br, err := breaker.NewRedisBreaker(rdb, breaker.Config{
		FailureThreshold:  5,
		Cooldown:          30 * time.Second,
		HalfOpenMaxProbes: 1,
		ProbeLease:        20 * time.Second,
	})
	if err != nil {
		return err
	}

	mockProv := provider.NewMock(provider.MockConfig{
		Name:    "mock",
		Latency: time.Duration(mockLatencyMS) * time.Millisecond,
	})
	exec, err := fallback.New(fallback.Config{
		AttemptTimeout: 5 * time.Second,
		Observability:  observability.Noop(),
	}, []provider.Provider{mockProv}, br)
	if err != nil {
		return err
	}

	rpm := 10_000_000
	tpm := 1_000_000_000
	monthlyBudget := int64(1_000_000_000_000)
	prefix := rawKey
	if len(prefix) > apikey.KeyDisplayPrefix {
		prefix = prefix[:apikey.KeyDisplayPrefix]
	}

	keyStore := &memKeyStore{
		byHash: map[string]apikey.Record{
			apikey.Hash(rawKey): {
				ID:                    "key-bench-1",
				TenantID:              "tenant-bench",
				Name:                  "local-k6-bench",
				KeyPrefix:             prefix,
				KeyHash:               apikey.Hash(rawKey),
				AllowedModels:         []string{"gpt-4o-mini"},
				RPMLimit:              &rpm,
				TPMLimit:              &tpm,
				MonthlyBudgetMicroUSD: &monthlyBudget,
				PIIPolicy:             &piiPolicy,
				Status:                apikey.StatusActive,
				CreatedAt:             time.Now().UTC(),
			},
		},
	}

	mux := handler.NewMux(
		exec,
		keyStore,
		"bench-admin-key",
		handler.WithRateLimiter(rl, ratelimit.Limits{}),
		handler.WithBudgetEnforcer(enforcer, budget.Defaults{}),
		handler.WithDefaultPIIPolicy(piiPolicy),
	)

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Warn("tokengate benchserver listening", "addr", addr, "pii_policy", piiPolicy, "mock_latency_ms", mockLatencyMS)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		return err
	case <-sigCh:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
}

func envOr(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}

func envIntOr(k string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return n
		}
	}
	return fallback
}

func parseLogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "error":
		return slog.LevelError
	default:
		return slog.LevelWarn
	}
}

type memKeyStore struct {
	mu     sync.RWMutex
	byHash map[string]apikey.Record
}

func (s *memKeyStore) Create(_ context.Context, rec apikey.Record) (apikey.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byHash[rec.KeyHash] = rec
	return rec, nil
}

func (s *memKeyStore) GetByHash(_ context.Context, hash string) (apikey.Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.byHash[hash]
	if !ok {
		return apikey.Record{}, apikey.ErrNotFound
	}
	return rec, nil
}

func (s *memKeyStore) List(_ context.Context, _ string) ([]apikey.Record, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]apikey.Record, 0, len(s.byHash))
	for _, r := range s.byHash {
		out = append(out, r)
	}
	return out, nil
}

func (s *memKeyStore) Revoke(_ context.Context, _ string, _ time.Time) (apikey.Record, error) {
	return apikey.Record{}, apikey.ErrNotFound
}

type memUsageStore struct {
	mu   sync.Mutex
	rows map[string]budget.UsageRecord
}

func (s *memUsageStore) GetUsage(_ context.Context, keyID, billingMonth string) (budget.UsageRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rows[keyID+":"+billingMonth], nil
}

func (s *memUsageStore) AddUsage(_ context.Context, keyID, billingMonth string, delta int64, softAlertedAt *time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := keyID + ":" + billingMonth
	rec := s.rows[k]
	rec.SpentMicroUSD += delta
	if rec.SoftLimitAlertedAt == nil && softAlertedAt != nil {
		t := softAlertedAt.UTC()
		rec.SoftLimitAlertedAt = &t
	}
	s.rows[k] = rec
	return nil
}

type memPricingStore struct {
	data map[string]budget.Price
}

func (s *memPricingStore) ListActivePrices(_ context.Context, _ time.Time) (map[string]budget.Price, error) {
	return s.data, nil
}
