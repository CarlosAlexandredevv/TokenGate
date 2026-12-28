package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
)

const (
	testAdminKey  = "test-admin-secret"
	testAPIKey    = "sk-gw-testvalidkey0123456789abcdef0123456789"
	testKeyPrefix = "sk-gw-testva"
)

type memoryKeyStore struct {
	mu       sync.Mutex
	records  map[string]apikey.Record // keyed by ID
	byHash   map[string]string        // key_hash -> ID
	getErr   error
	listErr  error
	saveErr  error
	revErr   error
	getCalls int
}

func newMemoryKeyStore(seed ...apikey.Record) *memoryKeyStore {
	s := &memoryKeyStore{
		records: make(map[string]apikey.Record),
		byHash:  make(map[string]string),
	}
	for _, rec := range seed {
		s.records[rec.ID] = cloneRecord(rec)
		s.byHash[rec.KeyHash] = rec.ID
	}
	return s
}

func cloneRecord(rec apikey.Record) apikey.Record {
	cp := rec
	if rec.AllowedModels != nil {
		cp.AllowedModels = append([]string(nil), rec.AllowedModels...)
	}
	if rec.RPMLimit != nil {
		v := *rec.RPMLimit
		cp.RPMLimit = &v
	}
	if rec.TPMLimit != nil {
		v := *rec.TPMLimit
		cp.TPMLimit = &v
	}
	if rec.RevokedAt != nil {
		t := *rec.RevokedAt
		cp.RevokedAt = &t
	}
	if rec.ExpiresAt != nil {
		t := *rec.ExpiresAt
		cp.ExpiresAt = &t
	}
	return cp
}

func (s *memoryKeyStore) Create(_ context.Context, rec apikey.Record) (apikey.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return apikey.Record{}, s.saveErr
	}
	if _, exists := s.byHash[rec.KeyHash]; exists {
		return apikey.Record{}, apikey.ErrAlreadyExists
	}
	if rec.AllowedModels == nil {
		rec.AllowedModels = []string{}
	}
	cp := cloneRecord(rec)
	s.records[cp.ID] = cp
	s.byHash[cp.KeyHash] = cp.ID
	return cloneRecord(cp), nil
}

func (s *memoryKeyStore) GetByHash(_ context.Context, hash string) (apikey.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getCalls++
	if s.getErr != nil {
		return apikey.Record{}, s.getErr
	}
	id, ok := s.byHash[hash]
	if !ok {
		return apikey.Record{}, apikey.ErrNotFound
	}
	return cloneRecord(s.records[id]), nil
}

