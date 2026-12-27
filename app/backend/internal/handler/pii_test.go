package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
)

type spyProvider struct {
	name     string
	calls    atomic.Int32
	mu       sync.Mutex
	lastReq  provider.ChatRequest
	response provider.ChatResponse
}

func (p *spyProvider) Name() string { return p.name }
func (p *spyProvider) ChatCompletion(_ context.Context, req provider.ChatRequest) (provider.ChatResponse, error) {
	p.calls.Add(1)
	p.mu.Lock()
	p.lastReq = req
	p.mu.Unlock()
	if p.response.ID != "" {
		return p.response, nil
	}
	return provider.ChatResponse{
		ID:      "chatcmpl-pii-test",
		Object:  "chat.completion",
		Model:   req.Model,
		Choices: []provider.Choice{{Index: 0, Message: provider.Message{Role: "assistant", Content: "ok"}, FinishReason: "stop"}},
		Usage:   provider.Usage{PromptTokens: 5, CompletionTokens: 1, TotalTokens: 6},
	}, nil
}

type spyLimiter struct {
	calls     atomic.Int32
	lastEst   atomic.Int32
	decision  ratelimit.Decision
	allowErr  error
	reconcile atomic.Int32
}

func (l *spyLimiter) Allow(_ context.Context, _ string, _ ratelimit.Limits, estTokens int) (ratelimit.Decision, error) {
	l.calls.Add(1)
	l.lastEst.Store(int32(estTokens))
	if l.allowErr != nil {
		return ratelimit.Decision{}, l.allowErr
	}
	if l.decision.LimitRPM == 0 && l.decision.Allowed {
		return ratelimit.Decision{Allowed: true, LimitRPM: 60, RemainingRPM: 59, LimitTPM: 100000, RemainingTPM: 99990, ResetSeconds: 60}, nil
	}
	return l.decision, nil
}

func (l *spyLimiter) Reconcile(_ context.Context, _ string, _ int64, _ int, _ int) (int, bool, error) {
	l.reconcile.Add(1)
	return 99990, true, nil
}

type spyBudgetEnforcer struct {
	reserveCalls atomic.Int32
	lastEstCost  atomic.Int64
	decision     budget.Decision
	reserveErr   error
}

func (e *spyBudgetEnforcer) PriceFor(_ context.Context, _ string) budget.Price {
	return budget.Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 3_000_000}
}

func (e *spyBudgetEnforcer) Reserve(_ context.Context, _ string, limit, estCost int64) (budget.Decision, error) {
	e.reserveCalls.Add(1)
	e.lastEstCost.Store(estCost)
	if e.reserveErr != nil {
		return budget.Decision{}, e.reserveErr
	}
	if e.decision.LimitMicroUSD == 0 {
		return budget.Decision{Allowed: true, BillingMonth: "2026-12", LimitMicroUSD: limit, SpentMicroUSD: estCost, ReservedMicroUSD: estCost}, nil
	}
	return e.decision, nil
}

func (e *spyBudgetEnforcer) Reconcile(_ context.Context, _ string, dec budget.Decision, _ int64) (budget.ReconcileResult, error) {
	return budget.ReconcileResult{OK: true, SpentMicroUSD: dec.SpentMicroUSD}, nil
}

