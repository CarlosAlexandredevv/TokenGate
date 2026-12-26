package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type spyBreaker struct {
	mu           sync.Mutex
	allowCalls   int
	failureCalls int
	successCalls int
}

func (b *spyBreaker) Allow(context.Context, string) (breaker.Permit, error) {
	b.mu.Lock()
	b.allowCalls++
	b.mu.Unlock()
	return breaker.Permit{Allowed: true, State: breaker.StateClosed}, nil
}
func (b *spyBreaker) RecordSuccess(context.Context, string, string) error {
	b.mu.Lock()
	b.successCalls++
	b.mu.Unlock()
	return nil
}
func (b *spyBreaker) RecordFailure(context.Context, string, string) error {
	b.mu.Lock()
	b.failureCalls++
	b.mu.Unlock()
	return nil
}
func (b *spyBreaker) ReleaseProbe(context.Context, string, string) error { return nil }

func newHandlerTestLimiter(t *testing.T, clock func() time.Time) (*ratelimit.RedisLimiter, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	rl, err := ratelimit.NewRedisLimiter(rdb, ratelimit.Config{Clock: clock})
	if err != nil {
		t.Fatalf("NewRedisLimiter: %v", err)
	}
	return rl, mr
}

func TestRL08RateLimitRejectionSkipsUpstreamAndBreaker(t *testing.T) {
	now := time.Unix(1700000080, 0).UTC() // 20s left in window
	rl, _ := newHandlerTestLimiter(t, func() time.Time { return now })

	t.Run("RL-08 returns 429 with OpenAI envelope and Retry-After without calling upstream or breaker", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		cp := &countingProvider{name: "mock"}
		br := &spyBreaker{}
		exec, err := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{cp}, br)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}

		rpm := 1
		tpm := 1000
		seed := defaultSeedKey()
		seed.RPMLimit = &rpm
		seed.TPMLimit = &tpm
		mux := NewMux(exec, newMemoryKeyStore(seed), testAdminKey, WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}))

		payload := `{"model":"mock-gpt-4o-mini","messages":[{"role":"user","content":"SECRET_PROMPT_TEXT"}]}`

		// First request passes.
		rr1 := httptest.NewRecorder()
		mux.ServeHTTP(rr1, newAuthedChatReq(payload))
		if rr1.Code != http.StatusOK {
			t.Fatalf("first status = %d, want 200; body=%s", rr1.Code, rr1.Body.String())
		}

		// Second request is blocked with 429.
		rr2 := httptest.NewRecorder()
		mux.ServeHTTP(rr2, newAuthedChatReq(payload))
		if rr2.Code != http.StatusTooManyRequests {
			t.Fatalf("second status = %d, want 429; body=%s", rr2.Code, rr2.Body.String())
		}
		assertErrorEnvelope(t, rr2, "rate_limit_error", "rate_limit_exceeded")
		if got := rr2.Header().Get("Retry-After"); got != "20" {
			t.Errorf("Retry-After = %q, want 20", got)
		}
		if got := rr2.Header().Get("X-RateLimit-Limit-Requests"); got != "1" {
			t.Errorf("X-RateLimit-Limit-Requests = %q, want 1", got)
		}
		if got := rr2.Header().Get("X-RateLimit-Remaining-Requests"); got != "0" {
			t.Errorf("X-RateLimit-Remaining-Requests = %q, want 0", got)
		}
		if got := rr2.Header().Get("X-RateLimit-Reset-Requests"); got != "20s" {
			t.Errorf("X-RateLimit-Reset-Requests = %q, want 20s", got)
		}

		if cp.callCount() != 1 {
			t.Errorf("upstream calls = %d, want 1 (429 must not call upstream)", cp.callCount())
		}
		if br.allowCalls != 1 || br.failureCalls != 0 {
			t.Errorf("breaker calls allow=%d failure=%d, want 1/0", br.allowCalls, br.failureCalls)
		}

		logs := logBuf.String()
		for _, want := range []string{`"request_id":`, `"tenant_id":"tenant-1"`, `"key_id":"key-test-1"`, `"key_prefix":"` + testKeyPrefix + `"`, `"model":"mock-gpt-4o-mini"`, `"limit_dimension":"rpm"`, `"retry_after_sec":20`} {
			if !strings.Contains(logs, want) {
				t.Errorf("RL-16 warning log missing %s: %s", want, logs)
			}
		}
		for _, secret := range []string{testAPIKey, "SECRET_PROMPT_TEXT"} {
			if strings.Contains(logs, secret) {
				t.Errorf("warning log leaked %q: %s", secret, logs)
			}
		}
	})
}