func (s *memoryKeyStore) List(_ context.Context, tenantID string) ([]apikey.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listErr != nil {
		return nil, s.listErr
	}
	out := []apikey.Record{}
	for _, rec := range s.records {
		if tenantID != "" && rec.TenantID != tenantID {
			continue
		}
		out = append(out, cloneRecord(rec))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (s *memoryKeyStore) Revoke(_ context.Context, id string, now time.Time) (apikey.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revErr != nil {
		return apikey.Record{}, s.revErr
	}
	rec, ok := s.records[id]
	if !ok {
		return apikey.Record{}, apikey.ErrNotFound
	}
	rec.Status = apikey.StatusRevoked
	if rec.RevokedAt == nil {
		t := now.UTC()
		rec.RevokedAt = &t
	}
	s.records[id] = rec
	return cloneRecord(rec), nil
}

func defaultSeedKey() apikey.Record {
	return apikey.Record{
		ID:            "key-test-1",
		TenantID:      "tenant-1",
		Name:          "default test key",
		KeyPrefix:     testKeyPrefix,
		KeyHash:       apikey.Hash(testAPIKey),
		AllowedModels: []string{},
		Status:        apikey.StatusActive,
		CreatedAt:     time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
	}
}

func newTestExecutor(t *testing.T, p provider.Provider) *fallback.Executor {
	t.Helper()
	exec, err := fallback.New(fallback.Config{AttemptTimeout: fallback.DefaultAttemptTimeout}, []provider.Provider{p}, nil)
	if err != nil {
		t.Fatalf("fallback.New: %v", err)
	}
	return exec
}

func newTestMux(p provider.Provider) *http.ServeMux {
	exec, err := fallback.New(fallback.Config{AttemptTimeout: fallback.DefaultAttemptTimeout}, []provider.Provider{p}, nil)
	if err != nil {
		panic(err)
	}
	return NewMux(exec, newMemoryKeyStore(defaultSeedKey()), testAdminKey)
}

func newTestMuxWithExecutor(exec *fallback.Executor) *http.ServeMux {
	return NewMux(exec, newMemoryKeyStore(defaultSeedKey()), testAdminKey)
}

func newAuthedChatReq(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testAPIKey)
	return req
}

type countingProvider struct {
	name  string
	calls int
	mu    sync.Mutex
}

func (c *countingProvider) Name() string { return c.name }
func (c *countingProvider) ChatCompletion(_ context.Context, req provider.ChatRequest) (provider.ChatResponse, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return provider.ChatResponse{
		ID:      "chatcmpl-test",
		Object:  "chat.completion",
		Model:   req.Model,
		Choices: []provider.Choice{{Index: 0, Message: provider.Message{Role: "assistant", Content: "ok"}, FinishReason: "stop"}},
	}, nil
}

func (c *countingProvider) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func TestAUTH01AndAUTH02BearerAuthentication(t *testing.T) {
	payload := `{"model":"mock-gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`

	t.Run("AUTH-01 rejects missing or malformed bearer header without calling upstream", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			header string
		}{
			{name: "missing header", header: ""},
			{name: "wrong scheme", header: "Basic dXNlcjpwYXNz"},
			{name: "empty token", header: "Bearer   "},
			{name: "extra segment", header: "Bearer sk-gw-a sk-gw-b"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cp := &countingProvider{name: "mock"}
				mux := NewMux(newTestExecutor(t, cp), newMemoryKeyStore(defaultSeedKey()), testAdminKey)
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(payload))
				if tc.header != "" {
					req.Header.Set("Authorization", tc.header)
				}
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)

				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("status = %d, want 401; body=%s", rec.Code, rec.Body.String())
				}
				assertErrorEnvelope(t, rec, "authentication_error", "invalid_api_key")
				if cp.callCount() != 0 {
					t.Errorf("upstream calls = %d, want 0", cp.callCount())
				}
			})
		}
	})

	t.Run("AUTH-02 rejects unknown bearer key without calling upstream", func(t *testing.T) {
		cp := &countingProvider{name: "mock"}
		mux := NewMux(newTestExecutor(t, cp), newMemoryKeyStore(defaultSeedKey()), testAdminKey)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer sk-gw-doesnotexist0000000000000000000")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", rec.Code, rec.Body.String())
		}
		assertErrorEnvelope(t, rec, "authentication_error", "invalid_api_key")
		if cp.callCount() != 0 {
			t.Errorf("upstream calls = %d, want 0", cp.callCount())
		}
	})
}