func (e *spyBudgetEnforcer) Refund(_ context.Context, _ string, dec budget.Decision) (bool, error) {
	return true, nil
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func newKeyWithPolicy(t *testing.T, store *memoryKeyStore, policy *string, allowed []string, budgetMicro *int64) string {
	t.Helper()
	plain, prefix, hash, err := apikey.Generate()
	if err != nil {
		t.Fatalf("apikey.Generate: %v", err)
	}
	id, err := apikey.GenerateID()
	if err != nil {
		t.Fatalf("apikey.GenerateID: %v", err)
	}
	_, err = store.Create(context.Background(), apikey.Record{
		ID:                    id,
		TenantID:              "tenant-pii",
		Name:                  "pii-key",
		KeyPrefix:             prefix,
		KeyHash:               hash,
		AllowedModels:         allowed,
		MonthlyBudgetMicroUSD: budgetMicro,
		PIIPolicy:             policy,
		Status:                apikey.StatusActive,
		CreatedAt:             time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("store.Create: %v", err)
	}
	return plain
}

func postChat(mux *http.ServeMux, apiKey, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

func TestPII09AndPII10BlockPolicyAndShortCircuit(t *testing.T) {
	t.Run("PII-09 blocks PII across system, user, and assistant with 422 and sorted categories only", func(t *testing.T) {
		for _, tc := range []struct {
			role    string
			content string
			secret  string
			wantMsg string
		}{
			{"system", "cpf 529.982.247-25", "529.982.247-25", "request blocked by pii guardrail: detected cpf"},
			{"user", "email Ana@Ex.com e cpf 52998224725", "Ana@Ex.com", "request blocked by pii guardrail: detected cpf, email"},
			{"assistant", "fone (11) 98765-4321", "98765-4321", "request blocked by pii guardrail: detected phone"},
		} {
			t.Run(tc.role, func(t *testing.T) {
				logs := captureLogs(t)
				store := newMemoryKeyStore()
				block := "block"
				key := newKeyWithPolicy(t, store, &block, nil, nil)
				prov := &spyProvider{name: "spy"}
				mux := NewMux(newTestExecutor(t, prov), store, testAdminKey)

				body := `{"model":"mock","messages":[{"role":"` + tc.role + `","content":"` + tc.content + `"}]}`
				rr := postChat(mux, key, body)

				if rr.Code != http.StatusUnprocessableEntity {
					t.Fatalf("status = %d, want 422; body=%s", rr.Code, rr.Body.String())
				}
				assertErrorEnvelope(t, rr, "invalid_request_error", "pii_detected")
				var env errorEnvelope
				if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
					t.Fatalf("decode error: %v", err)
				}
				if env.Error.Message != tc.wantMsg {
					t.Errorf("message = %q, want %q", env.Error.Message, tc.wantMsg)
				}
				if rr.Header().Get("X-Gateway-PII-Action") != "blocked" {
					t.Errorf("X-Gateway-PII-Action = %q, want blocked", rr.Header().Get("X-Gateway-PII-Action"))
				}
				if strings.Contains(rr.Body.String(), tc.secret) || strings.Contains(logs.String(), tc.secret) {
					t.Errorf("raw PII leaked in body or logs")
				}
			})
		}
	})

	t.Run("PII-10 422 skips rate limiter, budget enforcer, upstream provider, and circuit breaker", func(t *testing.T) {
		store := newMemoryKeyStore()
		block := "block"
		budgetCap := int64(1_000_000)
		key := newKeyWithPolicy(t, store, &block, nil, &budgetCap)
		prov := &spyProvider{name: "spy"}
		rl := &spyLimiter{decision: ratelimit.Decision{Allowed: true}}
		be := &spyBudgetEnforcer{}
		mux := NewMux(
			newTestExecutor(t, prov),
			store,
			testAdminKey,
			WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}),
			WithBudgetEnforcer(be, budget.Defaults{}),
		)

		rr := postChat(mux, key, `{"model":"mock","messages":[{"role":"user","content":"cpf 529.982.247-25"}]}`)
		if rr.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rr.Code)
		}
		if rl.calls.Load() != 0 {
			t.Errorf("rate limiter called %d times, want 0", rl.calls.Load())
		}
		if be.reserveCalls.Load() != 0 {
			t.Errorf("budget enforcer called %d times, want 0", be.reserveCalls.Load())
		}
		if prov.calls.Load() != 0 {
			t.Errorf("upstream provider called %d times, want 0", prov.calls.Load())
		}
	})
}

