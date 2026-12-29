package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type toggleProvider struct {
	name    string
	failing atomic.Bool
	calls   atomic.Int32
}

func (p *toggleProvider) Name() string { return p.name }

func (p *toggleProvider) ChatCompletion(_ context.Context, req provider.ChatRequest) (provider.ChatResponse, error) {
	p.calls.Add(1)
	if p.failing.Load() {
		return provider.ChatResponse{}, &provider.Error{
			StatusCode: http.StatusServiceUnavailable,
			Type:       "server_error",
			Code:       "provider_unavailable",
			Message:    "simulated primary outage",
		}
	}
	return provider.ChatResponse{
		ID:      "chatcmpl-" + p.name,
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   req.Model,
		Choices: []provider.Choice{{
			Index:        0,
			Message:      provider.Message{Role: "assistant", Content: "ok from " + p.name},
			FinishReason: "stop",
		}},
		Usage: provider.Usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
	}, nil
}

type recordingStreamProvider struct {
	name string
	mu   sync.Mutex
	reqs []provider.ChatRequest
}

func (p *recordingStreamProvider) Name() string { return p.name }

func (p *recordingStreamProvider) record(req provider.ChatRequest) {
	p.mu.Lock()
	defer p.mu.Unlock()
	msgs := make([]provider.Message, len(req.Messages))
	copy(msgs, req.Messages)
	req.Messages = msgs
	p.reqs = append(p.reqs, req)
}

func (p *recordingStreamProvider) Recorded() []provider.ChatRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]provider.ChatRequest, len(p.reqs))
	copy(out, p.reqs)
	return out
}

func (p *recordingStreamProvider) ChatCompletion(_ context.Context, req provider.ChatRequest) (provider.ChatResponse, error) {
	p.record(req)
	return provider.ChatResponse{
		ID:      "chatcmpl-rec",
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   req.Model,
		Choices: []provider.Choice{{
			Index:        0,
			Message:      provider.Message{Role: "assistant", Content: "sanitized reply"},
			FinishReason: "stop",
		}},
		Usage: provider.Usage{PromptTokens: 20, CompletionTokens: 4, TotalTokens: 24},
	}, nil
}

func (p *recordingStreamProvider) ChatCompletionStream(_ context.Context, req provider.ChatRequest) (provider.Stream, error) {
	p.record(req)
	stop := "stop"
	chunks := []provider.StreamChunk{
		{
			ID:      "chatcmpl-rec-stream",
			Object:  "chat.completion.chunk",
			Created: time.Now().Unix(),
			Model:   req.Model,
			Choices: []provider.StreamChoice{{Index: 0, Delta: provider.StreamDelta{Role: "assistant"}}},
		},
		{
			ID:      "chatcmpl-rec-stream",
			Object:  "chat.completion.chunk",
			Created: time.Now().Unix(),
			Model:   req.Model,
			Choices: []provider.StreamChoice{{Index: 0, Delta: provider.StreamDelta{Content: "sanitized stream reply"}}},
		},
		{
			ID:      "chatcmpl-rec-stream",
			Object:  "chat.completion.chunk",
			Created: time.Now().Unix(),
			Model:   req.Model,
			Choices: []provider.StreamChoice{{Index: 0, Delta: provider.StreamDelta{}, FinishReason: &stop}},
			Usage:   &provider.Usage{PromptTokens: 20, CompletionTokens: 5, TotalTokens: 25},
		},
	}
	return &sliceStream{chunks: chunks}, nil
}

type sliceStream struct {
	chunks []provider.StreamChunk
	idx    int
}

func (s *sliceStream) Next(_ context.Context) (provider.StreamChunk, error) {
	if s.idx >= len(s.chunks) {
		return provider.StreamChunk{}, io.EOF
	}
	c := s.chunks[s.idx]
	s.idx++
	return c, nil
}

func (s *sliceStream) Close() error { return nil }

