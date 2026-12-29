package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/analytics"
	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type spyPaidProvider struct {
	calls atomic.Int32
}

func (s *spyPaidProvider) Name() string { return "paid-openai" }
func (s *spyPaidProvider) ChatCompletion(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
	s.calls.Add(1)
	return provider.ChatResponse{}, nil
}
func (s *spyPaidProvider) ChatCompletionStream(context.Context, provider.ChatRequest) (provider.Stream, error) {
	s.calls.Add(1)
	return nil, nil
}

func TestOBS01AdminAuthAndMetricsOverview(t *testing.T) {
	const adminKey = "super-secret-admin-key"
	now := time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC)

	reader := analytics.NewMemoryReader(
		[]telemetry.Event{
			{
				EventID: "evt_1", RequestID: "req_1", Timestamp: now.Add(-1 * time.Hour),
				TenantID: "acme", APIKeyID: "key_1", Provider: "openai-primary", Model: "gpt-4o-mini",
				StatusCode: 200, Outcome: telemetry.OutcomeSuccess,
				PromptTokens: 50, CompletionTokens: 50, TotalTokens: 100,
				CostMicroUSD: 100000, LatencyMS: 18,
			},
			{
				EventID: "evt_2", RequestID: "req_2", Timestamp: now.Add(-30 * time.Minute),
				TenantID: "acme", APIKeyID: "key_1", Provider: "mock-fallback", Model: "gpt-4o-mini",
				StatusCode: 502, Outcome: telemetry.OutcomeError,
				CostMicroUSD: 0, LatencyMS: 45, FallbackCount: 1,
			},
		},
		[]analytics.KeyBudgetRecord{
			{BillingMonth: "2026-12", MonthlyBudgetMicroUSD: 1_000_000, SpentMicroUSD: 100_000},
		},
	)

	exec, _ := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "mock"})}, nil)
	mux := NewMux(exec, newMemoryKeyStore(), adminKey, WithClock(func() time.Time { return now }), WithAnalyticsReader(reader))

	// Unauthenticated rejection on all 3 new admin routes
	for _, path := range []string{"/admin/metrics/overview", "/admin/logs", "/admin/routes"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without admin key: status=%d, want 401", path, rec.Code)
		}
	}

	// Valid overview request
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/metrics/overview?window=24h", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/metrics/overview: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ov analytics.OverviewResult
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("unmarshal overview: %v", err)
	}
	if ov.Summary.TotalRequests != 2 || ov.Summary.ErrorCount != 1 || ov.Summary.FallbackCount != 1 {
		t.Errorf("unexpected summary: %+v", ov.Summary)
	}
	if ov.Summary.BudgetSummary.UtilizationPct != 10.0 {
		t.Errorf("unexpected budget utilization: %+v", ov.Summary.BudgetSummary)
	}

	// Invalid window -> 400
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/admin/metrics/overview?window=999d", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid window: status=%d, want 400", rec.Code)
	}
}

func TestOBS02AdminLogsFiltersPaginationAndNoRawPII(t *testing.T) {
	const adminKey = "super-secret-admin-key"
	now := time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC)

	reader := analytics.NewMemoryReader([]telemetry.Event{
		{
			EventID: "evt_1", RequestID: "req_pii_1", Timestamp: now.Add(-10 * time.Minute),
			TenantID: "acme", APIKeyID: "key_1", APIKeyPrefix: "sk-gw-1111",
			Provider: "openai", Model: "gpt-4o-mini", StatusCode: 200, Outcome: telemetry.OutcomeSuccess,
			PIIAction: "redacted", PIIEntitiesCount: 1, PIITypes: []string{"cpf"}, LatencyMS: 12,
		},
		{
			EventID: "evt_2", RequestID: "req_err_2", Timestamp: now.Add(-5 * time.Minute),
			TenantID: "acme", APIKeyID: "key_2", APIKeyPrefix: "sk-gw-2222",
			Provider: "mock", Model: "mock", StatusCode: 422, Outcome: telemetry.OutcomePIIBlocked,
			PIIAction: "blocked", PIIEntitiesCount: 2, PIITypes: []string{"cpf", "email"}, LatencyMS: 3,
		},
	}, nil)

	exec, _ := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "mock"})}, nil)
	mux := NewMux(exec, newMemoryKeyStore(), adminKey, WithAnalyticsReader(reader))

	// Filter by pii_action=redact (alias for redacted) + api_key_id
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/logs?pii_action=redact&api_key_id=key_1&limit=10&offset=0", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/logs: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var page analytics.LogsPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("unmarshal logs: %v", err)
	}
	if page.Pagination.Total != 1 || len(page.Data) != 1 || page.Data[0].RequestID != "req_pii_1" {
		t.Fatalf("unexpected logs page: %+v", page)
	}
	// Privacy invariant: response JSON must never contain prompt/completion/raw_pii/key_hash fields
	raw := rec.Body.String()
	for _, forbidden := range []string{`"prompt"`, `"messages"`, `"completion"`, "key_hash", "raw_pii"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("admin logs response leaked forbidden field %q: %s", forbidden, raw)
		}
	}

	// Invalid status filter -> 400
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/admin/logs?status=999", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("invalid status: status=%d, want 400", rec.Code)
	}
}