func TestPII11AndPII12RedactCleanOffAndHeaders(t *testing.T) {
	t.Run("PII-11 redacts one-way with deduplicated indexes across messages and PII-12 estimates tokens on redacted text", func(t *testing.T) {
		store := newMemoryKeyStore()
		redact := "redact"
		key := newKeyWithPolicy(t, store, &redact, nil, nil)
		prov := &spyProvider{
			name: "spy",
			response: provider.ChatResponse{
				ID:      "chatcmpl-keep",
				Object:  "chat.completion",
				Model:   "mock",
				Choices: []provider.Choice{{Index: 0, Message: provider.Message{Role: "assistant", Content: "received [CPF_1]"}, FinishReason: "stop"}},
				Usage:   provider.Usage{PromptTokens: 4, CompletionTokens: 2, TotalTokens: 6},
			},
		}
		rl := &spyLimiter{decision: ratelimit.Decision{Allowed: true}}
		mux := NewMux(newTestExecutor(t, prov), store, testAdminKey, WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 100000}))

		rawBody := `{"model":"mock","messages":[{"role":"user","content":"cpf 529.982.247-25 email Ana@Ex.com"},{"role":"assistant","content":"confirm 52998224725 and ana@ex.com"}]}`
		rr := postChat(mux, key, rawBody)

		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
		}
		if rr.Header().Get("X-Gateway-PII-Action") != "redacted" || rr.Header().Get("X-Gateway-PII-Count") != "4" {
			t.Errorf("headers action=%q count=%q, want redacted/4", rr.Header().Get("X-Gateway-PII-Action"), rr.Header().Get("X-Gateway-PII-Count"))
		}
		prov.mu.Lock()
		gotMsgs := prov.lastReq.Messages
		prov.mu.Unlock()
		if gotMsgs[0].Content != "cpf [CPF_1] email [EMAIL_1]" || gotMsgs[1].Content != "confirm [CPF_1] and [EMAIL_1]" {
			t.Errorf("upstream got messages %+v", gotMsgs)
		}
		if !strings.Contains(rr.Body.String(), "received [CPF_1]") {
			t.Errorf("response modified unexpectedly: %s", rr.Body.String())
		}
		wantEst := ratelimit.EstimatePromptTokens(gotMsgs)
		if int(rl.lastEst.Load()) != wantEst {
			t.Errorf("rate limiter estTokens = %d, want %d (redacted)", rl.lastEst.Load(), wantEst)
		}
	})

	t.Run("PII-12 distinguishes off vs clean none and omits PII headers on 401, 400, 413, and 403", func(t *testing.T) {
		store := newMemoryKeyStore()
		block := "block"
		keyBlock := newKeyWithPolicy(t, store, &block, []string{"mock"}, nil)
		keyOff := newKeyWithPolicy(t, store, nil, nil, nil)
		prov := &spyProvider{name: "spy"}
		mux := NewMux(newTestExecutor(t, prov), store, testAdminKey, WithDefaultPIIPolicy("OFF"))

		rrOff := postChat(mux, keyOff, `{"model":"mock","messages":[{"role":"user","content":"cpf 529.982.247-25"}]}`)
		if rrOff.Code != http.StatusOK || rrOff.Header().Get("X-Gateway-PII-Action") != "off" || rrOff.Header().Get("X-Gateway-PII-Count") != "0" {
			t.Errorf("off got status=%d action=%q count=%q", rrOff.Code, rrOff.Header().Get("X-Gateway-PII-Action"), rrOff.Header().Get("X-Gateway-PII-Count"))
		}

		rrClean := postChat(mux, keyBlock, `{"model":"mock","messages":[{"role":"user","content":"hello world"}]}`)
		if rrClean.Code != http.StatusOK || rrClean.Header().Get("X-Gateway-PII-Action") != "none" || rrClean.Header().Get("X-Gateway-PII-Count") != "0" {
			t.Errorf("clean got status=%d action=%q count=%q", rrClean.Code, rrClean.Header().Get("X-Gateway-PII-Action"), rrClean.Header().Get("X-Gateway-PII-Count"))
		}

		for _, tc := range []struct {
			name   string
			apiKey string
			body   string
			status int
		}{
			{"401", "", `{"model":"mock","messages":[{"role":"user","content":"hi"}]}`, http.StatusUnauthorized},
			{"400", keyBlock, `{"model":"mock","messages":[]}`, http.StatusBadRequest},
			{"413", keyBlock, `{"model":"mock","messages":[{"role":"user","content":"` + strings.Repeat("a", maxRequestBodyBytes) + `"}]}`, http.StatusRequestEntityTooLarge},
			{"403", keyBlock, `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`, http.StatusForbidden},
		} {
			rr := postChat(mux, tc.apiKey, tc.body)
			if rr.Code != tc.status {
				t.Fatalf("%s status = %d, want %d", tc.name, rr.Code, tc.status)
			}
			if rr.Header().Get("X-Gateway-PII-Action") != "" || rr.Header().Get("X-Gateway-PII-Count") != "" {
				t.Errorf("%s unexpectedly emitted PII headers: action=%q count=%q", tc.name, rr.Header().Get("X-Gateway-PII-Action"), rr.Header().Get("X-Gateway-PII-Count"))
			}
		}

		// WithDefaultPIIPolicy normalizes case/whitespace.
		muxDefaultBlock := NewMux(newTestExecutor(t, prov), store, testAdminKey, WithDefaultPIIPolicy(" BLOCK "))
		rrDef := postChat(muxDefaultBlock, keyOff, `{"model":"mock","messages":[{"role":"user","content":"cpf 529.982.247-25"}]}`)
		if rrDef.Code != http.StatusUnprocessableEntity {
			t.Errorf("default normalized BLOCK got status %d, want 422", rrDef.Code)
		}
	})
}