// TestBENCH01ConcurrentAtomicBudgetZeroOverspend launches 64 synchronized goroutines
// against a tight monthly microdollar budget via miniredis and the real Lua budget script,
// proving zero overspend (spent_micro_usd <= limit_micro_usd) and exact 200/402 split.
func TestBENCH01ConcurrentAtomicBudgetZeroOverspend(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	fixedNow := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	usageStore := newStubUsageStore()
	price := budget.Price{
		InputMicroUSDPer1M:  1_000_000, // $1.00 / 1M prompt tokens -> 1 microUSD per prompt token
		OutputMicroUSDPer1M: 1_000_000, // $1.00 / 1M completion tokens -> 1 microUSD per completion token
	}
	pricingStore := &stubPricingStore{data: map[string]budget.Price{"gpt-4o-mini": price}}
	pCache := budget.NewPricingCache(pricingStore, budget.PricingConfig{Fallback: price})

	enforcer, err := budget.NewRedisEnforcer(rdb, usageStore, pCache, budget.Config{
		Clock: func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewRedisEnforcer: %v", err)
	}

	const (
		totalRequests = 64
		expectedAdmit = 10
		modelName     = "gpt-4o-mini"
		promptContent = "concurrent budget atomicity stress payload"
		rawKey        = "sk-gw-bench01-budget-concurrency-key"
	)

	// Compute exact pre-flight reservation cost so each request reserves and settles
	// the same integer microdollar amount, making admission count 100% deterministic.
	estTokens := ratelimit.EstimatePromptTokens([]provider.Message{{Role: "user", Content: promptContent}})
	perReqCost := budget.CalculateCostMicroUSD(estTokens, 0, price)
	if perReqCost <= 0 {
		t.Fatalf("expected positive perReqCost, got %d", perReqCost)
	}
	limitMicroUSD := perReqCost * expectedAdmit

	// Provider returns exact PromptTokens == estTokens and CompletionTokens == 0 so
	// actual settled cost equals reserved cost (perReqCost), keeping admission exact.
	prov := &budgetCountingProvider{
		name: "mock-budget",
		resp: provider.ChatResponse{
			ID:      "chatcmpl-budget",
			Object:  "chat.completion",
			Model:   modelName,
			Choices: []provider.Choice{{Index: 0, Message: provider.Message{Role: "assistant", Content: "ok"}, FinishReason: "stop"}},
			Usage:   provider.Usage{PromptTokens: estTokens, CompletionTokens: 0, TotalTokens: estTokens},
		},
	}

	exec, err := fallback.New(fallback.Config{AttemptTimeout: 2 * time.Second}, []provider.Provider{prov}, nil)
	if err != nil {
		t.Fatalf("fallback.New: %v", err)
	}

	limitCopy := limitMicroUSD
	ks := newMemoryKeyStore(apikey.Record{
		ID:                    "key-bench01",
		TenantID:              "tenant-bench",
		Name:                  "budget-stress",
		KeyPrefix:             rawKey[:apikey.KeyDisplayPrefix],
		KeyHash:               apikey.Hash(rawKey),
		AllowedModels:         []string{modelName},
		MonthlyBudgetMicroUSD: &limitCopy,
		Status:                apikey.StatusActive,
		CreatedAt:             fixedNow,
	})

	mux := NewMux(exec, ks, "admin-secret", WithBudgetEnforcer(enforcer, budget.Defaults{}))
	body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":%q}]}`, modelName, promptContent)

	start := make(chan struct{})
	var wg sync.WaitGroup
	var accepted, rejected402, unexpected atomic.Int32

	for i := 0; i < totalRequests; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+rawKey)
			req.Header.Set("X-Request-Id", fmt.Sprintf("req-budget-%d", idx))
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, req)

			switch rr.Code {
			case http.StatusOK:
				accepted.Add(1)
			case http.StatusPaymentRequired:
				var env errorEnvelope
				if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || env.Error.Code != "budget_exceeded" {
					unexpected.Add(1)
					return
				}
				rejected402.Add(1)
			default:
				unexpected.Add(1)
			}
		}(i)
	}

	close(start)
	wg.Wait()

	if unexpected.Load() != 0 {
		t.Fatalf("unexpected responses: %d (accepted=%d, rejected402=%d)", unexpected.Load(), accepted.Load(), rejected402.Load())
	}
	if accepted.Load() != expectedAdmit {
		t.Fatalf("accepted = %d, want %d (rejected402=%d)", accepted.Load(), expectedAdmit, rejected402.Load())
	}
	if rejected402.Load() != totalRequests-expectedAdmit {
		t.Fatalf("rejected402 = %d, want %d", rejected402.Load(), totalRequests-expectedAdmit)
	}
	if prov.calls.Load() != expectedAdmit {
		t.Fatalf("upstream calls = %d, want %d", prov.calls.Load(), expectedAdmit)
	}

	// Verify Redis and persistent usage store both have zero overspend.
	billingMonth := fixedNow.Format("2006-01")
	usageRec, err := usageStore.GetUsage(context.Background(), "key-bench01", billingMonth)
	if err != nil {
		t.Fatalf("GetUsage: %v", err)
	}
	if usageRec.SpentMicroUSD > limitMicroUSD {
		t.Fatalf("OVERSPEND in usage store: spent=%d > limit=%d", usageRec.SpentMicroUSD, limitMicroUSD)
	}
	if usageRec.SpentMicroUSD != limitMicroUSD {
		t.Fatalf("reconciled spent = %d, want exact %d", usageRec.SpentMicroUSD, limitMicroUSD)
	}

	redisSpentStr, err := rdb.HGet(context.Background(), "budget:key-bench01:"+billingMonth, "spent_micro_usd").Result()
	if err != nil {
		t.Fatalf("redis HGet spent_micro_usd: %v", err)
	}
	redisSpent, err := strconv.ParseInt(redisSpentStr, 10, 64)
	if err != nil {
		t.Fatalf("parse redis spent_micro_usd %q: %v", redisSpentStr, err)
	}
	if redisSpent > limitMicroUSD {
		t.Fatalf("OVERSPEND in Redis: spent=%d > limit=%d", redisSpent, limitMicroUSD)
	}
	if redisSpent != limitMicroUSD {
		t.Fatalf("Redis spent_micro_usd = %d, want exact %d", redisSpent, limitMicroUSD)
	}
}

