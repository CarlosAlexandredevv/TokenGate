package handler

import (
	"bytes"
	"context"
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
		if got := rr.Header().Get("X-RateLimit-Reset-Requests"); got != "20s" {
			t.Errorf("X-RateLimit-Reset-Requests = %q, want 20s", got)
		}
		if got := rr.Header().Get("X-RateLimit-Limit-Tokens"); got != "1000" {
			t.Errorf("X-RateLimit-Limit-Tokens = %q, want 1000", got)
		}
		if got := rr.Header().Get("X-RateLimit-Remaining-Tokens"); got != "994" {
			t.Errorf("X-RateLimit-Remaining-Tokens = %q, want 994", got)
		}
		if got := rr.Header().Get("X-RateLimit-Reset-Tokens"); got != "20s" {
			t.Errorf("X-RateLimit-Reset-Tokens = %q, want 20s", got)
		}
	})
}