func TestPII13AndPII14SafeObservability(t *testing.T) {
	t.Run("PII-13 logs pii_action, pii_count, and sorted pii_types on 200, 422, 429, 402, and reserve 503 with PII-14 zero raw PII", func(t *testing.T) {
		secretCPF := "529.982.247-25"
		secretEmail := "ana@example.com"
		body := `{"model":"mock","messages":[{"role":"user","content":"email ` + secretEmail + ` cpf ` + secretCPF + `"}]}`

		t.Run("200 after redact", func(t *testing.T) {
			logs := captureLogs(t)
			store := newMemoryKeyStore()
			redact := "redact"
			key := newKeyWithPolicy(t, store, &redact, nil, nil)
			mux := NewMux(newTestExecutor(t, &spyProvider{name: "spy"}), store, testAdminKey)
			rr := postChat(mux, key, body)
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rr.Code)
			}
			out := logs.String()
			if !strings.Contains(out, `"pii_action":"redacted"`) || !strings.Contains(out, `"pii_count":2`) || !strings.Contains(out, `"pii_types":["cpf","email"]`) {
				t.Errorf("200 log missing pii attrs: %s", out)
			}
			if strings.Contains(out, secretCPF) || strings.Contains(out, secretEmail) {
				t.Errorf("PII-14 raw PII leaked in 200 log: %s", out)
			}
		})

		t.Run("422 WARN", func(t *testing.T) {
			logs := captureLogs(t)
			store := newMemoryKeyStore()
			block := "block"
			key := newKeyWithPolicy(t, store, &block, nil, nil)
			mux := NewMux(newTestExecutor(t, &spyProvider{name: "spy"}), store, testAdminKey)
			rr := postChat(mux, key, body)
			if rr.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422", rr.Code)
			}
			out := logs.String()
			for _, want := range []string{`"level":"WARN"`, `"pii_action":"blocked"`, `"pii_count":2`, `"pii_types":["cpf","email"]`} {
				if !strings.Contains(out, want) {
					t.Errorf("log missing %s: %s", want, out)
				}
			}
			if strings.Contains(out, secretCPF) || strings.Contains(out, secretEmail) {
				t.Errorf("PII-14 raw PII leaked in 422 log: %s", out)
			}
		})

		t.Run("429 after redact", func(t *testing.T) {
			logs := captureLogs(t)
			store := newMemoryKeyStore()
			redact := "redact"
			key := newKeyWithPolicy(t, store, &redact, nil, nil)
			rl := &spyLimiter{decision: ratelimit.Decision{Allowed: false, LimitedBy: "rpm", LimitRPM: 1, ResetSeconds: 30}}
			mux := NewMux(newTestExecutor(t, &spyProvider{name: "spy"}), store, testAdminKey, WithRateLimiter(rl, ratelimit.Limits{RPM: 1, TPM: 1000}))
			rr := postChat(mux, key, body)
			if rr.Code != http.StatusTooManyRequests {
				t.Fatalf("status = %d, want 429", rr.Code)
			}
			out := logs.String()
			if !strings.Contains(out, `"pii_action":"redacted"`) || !strings.Contains(out, `"pii_count":2`) || !strings.Contains(out, `"pii_types":["cpf","email"]`) {
				t.Errorf("429 log missing pii attrs: %s", out)
			}
			if strings.Contains(out, secretCPF) || strings.Contains(out, secretEmail) {
				t.Errorf("PII-14 raw PII leaked in 429 log: %s", out)
			}
		})

		t.Run("402 after redact", func(t *testing.T) {
			logs := captureLogs(t)
			store := newMemoryKeyStore()
			redact := "redact"
			capUSD := int64(100)
			key := newKeyWithPolicy(t, store, &redact, nil, &capUSD)
			be := &spyBudgetEnforcer{decision: budget.Decision{Allowed: false, BillingMonth: "2026-12", LimitMicroUSD: capUSD, SpentMicroUSD: capUSD}}
			mux := NewMux(newTestExecutor(t, &spyProvider{name: "spy"}), store, testAdminKey, WithBudgetEnforcer(be, budget.Defaults{}))
			rr := postChat(mux, key, body)
			if rr.Code != http.StatusPaymentRequired {
				t.Fatalf("status = %d, want 402", rr.Code)
			}
			out := logs.String()
			if !strings.Contains(out, `"pii_action":"redacted"`) || !strings.Contains(out, `"pii_count":2`) || !strings.Contains(out, `"pii_types":["cpf","email"]`) {
				t.Errorf("402 log missing pii attrs: %s", out)
			}
			if strings.Contains(out, secretCPF) || strings.Contains(out, secretEmail) {
				t.Errorf("PII-14 raw PII leaked in 402 log: %s", out)
			}
		})

		t.Run("503 reserve error after redact", func(t *testing.T) {
			logs := captureLogs(t)
			store := newMemoryKeyStore()
			redact := "redact"
			capUSD := int64(100)
			key := newKeyWithPolicy(t, store, &redact, nil, &capUSD)
			be := &spyBudgetEnforcer{reserveErr: errors.New("redis down")}
			mux := NewMux(newTestExecutor(t, &spyProvider{name: "spy"}), store, testAdminKey, WithBudgetEnforcer(be, budget.Defaults{}))
			rr := postChat(mux, key, body)
			if rr.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503", rr.Code)
			}
			out := logs.String()
			if !strings.Contains(out, `"pii_action":"redacted"`) || !strings.Contains(out, `"pii_count":2`) || !strings.Contains(out, `"pii_types":["cpf","email"]`) {
				t.Errorf("503 reserve log missing pii attrs: %s", out)
			}
			if strings.Contains(out, secretCPF) || strings.Contains(out, secretEmail) {
				t.Errorf("PII-14 raw PII leaked in 503 log: %s", out)
			}
		})
	})

	t.Run("PII-14 never writes raw PII or message content to headers, 422 body, or logs across all outcomes", func(t *testing.T) {
		secretCPF := "529.982.247-25"
		secretMsg := "unique-prompt-sentinel-value"
		body := `{"model":"mock","messages":[{"role":"user","content":"` + secretMsg + ` ` + secretCPF + `"}]}`
		cleanBody := `{"model":"mock","messages":[{"role":"user","content":"` + secretMsg + `"}]}`
		for _, tc := range []struct {
			name   string
			policy string
			req    string
			status int
		}{
			{"off", "off", body, http.StatusOK},
			{"none", "block", cleanBody, http.StatusOK},
			{"blocked", "block", body, http.StatusUnprocessableEntity},
			{"redacted", "redact", body, http.StatusOK},
		} {
			t.Run(tc.name, func(t *testing.T) {
				logs := captureLogs(t)
				store := newMemoryKeyStore()
				p := tc.policy
				key := newKeyWithPolicy(t, store, &p, nil, nil)
				mux := NewMux(newTestExecutor(t, &spyProvider{name: "spy"}), store, testAdminKey)
				rr := postChat(mux, key, tc.req)
				if rr.Code != tc.status {
					t.Fatalf("status = %d, want %d", rr.Code, tc.status)
				}
				for _, vals := range rr.Header() {
					for _, v := range vals {
						if strings.Contains(v, secretCPF) || strings.Contains(v, secretMsg) {
							t.Errorf("header leaked raw PII or content: %q", v)
						}
					}
				}
				if tc.status == http.StatusUnprocessableEntity && (strings.Contains(rr.Body.String(), secretCPF) || strings.Contains(rr.Body.String(), secretMsg)) {
					t.Errorf("422 body leaked raw PII or content: %s", rr.Body.String())
				}
				if strings.Contains(logs.String(), secretCPF) || strings.Contains(logs.String(), secretMsg) {
					t.Errorf("logs leaked raw PII or content: %s", logs.String())
				}
			})
		}
	})
}