// TestBENCH02ConcurrentRPMAndTPMRateLimiting exercises the real Lua rate-limit script
// under synchronized concurrent goroutines for both RPM and TPM quotas.
func TestBENCH02ConcurrentRPMAndTPMRateLimiting(t *testing.T) {
	t.Run("RPM_high_contention", func(t *testing.T) {
		mr := miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })

		fixedNow := time.Date(2026, 12, 15, 12, 0, 10, 0, time.UTC)
		limiter, err := ratelimit.NewRedisLimiter(rdb, ratelimit.Config{
			Clock: func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("NewRedisLimiter: %v", err)
		}

		exec, err := fallback.New(
			fallback.Config{AttemptTimeout: 2 * time.Second},
			[]provider.Provider{provider.NewMock(provider.MockConfig{Name: "mock"})},
			nil,
		)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}

		const (
			totalReqs = 50
			rpmLimit  = 12
			tpmLimit  = 1_000_000
			rawKey    = "sk-gw-bench02-rpm-concurrency-key"
		)
		rpm := rpmLimit
		tpm := tpmLimit
		ks := newMemoryKeyStore(apikey.Record{
			ID:            "key-bench02-rpm",
			TenantID:      "tenant-bench",
			Name:          "rpm-stress",
			KeyPrefix:     rawKey[:apikey.KeyDisplayPrefix],
			KeyHash:       apikey.Hash(rawKey),
			AllowedModels: []string{"gpt-4o-mini"},
			RPMLimit:      &rpm,
			TPMLimit:      &tpm,
			Status:        apikey.StatusActive,
			CreatedAt:     fixedNow,
		})

		mux := NewMux(exec, ks, "admin-secret", WithRateLimiter(limiter, ratelimit.Limits{}))
		body := `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"rpm test"}]}`

		start := make(chan struct{})
		var wg sync.WaitGroup
		var okCount, limitedCount, badHeaders atomic.Int32

		for i := 0; i < totalReqs; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+rawKey)
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, req)

				switch rr.Code {
				case http.StatusOK:
					okCount.Add(1)
				case http.StatusTooManyRequests:
					var env errorEnvelope
					if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || env.Error.Code != "rate_limit_exceeded" {
						badHeaders.Add(1)
						return
					}
					if rr.Header().Get("Retry-After") == "" || rr.Header().Get("X-RateLimit-Limit-Requests") != strconv.Itoa(rpmLimit) {
						badHeaders.Add(1)
						return
					}
					limitedCount.Add(1)
				default:
					badHeaders.Add(1)
				}
			}(i)
		}

		close(start)
		wg.Wait()

		if badHeaders.Load() != 0 {
			t.Fatalf("unexpected status or missing rate-limit headers: %d", badHeaders.Load())
		}
		if okCount.Load() != rpmLimit {
			t.Fatalf("admitted = %d, want exact %d", okCount.Load(), rpmLimit)
		}
		if limitedCount.Load() != totalReqs-rpmLimit {
			t.Fatalf("rate-limited = %d, want %d", limitedCount.Load(), totalReqs-rpmLimit)
		}
	})

	t.Run("TPM_high_contention", func(t *testing.T) {
		mr := miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })

		fixedNow := time.Date(2026, 12, 15, 12, 1, 10, 0, time.UTC)
		limiter, err := ratelimit.NewRedisLimiter(rdb, ratelimit.Config{
			Clock: func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("NewRedisLimiter: %v", err)
		}

		prompt := strings.Repeat("token ", 60)
		estTokens := ratelimit.EstimatePromptTokens([]provider.Message{{Role: "user", Content: prompt}})
		const (
			totalReqs     = 40
			expectedAdmit = 6
			rpmLimit      = 1000
			rawKey        = "sk-gw-bench02-tpm-concurrency-key"
		)
		tpmLimit := estTokens * expectedAdmit

		// Return exact prompt tokens and 0 completion tokens so reconciled token usage == estTokens.
		prov := &budgetCountingProvider{
			name: "mock-tpm",
			resp: provider.ChatResponse{
				ID:      "chatcmpl-tpm",
				Object:  "chat.completion",
				Model:   "gpt-4o-mini",
				Choices: []provider.Choice{{Index: 0, Message: provider.Message{Role: "assistant", Content: "ok"}, FinishReason: "stop"}},
				Usage:   provider.Usage{PromptTokens: estTokens, CompletionTokens: 0, TotalTokens: estTokens},
			},
		}
		exec, err := fallback.New(fallback.Config{AttemptTimeout: 2 * time.Second}, []provider.Provider{prov}, nil)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}

		rpm := rpmLimit
		tpm := tpmLimit
		ks := newMemoryKeyStore(apikey.Record{
			ID:            "key-bench02-tpm",
			TenantID:      "tenant-bench",
			Name:          "tpm-stress",
			KeyPrefix:     rawKey[:apikey.KeyDisplayPrefix],
			KeyHash:       apikey.Hash(rawKey),
			AllowedModels: []string{"gpt-4o-mini"},
			RPMLimit:      &rpm,
			TPMLimit:      &tpm,
			Status:        apikey.StatusActive,
			CreatedAt:     fixedNow,
		})

		mux := NewMux(exec, ks, "admin-secret", WithRateLimiter(limiter, ratelimit.Limits{}))
		body := fmt.Sprintf(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":%q}]}`, prompt)

		start := make(chan struct{})
		var wg sync.WaitGroup
		var okCount, limitedCount, badResp atomic.Int32

		for i := 0; i < totalReqs; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+rawKey)
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, req)

				switch rr.Code {
				case http.StatusOK:
					okCount.Add(1)
				case http.StatusTooManyRequests:
					if rr.Header().Get("Retry-After") == "" || rr.Header().Get("X-RateLimit-Limit-Tokens") != strconv.Itoa(tpmLimit) {
						badResp.Add(1)
						return
					}
					limitedCount.Add(1)
				default:
					badResp.Add(1)
				}
			}()
		}

		close(start)
		wg.Wait()

		if badResp.Load() != 0 {
			t.Fatalf("unexpected responses or missing TPM headers: %d", badResp.Load())
		}
		if okCount.Load() != expectedAdmit {
			t.Fatalf("TPM admitted = %d, want exact %d (limited=%d)", okCount.Load(), expectedAdmit, limitedCount.Load())
		}
		if limitedCount.Load() != totalReqs-expectedAdmit {
			t.Fatalf("TPM limited = %d, want %d", limitedCount.Load(), totalReqs-expectedAdmit)
		}
	})
}