func TestChatCompletionsSuccessAndNoPIILog(t *testing.T) {
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	mux := newTestMux(provider.NewMock(provider.MockConfig{}))
	secret := "cpf-123.456.789-00-secret"
	body := `{"model":"mock-gpt-4o-mini","messages":[{"role":"user","content":"` + secret + `"}]}`

	req := newAuthedChatReq(body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if got := rec.Header().Get("X-Request-Id"); len(got) != 32 {
		t.Errorf("X-Request-Id = %q, want 32-char hex ID", got)
	}
	if got := rec.Header().Get("X-Gateway-Provider"); got != "mock" {
		t.Errorf("X-Gateway-Provider = %q, want mock", got)
	}
	if got := rec.Header().Get("X-Gateway-Model"); got != "mock-gpt-4o-mini" {
		t.Errorf("X-Gateway-Model = %q, want mock-gpt-4o-mini", got)
	}
	if got := rec.Header().Get("X-Gateway-Fallback-Count"); got != "0" {
		t.Errorf("X-Gateway-Fallback-Count = %q, want 0", got)
	}

	var resp provider.ChatResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Object != "chat.completion" || resp.Model != "mock-gpt-4o-mini" || len(resp.Choices) != 1 {
		t.Fatalf("unexpected response payload: %+v", resp)
	}
	if resp.Usage.TotalTokens != resp.Usage.PromptTokens+resp.Usage.CompletionTokens {
		t.Errorf("invalid token usage totals: %+v", resp.Usage)
	}

	logs := logBuf.String()
	if strings.Contains(logs, secret) {
		t.Errorf("log output leaked raw message content: %s", logs)
	}
	if !strings.Contains(logs, `"provider":"mock"`) || !strings.Contains(logs, `"model":"mock-gpt-4o-mini"`) {
		t.Errorf("log output missing expected metadata: %s", logs)
	}
}

func TestChatCompletionsRequestIDHandling(t *testing.T) {
	mux := newTestMux(provider.NewMock(provider.MockConfig{}))
	payload := `{"model":"mock","messages":[{"role":"user","content":"hi"}]}`

	t.Run("reuses valid request id", func(t *testing.T) {
		req := newAuthedChatReq(payload)
		req.Header.Set("X-Request-Id", "req_123.abc-XYZ")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if got := rec.Header().Get("X-Request-Id"); got != "req_123.abc-XYZ" {
			t.Errorf("X-Request-Id = %q, want %q", got, "req_123.abc-XYZ")
		}
	})

	t.Run("replaces unsafe request id", func(t *testing.T) {
		req := newAuthedChatReq(payload)
		req.Header.Set("X-Request-Id", "bad id with spaces!")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		got := rec.Header().Get("X-Request-Id")
		if len(got) != 32 || strings.Contains(got, "bad") {
			t.Errorf("X-Request-Id = %q, want generated 32-char hex ID", got)
		}
	})
}

func TestChatCompletionsValidationAndMethodErrors(t *testing.T) {
	mux := newTestMux(provider.NewMock(provider.MockConfig{}))

	t.Run("method not allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/chat/completions", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
		}
	})

	t.Run("body too large", func(t *testing.T) {
		oversized := `{"model":"mock","messages":[{"role":"user","content":"` + strings.Repeat("a", maxRequestBodyBytes) + `"}]}`
		req := newAuthedChatReq(oversized)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusRequestEntityTooLarge)
		}
		assertErrorEnvelope(t, rec, "invalid_request_error", "request_too_large")
	})

	invalidBodies := []struct {
		name string
		body string
	}{
		{name: "malformed json", body: `{not-json`},
		{name: "trailing json", body: `{"model":"m","messages":[{"role":"user","content":"hi"}]}{"extra":true}`},
		{name: "blank model", body: `{"model":"   ","messages":[{"role":"user","content":"hi"}]}`},
		{name: "empty messages", body: `{"model":"m","messages":[]}`},
		{name: "invalid role", body: `{"model":"m","messages":[{"role":"tool","content":"hi"}]}`},
		{name: "blank content", body: `{"model":"m","messages":[{"role":"user","content":"  "}]}`},
		{name: "stream_options without stream", body: `{"model":"m","messages":[{"role":"user","content":"hi"}],"stream_options":{"include_usage":true}}`},
	}

	for _, tc := range invalidBodies {
		t.Run(tc.name, func(t *testing.T) {
			req := newAuthedChatReq(tc.body)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
			}
			if rec.Header().Get("X-Request-Id") == "" {
				t.Error("expected X-Request-Id header on error response")
			}
		})
	}
}