func TestOBS03AdminRoutesLiveBreakerAndZeroSecretLeak(t *testing.T) {
	const adminKey = "super-secret-admin-key"
	const providerSecret = "sk-real-provider-secret-999"

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	now := time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC)
	br, err := breaker.NewRedisBreaker(rdb, breaker.Config{
		FailureThreshold:  2,
		Cooldown:          30 * time.Second,
		HalfOpenMaxProbes: 1,
		ProbeLease:        10 * time.Second,
		Clock:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRedisBreaker: %v", err)
	}

	// Open openai-primary in Redis
	_ = br.RecordFailure(context.Background(), "openai-primary", "")
	_ = br.RecordFailure(context.Background(), "openai-primary", "")

	catalog := &RouteCatalog{
		AttemptTimeoutMs: 10000,
		CircuitBreakerConfig: CircuitBreakerSummary{
			FailureThreshold:  2,
			CooldownMs:        30000,
			HalfOpenMaxProbes: 1,
			ProbeLeaseMs:      10000,
		},
		Targets: []RouteTarget{
			{
				Name:      "openai-primary",
				Type:      "openai",
				Model:     "gpt-4o-mini",
				BaseURL:   "https://user:" + providerSecret + "@api.openai.com/v1?key=" + providerSecret,
				Priority:  1,
				HasAPIKey: true,
			},
			{
				Name:     "mock-fallback",
				Type:     "mock",
				Priority: 2,
			},
		},
	}

	exec, _ := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "mock"})}, br)
	mux := NewMux(exec, newMemoryKeyStore(), adminKey, WithRouteInspection(catalog, br))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/routes", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/routes: status=%d body=%s", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()
	if strings.Contains(body, providerSecret) {
		t.Fatalf("GET /admin/routes leaked provider secret! body=%s", body)
	}

	var resp adminRoutesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal routes: %v", err)
	}
	if len(resp.Routes) != 1 || len(resp.Routes[0].Targets) != 2 {
		t.Fatalf("unexpected routes: %+v", resp)
	}
	t0 := resp.Routes[0].Targets[0]
	t1 := resp.Routes[0].Targets[1]
	if t0.BaseURL != "https://api.openai.com/v1" {
		t.Errorf("base_url not sanitized: %q", t0.BaseURL)
	}
	if t0.CircuitBreaker.State != breaker.StateOpen || t1.CircuitBreaker.State != breaker.StateClosed {
		t.Errorf("unexpected breaker states: t0=%s t1=%s", t0.CircuitBreaker.State, t1.CircuitBreaker.State)
	}

	// Advance past cooldown -> HALF-OPEN
	now = now.Add(31 * time.Second)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/admin/routes", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	mux.ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal routes (half-open): %v", err)
	}
	if resp.Routes[0].Targets[0].CircuitBreaker.State != breaker.StateHalfOpen {
		t.Errorf("expected half-open after cooldown, got %s", resp.Routes[0].Targets[0].CircuitBreaker.State)
	}
}

