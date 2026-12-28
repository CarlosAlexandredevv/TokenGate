package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/budget"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/pii"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit"
	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type recordingEmitter struct {
	mu     sync.Mutex
	events []telemetry.Event
}

func (r *recordingEmitter) Emit(ev telemetry.Event) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
	return true
}

func (r *recordingEmitter) Events() []telemetry.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make([]telemetry.Event, len(r.events))
	copy(cp, r.events)
	return cp
}

type staticBudgetEnforcer struct {
	price      budget.Price
	allow      bool
	reserveErr error
}

func (s *staticBudgetEnforcer) PriceFor(_ context.Context, _ string) budget.Price {
	return s.price
}

func (s *staticBudgetEnforcer) Reserve(_ context.Context, _ string, limitMicroUSD, estimatedCostMicroUSD int64) (budget.Decision, error) {
	if s.reserveErr != nil {
		return budget.Decision{}, s.reserveErr
	}
	return budget.Decision{
		Allowed:          s.allow,
		LimitMicroUSD:    limitMicroUSD,
		ReservedMicroUSD: estimatedCostMicroUSD,
		SpentMicroUSD:    estimatedCostMicroUSD,
		BillingMonth:     "2026-12",
	}, nil
}

func (s *staticBudgetEnforcer) Reconcile(_ context.Context, _ string, dec budget.Decision, actualCostMicroUSD int64) (budget.ReconcileResult, error) {
	return budget.ReconcileResult{OK: true, SpentMicroUSD: actualCostMicroUSD}, nil
}

func (s *staticBudgetEnforcer) Refund(_ context.Context, _ string, _ budget.Decision) (bool, error) {
	return true, nil
}

type staticRateLimiter struct {
	allow bool
}

func (s *staticRateLimiter) Allow(_ context.Context, _ string, limits ratelimit.Limits, estTokens int) (ratelimit.Decision, error) {
	if !s.allow {
		return ratelimit.Decision{
			Allowed:      false,
			LimitedBy:    "rpm",
			LimitRPM:     limits.RPM,
			LimitTPM:     limits.TPM,
			ResetSeconds: 30,
		}, nil
	}
	return ratelimit.Decision{
		Allowed:        true,
		LimitRPM:       limits.RPM,
		LimitTPM:       limits.TPM,
		RemainingRPM:   limits.RPM - 1,
		RemainingTPM:   max(0, limits.TPM-estTokens),
		ReservedTokens: estTokens,
		WindowID:       1,
	}, nil
}

func (s *staticRateLimiter) Reconcile(_ context.Context, _ string, _ int64, _ int, limitTPM int) (int, bool, error) {
	return limitTPM, true, nil
}

type cancelingMidStreamProvider struct {
	name      string
	cancelReq context.CancelFunc
}

func (p *cancelingMidStreamProvider) Name() string { return p.name }

func (p *cancelingMidStreamProvider) ChatCompletion(_ context.Context, _ provider.ChatRequest) (provider.ChatResponse, error) {
	return provider.ChatResponse{}, errors.New("sync not used")
}

func (p *cancelingMidStreamProvider) ChatCompletionStream(_ context.Context, req provider.ChatRequest) (provider.Stream, error) {
	return &cancelingStream{model: req.Model, cancelReq: p.cancelReq}, nil
}

type cancelingStream struct {
	model     string
	cancelReq context.CancelFunc
	step      int
}

func (s *cancelingStream) Next(ctx context.Context) (provider.StreamChunk, error) {
	s.step++
	if s.step == 1 {
		return provider.StreamChunk{
			ID:      "chatcmpl-cancel",
			Object:  "chat.completion.chunk",
			Created: 1700000000,
			Model:   s.model,
			Choices: []provider.StreamChoice{{Index: 0, Delta: provider.StreamDelta{Role: "assistant", Content: "partial hello"}}},
		}, nil
	}
	if s.cancelReq != nil {
		s.cancelReq()
	}
	<-ctx.Done()
	return provider.StreamChunk{}, ctx.Err()
}

func (s *cancelingStream) Close() error { return nil }