// TestBENCH03ConcurrentCircuitBreakerTransitionsAndFallback verifies concurrent
// CLOSED -> OPEN -> HALF-OPEN -> OPEN (failed probe) -> HALF-OPEN -> CLOSED
// state transitions and deterministic fallback routing without data races.
func TestBENCH03ConcurrentCircuitBreakerTransitionsAndFallback(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	var nowUnixNano atomic.Int64
	baseTime := time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)
	nowUnixNano.Store(baseTime.UnixNano())
	clock := func() time.Time { return time.Unix(0, nowUnixNano.Load()).UTC() }
	advance := func(d time.Duration) {
		nowUnixNano.Add(int64(d))
		mr.FastForward(d)
	}

	br, err := breaker.NewRedisBreaker(rdb, breaker.Config{
		FailureThreshold:  3,
		Cooldown:          10 * time.Second,
		HalfOpenMaxProbes: 1,
		ProbeLease:        5 * time.Second,
		Clock:             clock,
	})
	if err != nil {
		t.Fatalf("NewRedisBreaker: %v", err)
	}

	primary := &toggleProvider{name: "mock-primary"}
	primary.failing.Store(true)
	secondary := &toggleProvider{name: "mock-secondary"}

	exec, err := fallback.New(
		fallback.Config{AttemptTimeout: 2 * time.Second},
		[]provider.Provider{primary, secondary},
		br,
	)
	if err != nil {
		t.Fatalf("fallback.New: %v", err)
	}

	rawKey := "sk-gw-bench03-breaker-key"
	ks := newMemoryKeyStore(apikey.Record{
		ID:            "key-bench03",
		TenantID:      "tenant-bench",
		Name:          "breaker-stress",
		KeyPrefix:     rawKey[:apikey.KeyDisplayPrefix],
		KeyHash:       apikey.Hash(rawKey),
		AllowedModels: []string{"gpt-4o-mini"},
		Status:        apikey.StatusActive,
		CreatedAt:     baseTime,
	})
	mux := NewMux(exec, ks, "admin-secret")
	body := `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"breaker test"}]}`

	runBurst := func(n int) (primaryOK, secondaryOK, failed int32) {
		start := make(chan struct{})
		var wg sync.WaitGroup
		var pOK, sOK, fail atomic.Int32
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+rawKey)
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, req)
				if rr.Code != http.StatusOK {
					fail.Add(1)
					return
				}
				switch rr.Header().Get("X-Gateway-Provider") {
				case "mock-primary":
					pOK.Add(1)
				case "mock-secondary":
					sOK.Add(1)
				default:
					fail.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		return pOK.Load(), sOK.Load(), fail.Load()
	}

	readBreakerState := func(provName string) breaker.State {
		st, err := rdb.HGet(context.Background(), "cb:"+provName, "state").Result()
		if err == redis.Nil || st == "" {
			return breaker.StateClosed
		}
		if err != nil {
			t.Fatalf("HGet cb:%s state: %v", provName, err)
		}
		return breaker.State(st)
	}

	// Phase 1: CLOSED -> OPEN under 24 concurrent requests while primary fails.
	pOK, sOK, fail := runBurst(24)
	if fail != 0 || pOK != 0 || sOK != 24 {
		t.Fatalf("Phase 1 (CLOSED->OPEN): primary=%d secondary=%d fail=%d", pOK, sOK, fail)
	}
	if state := readBreakerState("mock-primary"); state != breaker.StateOpen {
		t.Fatalf("Phase 1 state = %q, want %q", state, breaker.StateOpen)
	}

	// Phase 2: OPEN -> HALF-OPEN -> OPEN on failed probe under concurrency.
	advance(11 * time.Second)
	callsBeforeProbe := primary.calls.Load()
	pOK, sOK, fail = runBurst(16)
	if fail != 0 || pOK != 0 || sOK != 16 {
		t.Fatalf("Phase 2 (HALF-OPEN->OPEN): primary=%d secondary=%d fail=%d", pOK, sOK, fail)
	}
	if primary.calls.Load()-callsBeforeProbe < 1 {
		t.Fatalf("expected at least 1 half-open probe against primary, got %d", primary.calls.Load()-callsBeforeProbe)
	}
	if state := readBreakerState("mock-primary"); state != breaker.StateOpen {
		t.Fatalf("Phase 2 state = %q, want %q", state, breaker.StateOpen)
	}

	// Phase 3: OPEN -> HALF-OPEN -> CLOSED when primary recovers.
	primary.failing.Store(false)
	advance(11 * time.Second)
	pOK, sOK, fail = runBurst(16)
	if fail != 0 || pOK < 1 || pOK+sOK != 16 {
		t.Fatalf("Phase 3 (HALF-OPEN->CLOSED): primary=%d secondary=%d fail=%d", pOK, sOK, fail)
	}
	if state := readBreakerState("mock-primary"); state != breaker.StateClosed {
		t.Fatalf("Phase 3 state = %q, want %q", state, breaker.StateClosed)
	}

	// Phase 4: Steady-state CLOSED routes all traffic to primary with 0 fallbacks.
	pOK, sOK, fail = runBurst(12)
	if fail != 0 || pOK != 12 || sOK != 0 {
		t.Fatalf("Phase 4 (steady CLOSED): primary=%d secondary=%d fail=%d", pOK, sOK, fail)
	}
}