func TestSBX01To04SandboxIsolationRateLimitFaultsPIIAndSSE(t *testing.T) {
	spyPaid := &spyPaidProvider{}
	prodExec, _ := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{spyPaid}, nil)

	// 1. Disabled sandbox -> 404
	disabledMux := NewMux(prodExec, newMemoryKeyStore(), "admin-key", WithSandbox(SandboxConfig{Enabled: false}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sandbox/chat/completions", strings.NewReader(`{"model":"sandbox-mock","messages":[{"role":"user","content":"hi"}]}`))
	disabledMux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled sandbox: status=%d, want 404", rec.Code)
	}

	// 2. Enabled sandbox with Redis-backed rate limiter (miniredis)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	now := time.Date(2026, 12, 29, 18, 0, 10, 0, time.UTC)
	limiter := NewSandboxLimiter(rdb, 20, 100, func() time.Time { return now })
	mux := NewMux(prodExec, newMemoryKeyStore(), "admin-key", WithSandbox(SandboxConfig{
		Enabled:            true,
		IPRPM:              20,
		GlobalRPM:          100,
		MaxInjectedLatency: 500 * time.Millisecond,
		Limiter:            limiter,
		Clock:              func() time.Time { return now },
	}))

	// 2a. Fault injection (500) + fallback -> 200 served by sandbox-fallback
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/sandbox/chat/completions", strings.NewReader(`{
		"model": "sandbox-mock",
		"messages": [{"role": "user", "content": "Test fallback"}],
		"sandbox": {"inject_error": 500, "enable_fallback": true, "latency_ms": 10}
	}`))
	req.RemoteAddr = "203.0.113.10:12345"
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sandbox fallback: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Gateway-Mode") != "sandbox" || rec.Header().Get("X-Gateway-Provider") != "sandbox-fallback" || rec.Header().Get("X-Gateway-Fallback-Count") != "1" {
		t.Errorf("unexpected sandbox headers: mode=%q provider=%q fb=%q",
			rec.Header().Get("X-Gateway-Mode"), rec.Header().Get("X-Gateway-Provider"), rec.Header().Get("X-Gateway-Fallback-Count"))
	}

	// 2b. Second 500 opens isolated sandbox-primary circuit breaker!
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/sandbox/chat/completions", strings.NewReader(`{
		"model": "sandbox-mock",
		"messages": [{"role": "user", "content": "Trip breaker"}],
		"sandbox": {"inject_error": 500, "enable_fallback": true}
	}`))
	req.RemoteAddr = "203.0.113.10:12345"
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-Gateway-Circuit-State") != "open" {
		t.Errorf("expected circuit open on 2nd failure: status=%d state=%q", rec.Code, rec.Header().Get("X-Gateway-Circuit-State"))
	}

	// 2c. Reset breaker + PII block (422) without leaking raw CPF
	const rawCPF = "529.982.247-25"
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/sandbox/chat/completions", strings.NewReader(`{
		"model": "sandbox-mock",
		"messages": [{"role": "user", "content": "Meu CPF e `+rawCPF+`"}],
		"sandbox": {"pii_policy": "block", "reset_breaker": true}
	}`))
	req.RemoteAddr = "203.0.113.10:12345"
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("sandbox PII block: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), rawCPF) {
		t.Fatalf("sandbox PII block leaked raw CPF!")
	}
	if rec.Header().Get("X-Gateway-PII-Action") != "blocked" {
		t.Errorf("X-Gateway-PII-Action = %q, want blocked", rec.Header().Get("X-Gateway-PII-Action"))
	}

	// 2d. PII redact in SSE streaming mode
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/sandbox/chat/completions", strings.NewReader(`{
		"model": "sandbox-mock",
		"stream": true,
		"messages": [{"role": "user", "content": "Contato CPF `+rawCPF+`"}],
		"sandbox": {"pii_policy": "redact"}
	}`))
	req.RemoteAddr = "203.0.113.10:12345"
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sandbox SSE redact: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "data: [DONE]") {
		t.Errorf("SSE body missing [DONE]: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), rawCPF) {
		t.Errorf("sandbox SSE redact leaked raw CPF!")
	}
	if rec.Header().Get("X-Gateway-PII-Action") != "redacted" || rec.Header().Get("X-Gateway-Provider") != "sandbox-primary" {
		t.Errorf("unexpected SSE headers: pii=%q provider=%q", rec.Header().Get("X-Gateway-PII-Action"), rec.Header().Get("X-Gateway-Provider"))
	}

	// 2e. Out-of-bounds latency -> 400
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/sandbox/chat/completions", strings.NewReader(`{
		"model": "sandbox-mock",
		"messages": [{"role": "user", "content": "Too slow"}],
		"sandbox": {"latency_ms": 9999}
	}`))
	req.RemoteAddr = "203.0.113.10:12345"
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("excessive latency: status=%d, want 400", rec.Code)
	}

	// 2f. Per-IP and global rate limit -> 429 with Retry-After
	tightMux := NewMux(prodExec, newMemoryKeyStore(), "admin-key", WithSandbox(SandboxConfig{
		Enabled:   true,
		IPRPM:     2,
		GlobalRPM: 3,
		Clock:     func() time.Time { return now },
	}))
	for i := 0; i < 3; i++ {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/sandbox/chat/completions", bytes.NewBufferString(`{"model":"sandbox-mock","messages":[{"role":"user","content":"ping"}]}`))
		req.RemoteAddr = "198.51.100.1:5000"
		tightMux.ServeHTTP(rec, req)
		if i < 2 && rec.Code != http.StatusOK {
			t.Fatalf("req %d: status=%d, want 200", i, rec.Code)
		}
		if i == 2 {
			if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
				t.Fatalf("expected 429 with Retry-After on 3rd IP req, got status=%d retry=%q", rec.Code, rec.Header().Get("Retry-After"))
			}
		}
	}
	// Another IP hits global limit on 2nd call (total 4th call, globalRPM=3)
	for i := 0; i < 2; i++ {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/sandbox/chat/completions", bytes.NewBufferString(`{"model":"sandbox-mock","messages":[{"role":"user","content":"ping"}]}`))
		req.RemoteAddr = "198.51.100.2:5000"
		tightMux.ServeHTTP(rec, req)
		if i == 0 && rec.Code != http.StatusOK {
			t.Fatalf("2nd IP req 0: status=%d, want 200", rec.Code)
		}
		if i == 1 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on global cap, got %d", rec.Code)
		}
	}

	// Strict isolation invariant: real paid provider was NEVER invoked!
	if spyPaid.calls.Load() != 0 {
		t.Fatalf("CRITICAL: sandbox invoked production paid provider %d times!", spyPaid.calls.Load())
	}
}

func TestCORS01Middleware(t *testing.T) {
	exec, _ := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "mock"})}, nil)

	t.Run("unset CORS_ALLOWED_ORIGINS emits no ACAO header", func(t *testing.T) {
		h := NewHandler(exec, newMemoryKeyStore(), "admin-key")
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.Header.Set("Origin", "https://evil.example")
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("expected empty ACAO when unset, got %q", got)
		}
	})

	t.Run("allowed origin gets ACAO, exposed X-Gateway-* headers, and 204 preflight", func(t *testing.T) {
		h := NewHandler(exec, newMemoryKeyStore(), "admin-key", WithCORSAllowedOrigins([]string{"http://localhost:3000"}))

		// Preflight OPTIONS
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodOptions, "/sandbox/chat/completions", nil)
		req.Header.Set("Origin", "http://localhost:3000")
		req.Header.Set("Access-Control-Request-Method", "POST")
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("preflight status=%d, want 204", rec.Code)
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
			t.Errorf("ACAO = %q", rec.Header().Get("Access-Control-Allow-Origin"))
		}
		if !strings.Contains(rec.Header().Get("Access-Control-Expose-Headers"), "X-Gateway-Provider") {
			t.Errorf("Expose-Headers missing X-Gateway-Provider: %q", rec.Header().Get("Access-Control-Expose-Headers"))
		}
		if !strings.Contains(rec.Header().Get("Vary"), "Origin") {
			t.Errorf("Vary missing Origin: %q", rec.Header().Get("Vary"))
		}

		// Disallowed origin preflight -> 403 without ACAO
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodOptions, "/sandbox/chat/completions", nil)
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("Access-Control-Request-Method", "POST")
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("disallowed preflight status=%d, want 403", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("disallowed origin got ACAO=%q", got)
		}
	})
}