func newTelemetryTestMux(t *testing.T, providers []provider.Provider, emitter telemetry.Emitter, extraOpts ...Option) (*http.ServeMux, string, apikey.Record) {
	t.Helper()
	exec, err := fallback.New(fallback.Config{AttemptTimeout: 5 * time.Second}, providers, nil)
	if err != nil {
		t.Fatalf("fallback.New: %v", err)
	}

	keyStore := newMemoryKeyStore()
	rawKey := "tgk_live_telemetry_test_secret_key_0123456789"
	keyHash := apikey.Hash(rawKey)
	prefix := "tgk_live_tel"
	rec := apikey.Record{
		ID:            "key-tel-1",
		TenantID:      "tenant-tel-1",
		Name:          "telemetry-key",
		KeyPrefix:     prefix,
		KeyHash:       keyHash,
		AllowedModels: []string{"gpt-4o-mini"},
		Status:        apikey.StatusActive,
		CreatedAt:     time.Now().UTC(),
	}
	if _, err := keyStore.Create(context.Background(), rec); err != nil {
		t.Fatalf("Create key: %v", err)
	}

	opts := append([]Option{WithTelemetry(emitter)}, extraOpts...)
	return NewMux(exec, keyStore, "admin-secret-tel", opts...), rawKey, rec
}