// TestBENCH04ConcurrentPIIGuardrailNonStreamingAndSSEZeroLeakage tests off, block, and
// redact policies across all 5 PII detectors (CPF, CNPJ, email, BR phone, credit card)
// in both non-streaming and SSE flows under concurrency, asserting zero raw PII leakage
// across HTTP responses, slog logs, telemetry.Event payloads, and OTel spans/metrics.
func TestBENCH04ConcurrentPIIGuardrailNonStreamingAndSSEZeroLeakage(t *testing.T) {
	// Synthetic valid PII fixtures (mod-11 valid CPF/CNPJ, Luhn-valid card, email, BR phone).
	const (
		rawCPF        = "52998224725"
		rawCNPJ       = "11222333000181"
		rawEmail      = "carlos.pii.test@example.com"
		rawPhone      = "+55 85 99988-7766"
		rawCreditCard = "4532-0151-1283-0366"
	)
	sensitiveTokens := []string{
		rawCPF,
		rawCNPJ,
		rawEmail,
		rawPhone,
		"99988-7766",
		rawCreditCard,
		"4532015112830366",
	}
	promptWithAllPII := fmt.Sprintf(
		"Cliente CPF %s CNPJ %s email %s telefone %s cartao %s",
		rawCPF, rawCNPJ, rawEmail, rawPhone, rawCreditCard,
	)

	// Capture slog output safely under concurrency.
	logBuf := &syncLogBuffer{}
	origLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(origLogger) })

	obs, spanExp, reader := newTestObservability(t)
	emitter := &recordingEmitter{}
	recProv := &recordingStreamProvider{name: "mock-pii"}

	exec, err := fallback.New(
		fallback.Config{AttemptTimeout: 2 * time.Second, Observability: obs},
		[]provider.Provider{recProv},
		nil,
	)
	if err != nil {
		t.Fatalf("fallback.New: %v", err)
	}

	policyOff := pii.PolicyOff
	policyBlock := pii.PolicyBlock
	policyRedact := pii.PolicyRedact

	keyOff := "sk-gw-bench04-pii-off-key"
	keyBlock := "sk-gw-bench04-pii-block-key"
	keyRedact := "sk-gw-bench04-pii-redact-key"

	now := time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC)
	ks := newMemoryKeyStore(
		apikey.Record{
			ID: "key-pii-off", TenantID: "t-pii", Name: "off",
			KeyPrefix: keyOff[:apikey.KeyDisplayPrefix], KeyHash: apikey.Hash(keyOff),
			AllowedModels: []string{"gpt-4o-mini"}, PIIPolicy: &policyOff, Status: apikey.StatusActive, CreatedAt: now,
		},
		apikey.Record{
			ID: "key-pii-block", TenantID: "t-pii", Name: "block",
			KeyPrefix: keyBlock[:apikey.KeyDisplayPrefix], KeyHash: apikey.Hash(keyBlock),
			AllowedModels: []string{"gpt-4o-mini"}, PIIPolicy: &policyBlock, Status: apikey.StatusActive, CreatedAt: now,
		},
		apikey.Record{
			ID: "key-pii-redact", TenantID: "t-pii", Name: "redact",
			KeyPrefix: keyRedact[:apikey.KeyDisplayPrefix], KeyHash: apikey.Hash(keyRedact),
			AllowedModels: []string{"gpt-4o-mini"}, PIIPolicy: &policyRedact, Status: apikey.StatusActive, CreatedAt: now,
		},
	)

	mux := NewMux(
		exec, ks, "admin-secret",
		WithDefaultPIIPolicy(pii.PolicyOff),
		WithTelemetry(emitter),
		WithObservability(obs),
	)

	type job struct {
		policy string
		key    string
		stream bool
	}
	jobs := []job{
		{pii.PolicyBlock, keyBlock, false},
		{pii.PolicyBlock, keyBlock, true},
		{pii.PolicyRedact, keyRedact, false},
		{pii.PolicyRedact, keyRedact, true},
		{pii.PolicyOff, keyOff, false},
		{pii.PolicyOff, keyOff, true},
	}

	const roundsPerJob = 4
	start := make(chan struct{})
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var errs []string
	recordErr := func(msg string) {
		errMu.Lock()
		errs = append(errs, msg)
		errMu.Unlock()
	}

	for _, j := range jobs {
		for r := 0; r < roundsPerJob; r++ {
			wg.Add(1)
			go func(j job, round int) {
				defer wg.Done()
				<-start
				payload := map[string]any{
					"model":    "gpt-4o-mini",
					"stream":   j.stream,
					"messages": []map[string]string{{"role": "user", "content": promptWithAllPII}},
				}
				rawBody, _ := json.Marshal(payload)
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(rawBody))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+j.key)
				req.Header.Set("X-Request-Id", fmt.Sprintf("req-pii-%s-%v-%d", j.policy, j.stream, round))
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, req)

				respBody := rr.Body.String()
				for _, tok := range sensitiveTokens {
					if strings.Contains(respBody, tok) {
						recordErr(fmt.Sprintf("raw PII %q leaked in HTTP response (policy=%s stream=%v)", tok, j.policy, j.stream))
					}
				}

				switch j.policy {
				case pii.PolicyBlock:
					if rr.Code != http.StatusUnprocessableEntity {
						recordErr(fmt.Sprintf("block status=%d want 422 (stream=%v)", rr.Code, j.stream))
						return
					}
					if rr.Header().Get("X-Gateway-PII-Action") != "blocked" {
						recordErr(fmt.Sprintf("block X-Gateway-PII-Action=%q", rr.Header().Get("X-Gateway-PII-Action")))
					}
					cnt, _ := strconv.Atoi(rr.Header().Get("X-Gateway-PII-Count"))
					if cnt < 5 {
						recordErr(fmt.Sprintf("block X-Gateway-PII-Count=%d want >=5", cnt))
					}
					var env errorEnvelope
					if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || env.Error.Code != "pii_detected" {
						recordErr(fmt.Sprintf("block error envelope invalid: %s", respBody))
					}
				case pii.PolicyRedact:
					if rr.Code != http.StatusOK {
						recordErr(fmt.Sprintf("redact status=%d want 200 (stream=%v): %s", rr.Code, j.stream, respBody))
						return
					}
					if rr.Header().Get("X-Gateway-PII-Action") != "redacted" {
						recordErr(fmt.Sprintf("redact X-Gateway-PII-Action=%q", rr.Header().Get("X-Gateway-PII-Action")))
					}
					cnt, _ := strconv.Atoi(rr.Header().Get("X-Gateway-PII-Count"))
					if cnt < 5 {
						recordErr(fmt.Sprintf("redact X-Gateway-PII-Count=%d want >=5", cnt))
					}
					if j.stream {
						if !strings.Contains(rr.Header().Get("Content-Type"), "text/event-stream") || !strings.Contains(respBody, "data: [DONE]") {
							recordErr(fmt.Sprintf("redact SSE malformed: ct=%q body=%q", rr.Header().Get("Content-Type"), respBody))
						}
					}
				case pii.PolicyOff:
					if rr.Code != http.StatusOK {
						recordErr(fmt.Sprintf("off status=%d want 200 (stream=%v)", rr.Code, j.stream))
						return
					}
					if rr.Header().Get("X-Gateway-PII-Action") != "off" || rr.Header().Get("X-Gateway-PII-Count") != "0" {
						recordErr(fmt.Sprintf("off headers action=%q count=%q", rr.Header().Get("X-Gateway-PII-Action"), rr.Header().Get("X-Gateway-PII-Count")))
					}
					if j.stream && !strings.Contains(respBody, "data: [DONE]") {
						recordErr(fmt.Sprintf("off SSE missing [DONE]: %q", respBody))
					}
				}
			}(j, r)
		}
	}

	close(start)
	wg.Wait()
	for _, msg := range errs {
		t.Error(msg)
	}

	// Verify upstream call count: block (8 requests) must NEVER reach upstream;
	// redact (8) + off (8) = 16 upstream calls.
	recorded := recProv.Recorded()
	if len(recorded) != 16 {
		t.Fatalf("upstream recorded calls = %d, want 16 (8 redact + 8 off, 0 block)", len(recorded))
	}
	redactedCount := 0
	offCount := 0
	for _, r := range recorded {
		content := r.Messages[0].Content
		if strings.Contains(content, "[CPF_1]") {
			redactedCount++
			for _, placeholder := range []string{"[CPF_1]", "[CNPJ_1]", "[EMAIL_1]", "[PHONE_1]", "[CREDIT_CARD_1]"} {
				if !strings.Contains(content, placeholder) {
					t.Errorf("redacted upstream prompt missing placeholder %s: %q", placeholder, content)
				}
			}
			for _, tok := range sensitiveTokens {
				if strings.Contains(content, tok) {
					t.Errorf("raw PII %q leaked to upstream in redact mode: %q", tok, content)
				}
			}
		} else {
			offCount++
		}
	}
	if redactedCount != 8 || offCount != 8 {
		t.Fatalf("upstream breakdown: redacted=%d off=%d, want 8 and 8", redactedCount, offCount)
	}

	// 1. Assert zero raw PII or API key secrets in structured slog logs.
	allLogs := logBuf.String()
	for _, secret := range append(sensitiveTokens, keyOff, keyBlock, keyRedact) {
		if strings.Contains(allLogs, secret) {
			t.Errorf("sensitive token %q leaked into slog output", secret)
		}
	}

	// 2. Assert zero raw PII or API key secrets in async telemetry.Event records.
	events := emitter.Events()
	if len(events) != len(jobs)*roundsPerJob {
		t.Fatalf("telemetry events = %d, want %d", len(events), len(jobs)*roundsPerJob)
	}
	eventsJSON, _ := json.Marshal(events)
	eventsStr := string(eventsJSON)
	for _, secret := range append(sensitiveTokens, keyOff, keyBlock, keyRedact) {
		if strings.Contains(eventsStr, secret) {
			t.Errorf("sensitive token %q leaked into telemetry.Event JSON", secret)
		}
	}

	// 3. Assert zero raw PII or API key secrets in OpenTelemetry exported spans.
	var spanDump strings.Builder
	for _, sp := range spanExp.GetSpans() {
		spanDump.WriteString(sp.Name)
		spanDump.WriteByte(' ')
		for _, kv := range sp.Attributes {
			spanDump.WriteString(string(kv.Key))
			spanDump.WriteByte('=')
			spanDump.WriteString(kv.Value.Emit())
			spanDump.WriteByte(' ')
		}
		for _, ev := range sp.Events {
			spanDump.WriteString(ev.Name)
			for _, kv := range ev.Attributes {
				spanDump.WriteString(kv.Value.Emit())
			}
		}
	}
	spanStr := spanDump.String()
	for _, secret := range append(sensitiveTokens, keyOff, keyBlock, keyRedact) {
		if strings.Contains(spanStr, secret) {
			t.Errorf("sensitive token %q leaked into OpenTelemetry spans", secret)
		}
	}

	// 4. Assert zero raw PII or API key secrets in OpenTelemetry exported metrics.
	metricsMap := collectMetrics(t, reader)
	var metricDump strings.Builder
	for name, m := range metricsMap {
		metricDump.WriteString(name)
		switch data := m.Data.(type) {
		case metricdata.Sum[int64]:
			for _, dp := range data.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					metricDump.WriteString(kv.Value.Emit())
				}
			}
		case metricdata.Histogram[float64]:
			for _, dp := range data.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					metricDump.WriteString(kv.Value.Emit())
				}
			}
		}
	}
	metricStr := metricDump.String()
	for _, secret := range append(sensitiveTokens, keyOff, keyBlock, keyRedact) {
		if strings.Contains(metricStr, secret) {
			t.Errorf("sensitive token %q leaked into OpenTelemetry metrics", secret)
		}
	}
}