func TestChatCompletionsProviderErrorsAndTimeout(t *testing.T) {
	payload := `{"model":"mock-model","messages":[{"role":"user","content":"hi"}]}`

	for _, tc := range []struct {
		status   int
		wantType string
		wantCode string
	}{
		{status: 400, wantType: "invalid_request_error", wantCode: "invalid_request"},
		{status: 429, wantType: "rate_limit_error", wantCode: "rate_limit_exceeded"},
		{status: 500, wantType: "server_error", wantCode: "provider_error"},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			mux := newTestMux(provider.NewMock(provider.MockConfig{ErrorStatus: tc.status}))
			req := newAuthedChatReq(payload)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d", rec.Code, tc.status)
			}
			if rec.Header().Get("X-Gateway-Provider") != "mock" {
				t.Errorf("missing X-Gateway-Provider header")
			}
			if rec.Header().Get("X-Gateway-Model") != "mock-model" {
				t.Errorf("missing X-Gateway-Model header")
			}
			if rec.Header().Get("X-Gateway-Fallback-Count") != "0" {
				t.Errorf("missing X-Gateway-Fallback-Count header")
			}
			assertErrorEnvelope(t, rec, tc.wantType, tc.wantCode)
		})
	}

	t.Run("deadline exceeded returns 504", func(t *testing.T) {
		mux := newTestMux(provider.NewMock(provider.MockConfig{Latency: 5 * time.Second}))
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		req := newAuthedChatReq(payload).WithContext(ctx)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusGatewayTimeout {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusGatewayTimeout)
		}
		assertErrorEnvelope(t, rec, "timeout_error", "upstream_timeout")
	})
}