func TestTEL04GatewayHandlerEmitsTelemetryAcrossAllPaths(t *testing.T) {
	secretPrompt := "TOP_SECRET_PROMPT_NEVER_IN_TELEMETRY"
	secretEmail := "carlos.secret@example.com"

	t.Run("sync success emits cost, usage, latency, nil ttft, and zero secrets", func(t *testing.T) {
		em := &recordingEmitter{}
		mockProv := provider.NewMock(provider.MockConfig{Name: "primary", ResponseText: "hello world"})
		enforcer := &staticBudgetEnforcer{
			price: budget.Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 2_000_000},
			allow: true,
		}
		mux, rawKey, rec := newTelemetryTestMux(t, []provider.Provider{mockProv}, em,
			WithBudgetEnforcer(enforcer, budget.Defaults{MonthlyBudgetMicroUSD: 1_000_000}),
		)

		body := `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"` + secretPrompt + `"}]}`
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+rawKey)
		req.Header.Set("X-Request-Id", "req-sync-1")
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
		}

		evs := em.Events()
		if len(evs) != 1 {
			t.Fatalf("emitted %d events, want 1", len(evs))
		}
		ev := evs[0]
		if err := ev.Validate(); err != nil {
			t.Fatalf("event invalid: %v", err)
		}
		if ev.RequestID != "req-sync-1" || ev.TenantID != rec.TenantID || ev.APIKeyID != rec.ID {
			t.Fatalf("unexpected identity fields: %+v", ev)
		}
		if ev.Stream || ev.TTFTMS != nil {
			t.Fatalf("sync request must have stream=false and ttft_ms=nil, got stream=%v ttft=%v", ev.Stream, ev.TTFTMS)
		}
		if ev.StatusCode != 200 || ev.Outcome != telemetry.OutcomeSuccess || ev.Provider != "primary" || ev.Model != "gpt-4o-mini" {
			t.Fatalf("unexpected sync fields: %+v", ev)
		}
		if ev.TotalTokens <= 0 || ev.UsageSource != "upstream" || ev.CostMicroUSD <= 0 {
			t.Fatalf("expected positive tokens/cost and upstream usage_source, got %+v", ev)
		}

		rawJSON, _ := json.Marshal(ev)
		if strings.Contains(string(rawJSON), secretPrompt) || strings.Contains(string(rawJSON), rawKey) || strings.Contains(string(rawJSON), "hello world") {
			t.Fatalf("telemetry event leaked sensitive data: %s", string(rawJSON))
		}
	})

	t.Run("SSE streaming success with fallback and PII redaction", func(t *testing.T) {
		em := &recordingEmitter{}
		failing := provider.NewMock(provider.MockConfig{Name: "p1", ErrorStatus: http.StatusBadGateway})
		healthy := provider.NewMock(provider.MockConfig{Name: "p2", ResponseText: "redacted ok"})
		enforcer := &staticBudgetEnforcer{
			price: budget.Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 2_000_000},
			allow: true,
		}
		mux, rawKey, _ := newTelemetryTestMux(t, []provider.Provider{failing, healthy}, em,
			WithDefaultPIIPolicy(pii.PolicyRedact),
			WithBudgetEnforcer(enforcer, budget.Defaults{MonthlyBudgetMicroUSD: 1_000_000}),
		)

		body := `{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"contact ` + secretEmail + `"}]}`
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+rawKey)
		rr := newFlushCountingRecorder()
		mux.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rr.Code)
		}

		evs := em.Events()
		if len(evs) != 1 {
			t.Fatalf("emitted %d events, want 1", len(evs))
		}
		ev := evs[0]
		if !ev.Stream || ev.TTFTMS == nil || *ev.TTFTMS < 0 {
			t.Fatalf("expected stream=true with non-nil ttft_ms, got stream=%v ttft=%v", ev.Stream, ev.TTFTMS)
		}
		if ev.Provider != "p2" || ev.FallbackCount != 1 {
			t.Fatalf("expected provider=p2 fallback_count=1, got provider=%s fallback=%d", ev.Provider, ev.FallbackCount)
		}
		if ev.PIIAction != pii.ActionRedacted || ev.PIIEntitiesCount < 1 || len(ev.PIITypes) == 0 {
			t.Fatalf("expected PII redaction metadata, got action=%q count=%d types=%v", ev.PIIAction, ev.PIIEntitiesCount, ev.PIITypes)
		}
		if ev.UsageSource != "upstream" || ev.CostMicroUSD <= 0 {
			t.Fatalf("expected upstream usage and positive cost, got source=%q cost=%d", ev.UsageSource, ev.CostMicroUSD)
		}

		rawJSON, _ := json.Marshal(ev)
		if strings.Contains(string(rawJSON), secretEmail) || strings.Contains(string(rawJSON), "redacted ok") {
			t.Fatalf("telemetry event leaked raw PII or completion: %s", string(rawJSON))
		}
	})

	t.Run("PII block, rate limit 429, and budget exceeded 402 emit rejection events", func(t *testing.T) {
		// 1. PII blocked
		emPII := &recordingEmitter{}
		muxPII, rawKeyPII, _ := newTelemetryTestMux(t, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "m"})}, emPII,
			WithDefaultPIIPolicy(pii.PolicyBlock),
		)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"email `+secretEmail+`"}]}`))
		req.Header.Set("Authorization", "Bearer "+rawKeyPII)
		rr := httptest.NewRecorder()
		muxPII.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnprocessableEntity {
			t.Fatalf("PII block status = %d, want 422", rr.Code)
		}
		if ev := emPII.Events()[0]; ev.Outcome != telemetry.OutcomePIIBlocked || ev.ErrorCode != "pii_detected" || ev.PIIAction != pii.ActionBlocked {
			t.Fatalf("unexpected PII block event: %+v", ev)
		} else if raw, _ := json.Marshal(ev); strings.Contains(string(raw), secretEmail) {
			t.Fatalf("PII block event leaked raw email: %s", string(raw))
		}

		// 2. Rate limited 429
		emRL := &recordingEmitter{}
		muxRL, rawKeyRL, _ := newTelemetryTestMux(t, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "m"})}, emRL,
			WithRateLimiter(&staticRateLimiter{allow: false}, ratelimit.Limits{RPM: 1, TPM: 100}),
		)
		req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
		req2.Header.Set("Authorization", "Bearer "+rawKeyRL)
		rr2 := httptest.NewRecorder()
		muxRL.ServeHTTP(rr2, req2)
		if rr2.Code != http.StatusTooManyRequests {
			t.Fatalf("rate limit status = %d, want 429", rr2.Code)
		}
		if ev := emRL.Events()[0]; ev.Outcome != telemetry.OutcomeRateLimited || ev.StatusCode != 429 || ev.ErrorCode != "rate_limit_exceeded" {
			t.Fatalf("unexpected rate limit event: %+v", ev)
		}

		// 3. Budget exceeded 402
		emBud := &recordingEmitter{}
		muxBud, rawKeyBud, _ := newTelemetryTestMux(t, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "m"})}, emBud,
			WithBudgetEnforcer(&staticBudgetEnforcer{price: budget.Price{InputMicroUSDPer1M: 1_000_000}, allow: false}, budget.Defaults{MonthlyBudgetMicroUSD: 10}),
		)
		req3 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
		req3.Header.Set("Authorization", "Bearer "+rawKeyBud)
		rr3 := httptest.NewRecorder()
		muxBud.ServeHTTP(rr3, req3)
		if rr3.Code != http.StatusPaymentRequired {
			t.Fatalf("budget status = %d, want 402", rr3.Code)
		}
		if ev := emBud.Events()[0]; ev.Outcome != telemetry.OutcomeBudgetExceeded || ev.StatusCode != 402 || ev.ErrorCode != "budget_exceeded" {
			t.Fatalf("unexpected budget event: %+v", ev)
		}
	})

	t.Run("mid-stream error and client cancellation emit accurate stream events", func(t *testing.T) {
		// Mid-stream error
		emErr := &recordingEmitter{}
		midErrProv := provider.NewMock(provider.MockConfig{
			Name:             "mid-fail",
			ResponseText:     "one two three",
			MidStreamErrorAt: 2,
		})
		muxErr, rawKeyErr, _ := newTelemetryTestMux(t, []provider.Provider{midErrProv}, emErr)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"hello"}]}`))
		req.Header.Set("Authorization", "Bearer "+rawKeyErr)
		rr := newFlushCountingRecorder()
		muxErr.ServeHTTP(rr, req)

		evErr := emErr.Events()[0]
		if !evErr.Stream || evErr.Outcome != telemetry.OutcomeError || evErr.ErrorCode != "stream_error" || evErr.TTFTMS == nil || evErr.UsageSource != "estimated" {
			t.Fatalf("unexpected mid-stream error event: %+v", evErr)
		}

		// Mid-stream client cancellation
		emCan := &recordingEmitter{}
		reqCtx, cancelReq := context.WithCancel(context.Background())
		canProv := &cancelingMidStreamProvider{name: "can-prov", cancelReq: cancelReq}
		muxCan, rawKeyCan, _ := newTelemetryTestMux(t, []provider.Provider{canProv}, emCan)
		req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"hello"}]}`)).WithContext(reqCtx)
		req2.Header.Set("Authorization", "Bearer "+rawKeyCan)
		rr2 := newFlushCountingRecorder()
		muxCan.ServeHTTP(rr2, req2)

		evCan := emCan.Events()[0]
		if !evCan.Stream || evCan.Outcome != telemetry.OutcomeCanceled || evCan.ErrorCode != "request_canceled" || evCan.TTFTMS == nil {
			t.Fatalf("unexpected mid-stream cancel event: %+v", evCan)
		}
	})

	t.Run("end-to-end handler -> RedisProducer -> miniredis stream", func(t *testing.T) {
		mr := miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })

		prod, err := telemetry.NewRedisProducer(rdb, telemetry.ProducerConfig{
			StreamKey:  "tel:handler:e2e",
			BufferSize: 16,
		})
		if err != nil {
			t.Fatalf("NewRedisProducer: %v", err)
		}

		mux, rawKey, _ := newTelemetryTestMux(t, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "mock"})}, prod)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"ping"}]}`))
		req.Header.Set("Authorization", "Bearer "+rawKey)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rr.Code)
		}

		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := prod.Close(closeCtx); err != nil {
			t.Fatalf("prod.Close: %v", err)
		}

		entries, err := rdb.XRange(context.Background(), "tel:handler:e2e", "-", "+").Result()
		if err != nil || len(entries) != 1 {
			t.Fatalf("XRange len = %d, err = %v; want 1", len(entries), err)
		}
	})
}