func TestRL09PreRateLimitRejectionsConsumeNoQuota(t *testing.T) {
	now := time.Unix(1700000080, 0).UTC()
	rl, _ := newHandlerTestLimiter(t, func() time.Time { return now })

	t.Run("RL-09 401, 400, 413, and 403 do not consume RPM or TPM", func(t *testing.T) {
		rpm := 1
		tpm := 100
		seed := defaultSeedKey()
		seed.AllowedModels = []string{"allowed-model"}
		seed.RPMLimit = &rpm
		seed.TPMLimit = &tpm
		cp := &countingProvider{name: "mock"}
		mux := NewMux(newTestExecutor(t, cp), newMemoryKeyStore(seed), testAdminKey, WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}))

		// 401 missing auth
		req401 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"allowed-model","messages":[{"role":"user","content":"hi"}]}`))
		rr401 := httptest.NewRecorder()
		mux.ServeHTTP(rr401, req401)
		if rr401.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rr401.Code)
		}

		// 400 invalid JSON
		rr400 := httptest.NewRecorder()
		mux.ServeHTTP(rr400, newAuthedChatReq(`{bad`))
		if rr400.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rr400.Code)
		}

		// 413 oversized payload
		oversized := `{"model":"allowed-model","messages":[{"role":"user","content":"` + strings.Repeat("a", maxRequestBodyBytes) + `"}]}`
		rr413 := httptest.NewRecorder()
		mux.ServeHTTP(rr413, newAuthedChatReq(oversized))
		if rr413.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413, got %d", rr413.Code)
		}

		// 403 disallowed model
		rr403 := httptest.NewRecorder()
		mux.ServeHTTP(rr403, newAuthedChatReq(`{"model":"forbidden-model","messages":[{"role":"user","content":"hi"}]}`))
		if rr403.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", rr403.Code)
		}

		// Valid request must still succeed because none of the rejections consumed quota.
		rr200 := httptest.NewRecorder()
		mux.ServeHTTP(rr200, newAuthedChatReq(`{"model":"allowed-model","messages":[{"role":"user","content":"hi"}]}`))
		if rr200.Code != http.StatusOK {
			t.Fatalf("expected 200 after pre-rate-limit rejections, got %d; body=%s", rr200.Code, rr200.Body.String())
		}
	})
}

func TestRL10AndRL16FallbackSingleRPMAndHeaders(t *testing.T) {
	now := time.Unix(1700000080, 0).UTC()
	rl, _ := newHandlerTestLimiter(t, func() time.Time { return now })

	t.Run("RL-10 fallback chain consumes RPM only once and RL-16 sets all X-RateLimit headers", func(t *testing.T) {
		rpm := 2
		tpm := 1000
		seed := defaultSeedKey()
		seed.RPMLimit = &rpm
		seed.TPMLimit = &tpm

		exec, err := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{
			provider.NewMock(provider.MockConfig{Name: "primary", ErrorStatus: http.StatusInternalServerError}),
			provider.NewMock(provider.MockConfig{Name: "secondary", ResponseText: "ok"}),
		}, nil)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}
		mux := NewMux(exec, newMemoryKeyStore(seed), testAdminKey, WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}))

		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAuthedChatReq(`{"model":"mock-model","messages":[{"role":"user","content":"hi"}]}`))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
		}
		if got := rr.Header().Get("X-Gateway-Fallback-Count"); got != "1" {
			t.Errorf("X-Gateway-Fallback-Count = %q, want 1", got)
		}
		if got := rr.Header().Get("X-RateLimit-Limit-Requests"); got != "2" {
			t.Errorf("X-RateLimit-Limit-Requests = %q, want 2", got)
		}
		if got := rr.Header().Get("X-RateLimit-Remaining-Requests"); got != "1" {
			t.Errorf("X-RateLimit-Remaining-Requests = %q, want 1 (single RPM across fallback)", got)
		}
	})

	t.Run("RL-16 sets all six X-RateLimit headers on 200 and logs warning metadata on 429", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		rl16, _ := newHandlerTestLimiter(t, func() time.Time { return now })
		rpm := 1
		tpm := 1000
		seed := defaultSeedKey()
		seed.RPMLimit = &rpm
		seed.TPMLimit = &tpm

		exec, err := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{
			provider.NewMock(provider.MockConfig{Name: "primary", ResponseText: "ok"}),
		}, nil)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}
		mux := NewMux(exec, newMemoryKeyStore(seed), testAdminKey, WithRateLimiter(rl16, ratelimit.Limits{RPM: 60, TPM: 100000}))

		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAuthedChatReq(`{"model":"mock-model","messages":[{"role":"user","content":"hi"}]}`))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
		}
		for hdr, want := range map[string]string{
			"X-RateLimit-Limit-Requests":     "1",
			"X-RateLimit-Remaining-Requests": "0",
			"X-RateLimit-Reset-Requests":     "20s",
			"X-RateLimit-Limit-Tokens":       "1000",
			"X-RateLimit-Remaining-Tokens":   "998",
			"X-RateLimit-Reset-Tokens":       "20s",
		} {
			if got := rr.Header().Get(hdr); got != want {
				t.Errorf("%s = %q, want %q", hdr, got, want)
			}
		}

		rr429 := httptest.NewRecorder()
		mux.ServeHTTP(rr429, newAuthedChatReq(`{"model":"mock-model","messages":[{"role":"user","content":"hi"}]}`))
		if rr429.Code != http.StatusTooManyRequests {
			t.Fatalf("second status = %d, want 429", rr429.Code)
		}
		logs := logBuf.String()
		for _, want := range []string{`"request_id":`, `"tenant_id":"tenant-1"`, `"key_id":"key-test-1"`, `"key_prefix":"` + testKeyPrefix + `"`, `"model":"mock-model"`, `"limit_dimension":"rpm"`, `"retry_after_sec":20`} {
			if !strings.Contains(logs, want) {
				t.Errorf("warning log missing %s: %s", want, logs)
			}
		}
	})
}

type staticUsageProvider struct {
	name  string
	usage provider.Usage
}

func (p staticUsageProvider) Name() string { return p.name }
func (p staticUsageProvider) ChatCompletion(_ context.Context, req provider.ChatRequest) (provider.ChatResponse, error) {
	return provider.ChatResponse{
		ID:      "chatcmpl-static",
		Object:  "chat.completion",
		Model:   req.Model,
		Choices: []provider.Choice{{Index: 0, Message: provider.Message{Role: "assistant", Content: "ok"}, FinishReason: "stop"}},
		Usage:   p.usage,
	}, nil
}

type stubLimiter struct {
	allowFn     func(context.Context, string, ratelimit.Limits, int) (ratelimit.Decision, error)
	reconcileFn func(context.Context, string, int64, int, int) (int, bool, error)
}

func (s stubLimiter) Allow(ctx context.Context, keyID string, limits ratelimit.Limits, est int) (ratelimit.Decision, error) {
	return s.allowFn(ctx, keyID, limits, est)
}
func (s stubLimiter) Reconcile(ctx context.Context, keyID string, windowID int64, delta, limitTPM int) (int, bool, error) {
	return s.reconcileFn(ctx, keyID, windowID, delta, limitTPM)
}

type cancelingProvider struct {
	name   string
	cancel context.CancelFunc
}

func (p cancelingProvider) Name() string { return p.name }
func (p cancelingProvider) ChatCompletion(ctx context.Context, _ provider.ChatRequest) (provider.ChatResponse, error) {
	p.cancel()
	return provider.ChatResponse{}, ctx.Err()
}

func TestRL12RL13RL14RL15HandlerReconcileAndResilience(t *testing.T) {
	t.Run("RL-12 reconciles positive usage and retains estimate when upstream omits usage", func(t *testing.T) {
		now := time.Unix(1700000080, 0).UTC()
		rl, _ := newHandlerTestLimiter(t, func() time.Time { return now })

		rpm := 5
		tpm := 200
		seed := defaultSeedKey()
		seed.RPMLimit = &rpm
		seed.TPMLimit = &tpm

		// Upstream returns total_tokens=50 (estimated for role=user,content=hi is 6).
		mux1 := NewMux(
			newTestExecutor(t, staticUsageProvider{name: "p1", usage: provider.Usage{PromptTokens: 20, CompletionTokens: 30, TotalTokens: 50}}),
			newMemoryKeyStore(seed),
			testAdminKey,
			WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}),
		)
		rr1 := httptest.NewRecorder()
		mux1.ServeHTTP(rr1, newAuthedChatReq(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
		if rr1.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rr1.Code)
		}
		if got := rr1.Header().Get("X-RateLimit-Remaining-Tokens"); got != "150" {
			t.Errorf("X-RateLimit-Remaining-Tokens = %q, want 150", got)
		}

		// Upstream omits usage (0/0/0) -> retains estimate (6), remaining goes 150 -> 144.
		mux2 := NewMux(
			newTestExecutor(t, staticUsageProvider{name: "p1", usage: provider.Usage{}}),
			newMemoryKeyStore(seed),
			testAdminKey,
			WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}),
		)
		rr2 := httptest.NewRecorder()
		mux2.ServeHTTP(rr2, newAuthedChatReq(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
		if rr2.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rr2.Code)
		}
		if got := rr2.Header().Get("X-RateLimit-Remaining-Tokens"); got != "144" {
			t.Errorf("X-RateLimit-Remaining-Tokens = %q, want 144 (estimate retained)", got)
		}

		// Upstream sets prompt+completion with total_tokens=0 -> uses sum (14).
		mux3 := NewMux(
			newTestExecutor(t, staticUsageProvider{name: "p1", usage: provider.Usage{PromptTokens: 10, CompletionTokens: 4, TotalTokens: 0}}),
			newMemoryKeyStore(seed),
			testAdminKey,
			WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}),
		)
		rr3 := httptest.NewRecorder()
		mux3.ServeHTTP(rr3, newAuthedChatReq(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
		if rr3.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rr3.Code)
		}
		if got := rr3.Header().Get("X-RateLimit-Remaining-Tokens"); got != "130" {
			t.Errorf("X-RateLimit-Remaining-Tokens = %q, want 130 (sum 14 applied)", got)
		}
	})

	t.Run("RL-13 refunds TPM on upstream error and client cancel while retaining RPM", func(t *testing.T) {
		now := time.Unix(1700000080, 0).UTC()
		rl, mr := newHandlerTestLimiter(t, func() time.Time { return now })
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })

		rpm := 2
		tpm := 100
		seed := defaultSeedKey()
		seed.RPMLimit = &rpm
		seed.TPMLimit = &tpm

		muxErr := NewMux(
			newTestExecutor(t, provider.NewMock(provider.MockConfig{ErrorStatus: http.StatusInternalServerError})),
			newMemoryKeyStore(seed),
			testAdminKey,
			WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}),
		)
		rr := httptest.NewRecorder()
		muxErr.ServeHTTP(rr, newAuthedChatReq(`{"model":"m","messages":[{"role":"user","content":"hello world"}]}`))
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rr.Code)
		}
		if got := rr.Header().Get("X-RateLimit-Remaining-Tokens"); got != "100" {
			t.Errorf("X-RateLimit-Remaining-Tokens = %q, want 100 (refunded)", got)
		}
		if got := rr.Header().Get("X-RateLimit-Remaining-Requests"); got != "1" {
			t.Errorf("X-RateLimit-Remaining-Requests = %q, want 1 (RPM retained)", got)
		}

		// Client cancel during upstream execution still refunds TPM using WithoutCancel context.
		ctx, cancel := context.WithCancel(context.Background())
		muxCancel := NewMux(
			newTestExecutor(t, cancelingProvider{name: "p1", cancel: cancel}),
			newMemoryKeyStore(seed),
			testAdminKey,
			WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}),
		)
		muxCancel.ServeHTTP(httptest.NewRecorder(), newAuthedChatReq(`{"model":"m","messages":[{"role":"user","content":"hello world"}]}`).WithContext(ctx))

		redisKey := fmt.Sprintf("rl:%s:%d", seed.ID, now.UnixMilli()/60000)
		if got := rdb.HGet(context.Background(), redisKey, "tpm").Val(); got != "0" {
			t.Errorf("redis tpm after client cancel = %q, want 0 (refunded)", got)
		}
		if got := rdb.HGet(context.Background(), redisKey, "rpm").Val(); got != "2" {
			t.Errorf("redis rpm after client cancel = %q, want 2 (RPM retained)", got)
		}
	})

	t.Run("RL-14 fails open on Redis error without X-RateLimit headers and logs safely", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		rl, mr := newHandlerTestLimiter(t, nil)
		mr.Close()

		mux := NewMux(
			newTestExecutor(t, provider.NewMock(provider.MockConfig{})),
			newMemoryKeyStore(defaultSeedKey()),
			testAdminKey,
			WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}),
		)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAuthedChatReq(`{"model":"m","messages":[{"role":"user","content":"SECRET_FAILOPEN_PROMPT"}]}`))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (fail-open); body=%s", rr.Code, rr.Body.String())
		}
		for _, hdr := range []string{"X-RateLimit-Limit-Requests", "X-RateLimit-Remaining-Requests", "X-RateLimit-Limit-Tokens", "X-RateLimit-Remaining-Tokens", "Retry-After"} {
			if got := rr.Header().Get(hdr); got != "" {
				t.Errorf("expected %s omitted on fail-open, got %q", hdr, got)
			}
		}
		logs := logBuf.String()
		if !strings.Contains(logs, `"op":"allow"`) || !strings.Contains(logs, `"level":"ERROR"`) {
			t.Errorf("expected ERROR log with op=allow, got %s", logs)
		}
		if strings.Contains(logs, testAPIKey) || strings.Contains(logs, "SECRET_FAILOPEN_PROMPT") {
			t.Errorf("fail-open log leaked secret or prompt: %s", logs)
		}
	})

	t.Run("RL-14 arbitrary Allow error fails open instead of emitting malformed 429", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		lim := stubLimiter{
			allowFn: func(context.Context, string, ratelimit.Limits, int) (ratelimit.Decision, error) {
				return ratelimit.Decision{}, errors.New("misconfigured limit")
			},
			reconcileFn: func(context.Context, string, int64, int, int) (int, bool, error) {
				t.Error("Reconcile must not be called after Allow error")
				return 0, false, nil
			},
		}
		mux := NewMux(
			newTestExecutor(t, provider.NewMock(provider.MockConfig{})),
			newMemoryKeyStore(defaultSeedKey()),
			testAdminKey,
			WithRateLimiter(lim, ratelimit.Limits{RPM: 60, TPM: 100000}),
		)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAuthedChatReq(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (never malformed 429); body=%s", rr.Code, rr.Body.String())
		}
		if !strings.Contains(logBuf.String(), `"op":"allow"`) {
			t.Errorf("expected error log with op=allow, got %s", logBuf.String())
		}
	})

	t.Run("RL-15 reconciliation error logs without altering HTTP response", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		lim := stubLimiter{
			allowFn: func(context.Context, string, ratelimit.Limits, int) (ratelimit.Decision, error) {
				return ratelimit.Decision{
					Allowed:        true,
					WindowID:       123,
					ReservedTokens: 6,
					LimitRPM:       10,
					RemainingRPM:   9,
					LimitTPM:       100,
					RemainingTPM:   94,
					ResetSeconds:   30,
				}, nil
			},
			reconcileFn: func(context.Context, string, int64, int, int) (int, bool, error) {
				return 0, false, errors.New("redis timeout")
			},
		}
		mux := NewMux(
			newTestExecutor(t, staticUsageProvider{name: "p1", usage: provider.Usage{TotalTokens: 20}}),
			newMemoryKeyStore(defaultSeedKey()),
			testAdminKey,
			WithRateLimiter(lim, ratelimit.Limits{RPM: 60, TPM: 100000}),
		)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAuthedChatReq(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
		}
		if got := rr.Header().Get("X-RateLimit-Remaining-Tokens"); got != "94" {
			t.Errorf("X-RateLimit-Remaining-Tokens = %q, want pre-flight 94 on reconcile error", got)
		}
		if !strings.Contains(logBuf.String(), `"op":"reconcile"`) || !strings.Contains(logBuf.String(), `"level":"ERROR"`) {
			t.Errorf("expected ERROR log with op=reconcile, got %s", logBuf.String())
		}
	})
}