func TestChatCompletionsFallbackHeaders(t *testing.T) {
	payload := `{"model":"mock-model","messages":[{"role":"user","content":"hi"}]}`

	t.Run("FB-02 handler returns responding fallback provider and count", func(t *testing.T) {
		exec, err := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{
			provider.NewMock(provider.MockConfig{Name: "primary", ErrorStatus: http.StatusInternalServerError}),
			provider.NewMock(provider.MockConfig{Name: "secondary", ResponseText: "hello-fallback"}),
		}, nil)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}
		mux := newTestMuxWithExecutor(exec)

		req := newAuthedChatReq(payload)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-Gateway-Provider"); got != "secondary" {
			t.Errorf("X-Gateway-Provider = %q, want secondary", got)
		}
		if got := rec.Header().Get("X-Gateway-Model"); got != "mock-model" {
			t.Errorf("X-Gateway-Model = %q, want mock-model", got)
		}
		if got := rec.Header().Get("X-Gateway-Fallback-Count"); got != "1" {
			t.Errorf("X-Gateway-Fallback-Count = %q, want 1", got)
		}
	})

	t.Run("FB-07 handler returns last upstream error when all attempts fail", func(t *testing.T) {
		exec, err := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{
			provider.NewMock(provider.MockConfig{Name: "primary", ErrorStatus: http.StatusTooManyRequests}),
			provider.NewMock(provider.MockConfig{Name: "secondary", ErrorStatus: http.StatusBadGateway}),
		}, nil)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}
		mux := newTestMuxWithExecutor(exec)

		req := newAuthedChatReq(payload)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502; body=%s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-Gateway-Provider"); got != "secondary" {
			t.Errorf("X-Gateway-Provider = %q, want secondary", got)
		}
		if got := rec.Header().Get("X-Gateway-Fallback-Count"); got != "1" {
			t.Errorf("X-Gateway-Fallback-Count = %q, want 1", got)
		}
		assertErrorEnvelope(t, rec, "server_error", "provider_error")
	})

	t.Run("FB-05 handler logs request_canceled without fallback", func(t *testing.T) {
		var logBuf bytes.Buffer
		prevLogger := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prevLogger) })

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		exec, err := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{
			provider.NewMock(provider.MockConfig{Name: "primary"}),
			provider.NewMock(provider.MockConfig{Name: "secondary"}),
		}, nil)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}
		mux := newTestMuxWithExecutor(exec)

		req := newAuthedChatReq(payload).WithContext(ctx)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		logs := logBuf.String()
		if !strings.Contains(logs, `"error_code":"request_canceled"`) {
			t.Errorf("expected request_canceled in log output: %s", logs)
		}
	})

	t.Run("OBS-02 handler logs fallback_count and skipped_open_count", func(t *testing.T) {
		var logBuf bytes.Buffer
		prevLogger := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prevLogger) })

		br := &stubBreaker{allowFn: func(_ context.Context, name string) (breaker.Permit, error) {
			if name == "p1-open" {
				return breaker.Permit{Allowed: false, State: breaker.StateOpen}, nil
			}
			return breaker.Permit{Allowed: true, State: breaker.StateClosed}, nil
		}}

		exec, err := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{
			provider.NewMock(provider.MockConfig{Name: "p1-open"}),
			provider.NewMock(provider.MockConfig{Name: "p2-500", ErrorStatus: http.StatusInternalServerError}),
			provider.NewMock(provider.MockConfig{Name: "p3-ok"}),
		}, br)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}
		mux := newTestMuxWithExecutor(exec)

		req := newAuthedChatReq(payload)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("X-Gateway-Provider"); got != "p3-ok" {
			t.Errorf("X-Gateway-Provider = %q, want p3-ok", got)
		}
		if got := rec.Header().Get("X-Gateway-Fallback-Count"); got != "2" {
			t.Errorf("X-Gateway-Fallback-Count = %q, want 2", got)
		}
		logs := logBuf.String()
		for _, want := range []string{`"request_id":`, `"provider":"p3-ok"`, `"model":"mock-model"`, `"status":200`, `"latency_ms":`, `"fallback_count":2`, `"skipped_open_count":1`} {
			if !strings.Contains(logs, want) {
				t.Errorf("log missing %s: %s", want, logs)
			}
		}
	})

	t.Run("FB-06 handler returns 503 all_providers_unavailable when all targets are OPEN", func(t *testing.T) {
		var logBuf bytes.Buffer
		prevLogger := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prevLogger) })

		br := &stubBreaker{allowFn: func(context.Context, string) (breaker.Permit, error) {
			return breaker.Permit{Allowed: false, State: breaker.StateOpen}, nil
		}}

		exec, err := fallback.New(fallback.Config{AttemptTimeout: time.Second}, []provider.Provider{
			provider.NewMock(provider.MockConfig{Name: "p1"}),
			provider.NewMock(provider.MockConfig{Name: "p2"}),
		}, br)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}
		mux := newTestMuxWithExecutor(exec)

		req := newAuthedChatReq(payload)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-Gateway-Provider"); got != "" {
			t.Errorf("X-Gateway-Provider = %q, want empty", got)
		}
		if got := rec.Header().Get("X-Gateway-Fallback-Count"); got != "2" {
			t.Errorf("X-Gateway-Fallback-Count = %q, want 2", got)
		}
		assertErrorEnvelope(t, rec, "server_error", "all_providers_unavailable")
		if logs := logBuf.String(); !strings.Contains(logs, `"skipped_open_count":2`) {
			t.Errorf("log missing skipped_open_count:2: %s", logs)
		}
	})

	t.Run("FB-07 upstream context.Canceled while client active returns 502 not empty 200", func(t *testing.T) {
		mux := newTestMux(errProvider{name: "p1", err: context.Canceled})

		req := newAuthedChatReq(payload)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502; body=%s", rec.Code, rec.Body.String())
		}
		assertErrorEnvelope(t, rec, "server_error", "upstream_error")
	})
}

type errProvider struct {
	name string
	err  error
}

func (e errProvider) Name() string { return e.name }
func (e errProvider) ChatCompletion(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
	return provider.ChatResponse{}, e.err
}

type stubBreaker struct {
	allowFn func(ctx context.Context, provider string) (breaker.Permit, error)
}

func (s *stubBreaker) Allow(ctx context.Context, p string) (breaker.Permit, error) {
	return s.allowFn(ctx, p)
}
func (s *stubBreaker) RecordSuccess(context.Context, string, string) error { return nil }
func (s *stubBreaker) RecordFailure(context.Context, string, string) error { return nil }
func (s *stubBreaker) ReleaseProbe(context.Context, string, string) error  { return nil }

func assertErrorEnvelope(t *testing.T, rec *httptest.ResponseRecorder, wantType, wantCode string) {
	t.Helper()
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope: %v; body=%s", err, rec.Body.String())
	}
	if env.Error.Type != wantType || env.Error.Code != wantCode {
		t.Errorf("error envelope = %+v, want type=%q code=%q", env.Error, wantType, wantCode)
	}
	if env.Error.Message == "" {
		t.Error("expected non-empty error message")
	}
}
