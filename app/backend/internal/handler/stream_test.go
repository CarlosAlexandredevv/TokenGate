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
)

type parsedSSEEvent struct {
	Event string
	Data  string
}

func parseSSEBody(body string) []parsedSSEEvent {
	var events []parsedSSEEvent
	blocks := strings.Split(body, "\n\n")
	for _, block := range blocks {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		var ev parsedSSEEvent
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(line, "event:") {
				ev.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				ev.Data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
		if ev.Data != "" || ev.Event != "" {
			events = append(events, ev)
		}
	}
	return events
}

type flushCountingRecorder struct {
	*httptest.ResponseRecorder
	flushes atomic.Int32
}

func newFlushCountingRecorder() *flushCountingRecorder {
	return &flushCountingRecorder{ResponseRecorder: httptest.NewRecorder()}
}

func (r *flushCountingRecorder) Flush() {
	r.flushes.Add(1)
	r.ResponseRecorder.Flush()
}

type streamInspectingProvider struct {
	name    string
	inner   *provider.Mock
	mu      sync.Mutex
	lastReq provider.ChatRequest
	calls   atomic.Int32
}

func (p *streamInspectingProvider) Name() string { return p.name }
func (p *streamInspectingProvider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (provider.ChatResponse, error) {
	p.calls.Add(1)
	p.mu.Lock()
	p.lastReq = req
	p.mu.Unlock()
	return p.inner.ChatCompletion(ctx, req)
}
func (p *streamInspectingProvider) ChatCompletionStream(ctx context.Context, req provider.ChatRequest) (provider.Stream, error) {
	p.calls.Add(1)
	p.mu.Lock()
	p.lastReq = req
	p.mu.Unlock()
	return p.inner.ChatCompletionStream(ctx, req)
}

func newStreamTestEnv(t *testing.T, providers []provider.Provider, keyRec apikey.Record, defaultPII string, withRedis bool) (http.Handler, *miniredis.Miniredis, *redis.Client, *stubUsageStore, breaker.Breaker) {
	t.Helper()

	var (
		mr         *miniredis.Miniredis
		rdb        *redis.Client
		br         breaker.Breaker
		rl         ratelimit.Limiter
		enforcer   budget.Enforcer
		usageStore *stubUsageStore
		opts       []Option
	)

	if withRedis {
		mr = miniredis.RunT(t)
		rdb = redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })

		var err error
		br, err = breaker.NewRedisBreaker(rdb, breaker.Config{
			FailureThreshold:  2,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        5 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewRedisBreaker err = %v", err)
		}

		fixedNow := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		rl, err = ratelimit.NewRedisLimiter(rdb, ratelimit.Config{
			Clock: func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("NewRedisLimiter err = %v", err)
		}

		usageStore = newStubUsageStore()
		pricing := budget.NewPricingCache(&stubPricingStore{
			data: map[string]budget.Price{
				"gpt-4o-mini": {InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 2_000_000},
			},
		}, budget.PricingConfig{
			Fallback: budget.Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 2_000_000},
		})
		enforcer, err = budget.NewRedisEnforcer(rdb, usageStore, pricing, budget.Config{
			Clock: func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("NewRedisEnforcer err = %v", err)
		}

		opts = append(opts,
			WithRateLimiter(rl, ratelimit.Limits{RPM: 100, TPM: 10000}),
			WithBudgetEnforcer(enforcer, budget.Defaults{MonthlyBudgetMicroUSD: 1_000_000}),
		)
	}

	if defaultPII != "" {
		opts = append(opts, WithDefaultPIIPolicy(defaultPII))
	}

	exec, err := fallback.New(fallback.Config{AttemptTimeout: 200 * time.Millisecond}, providers, br)
	if err != nil {
		t.Fatalf("fallback.New err = %v", err)
	}

	keyStore := newMemoryKeyStore(keyRec)

	mux := NewMux(exec, keyStore, "test-admin-key", opts...)
	return mux, mr, rdb, usageStore, br
}

func testStreamAPIKey(id, rawKey string) apikey.Record {
	return apikey.Record{
		ID:        id,
		TenantID:  "tenant-stream",
		Name:      "stream-key",
		KeyPrefix: rawKey[:10],
		KeyHash:   apikey.Hash(rawKey),
		CreatedAt: time.Now().UTC(),
	}
}

func TestStreamingSSE(t *testing.T) {
	const rawKey = "sk-gw-stream-test-key-0001"

	t.Run("SSE-01 and SSE-03 happy-path Mock SSE with headers, per-chunk flushing, include_usage true vs false, and DONE", func(t *testing.T) {
		mockProv := provider.NewMock(provider.MockConfig{
			Name:         "mock-primary",
			ResponseText: "Hello from streaming TokenGate",
		})
		keyRec := testStreamAPIKey("key-sse-01", rawKey)
		mux, mr, _, usageStore, _ := newStreamTestEnv(t, []provider.Provider{mockProv}, keyRec, pii.PolicyOff, true)

		rec := newFlushCountingRecorder()
		req := newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"say hello world\"}],\"stream\":true}", "Bearer "+rawKey)
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
			t.Errorf("Content-Type = %q, want text/event-stream", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("Cache-Control = %q, want no-cache", cc)
		}
		if conn := rec.Header().Get("Connection"); conn != "keep-alive" {
			t.Errorf("Connection = %q, want keep-alive", conn)
		}
		if xab := rec.Header().Get("X-Accel-Buffering"); xab != "no" {
			t.Errorf("X-Accel-Buffering = %q, want no", xab)
		}
		if rec.Header().Get("X-Gateway-Provider") != "mock-primary" {
			t.Errorf("X-Gateway-Provider = %q, want mock-primary", rec.Header().Get("X-Gateway-Provider"))
		}
		if rec.Header().Get("X-Gateway-Model") != "gpt-4o-mini" {
			t.Errorf("X-Gateway-Model = %q, want gpt-4o-mini", rec.Header().Get("X-Gateway-Model"))
		}
		if rec.Header().Get("X-Gateway-Fallback-Count") != "0" {
			t.Errorf("X-Gateway-Fallback-Count = %q, want 0", rec.Header().Get("X-Gateway-Fallback-Count"))
		}
		if rec.flushes.Load() < 5 {
			t.Errorf("flushes = %d, want >= 5 (per-chunk + DONE)", rec.flushes.Load())
		}

		events := parseSSEBody(rec.Body.String())
		if len(events) < 2 || events[len(events)-1].Data != "[DONE]" {
			t.Fatalf("expected terminal [DONE] event, got %+v", events)
		}

		var assembled strings.Builder
		for _, ev := range events[:len(events)-1] {
			var chunk provider.StreamChunk
			if err := json.Unmarshal([]byte(ev.Data), &chunk); err != nil {
				t.Fatalf("invalid chunk JSON %q: %v", ev.Data, err)
			}
			if chunk.Usage != nil {
				t.Errorf("expected usage stripped when include_usage is false/omitted, got %+v", chunk.Usage)
			}
			for _, ch := range chunk.Choices {
				assembled.WriteString(ch.Delta.Content)
			}
		}
		if assembled.String() != "Hello from streaming TokenGate" {
			t.Errorf("assembled = %q, want %q", assembled.String(), "Hello from streaming TokenGate")
		}

		// prompt "say hello world" (len 15 -> 4 tokens), completion "Hello from streaming TokenGate" (len 30 -> 8 tokens) -> 12 tokens
		// cost = 4*1 + 8*2 = 20 microUSD
		if got := mr.HGet("rl:key-sse-01:29974320", "tpm"); got != "12" {
			t.Errorf("redis tpm = %q, want 12", got)
		}
		if got := mr.HGet("budget:key-sse-01:2026-12", "spent_micro_usd"); got != "20" {
			t.Errorf("redis budget spent = %q, want 20", got)
		}
		if usageStore.addCalls.Load() != 1 {
			t.Errorf("PG AddUsage calls = %d, want 1", usageStore.addCalls.Load())
		}

		// include_usage: true -> final usage chunk forwarded before [DONE]
		rec2 := newFlushCountingRecorder()
		req2 := newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"say hello world\"}],\"stream\":true,\"stream_options\":{\"include_usage\":true}}", "Bearer "+rawKey)
		mux.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusOK {
			t.Fatalf("status 2 = %d, want 200", rec2.Code)
		}
		events2 := parseSSEBody(rec2.Body.String())
		if len(events2) < 3 || events2[len(events2)-1].Data != "[DONE]" {
			t.Fatalf("unexpected events2: %+v", events2)
		}
		var usageChunk provider.StreamChunk
		if err := json.Unmarshal([]byte(events2[len(events2)-2].Data), &usageChunk); err != nil {
			t.Fatalf("unmarshal usage chunk err = %v", err)
		}
		if usageChunk.Usage == nil || usageChunk.Usage.PromptTokens != 4 || usageChunk.Usage.CompletionTokens != 8 || usageChunk.Usage.TotalTokens != 12 {
			t.Errorf("forwarded usage chunk = %+v, want {4 8 12}", usageChunk.Usage)
		}
	})

	t.Run("SSE-01 and SSE-10 OpenAI-compatible httptest server streaming with exact usage and fallback estimation", func(t *testing.T) {
		var omitUsage atomic.Bool
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fl := w.(http.Flusher)
			_, _ = io.WriteString(w, ": ping\n\n")
			_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-oai\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o-mini\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"OpenAI \"},\"finish_reason\":null}]}\n\n")
			fl.Flush()
			_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-oai\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o-mini\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"streamed\"},\"finish_reason\":null}]}\n\n")
			fl.Flush()
			_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-oai\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o-mini\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
			fl.Flush()
			if !omitUsage.Load() {
				_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-oai\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o-mini\",\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":50,\"total_tokens\":150}}\n\n")
				fl.Flush()
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			fl.Flush()
		}))
		defer upstream.Close()

		oai, err := provider.NewOpenAICompatible(provider.OpenAIConfig{
			Name:    "openai-live",
			BaseURL: upstream.URL,
			APIKey:  "sk-live-secret-999",
		})
		if err != nil {
			t.Fatalf("NewOpenAICompatible err = %v", err)
		}

		// Case A: upstream provides exact usage (100 prompt, 50 completion -> 150 TPM, 200 microUSD)
		keyA := testStreamAPIKey("key-oai-exact", rawKey)
		muxA, mrA, _, _, _ := newStreamTestEnv(t, []provider.Provider{oai}, keyA, pii.PolicyOff, true)
		recA := httptest.NewRecorder()
		muxA.ServeHTTP(recA, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"stream\":true,\"stream_options\":{\"include_usage\":true}}", "Bearer "+rawKey))
		if recA.Code != http.StatusOK {
			t.Fatalf("status A = %d, body = %s", recA.Code, recA.Body.String())
		}
		if got := mrA.HGet("rl:key-oai-exact:29974320", "tpm"); got != "150" {
			t.Errorf("exact tpm = %q, want 150", got)
		}
		if got := mrA.HGet("budget:key-oai-exact:2026-12", "spent_micro_usd"); got != "200" {
			t.Errorf("exact budget spent = %q, want 200", got)
		}

		// Case B: upstream omits usage -> deterministic fallback estimation
		omitUsage.Store(true)
		keyB := testStreamAPIKey("key-oai-est", rawKey)
		muxB, mrB, _, _, _ := newStreamTestEnv(t, []provider.Provider{oai}, keyB, pii.PolicyOff, true)
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		defer slog.SetDefault(prev)

		recB := httptest.NewRecorder()
		muxB.ServeHTTP(recB, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"stream\":true}", "Bearer "+rawKey))
		if recB.Code != http.StatusOK {
			t.Fatalf("status B = %d, body = %s", recB.Code, recB.Body.String())
		}
		// Prompt: EstimatePromptTokens([user:"hello"]) = ceil((4+5)/4)+4 = 7; Completion: "OpenAI streamed" (15 -> 4) -> 11 tokens; cost = 7+8 = 15 microUSD
		if got := mrB.HGet("rl:key-oai-est:29974320", "tpm"); got != "11" {
			t.Errorf("estimated tpm = %q, want 11", got)
		}
		if got := mrB.HGet("budget:key-oai-est:2026-12", "spent_micro_usd"); got != "15" {
			t.Errorf("estimated budget spent = %q, want 15", got)
		}
		if !strings.Contains(logBuf.String(), "\"usage_source\":\"estimated\"") || !strings.Contains(logBuf.String(), "\"stream\":true") {
			t.Errorf("expected usage_source=estimated and stream=true in logs: %s", logBuf.String())
		}
	})

	t.Run("SSE-05 and SSE-06 pre-first-chunk fallback succeeds transparently; all-fail returns JSON and refunds TPM/budget", func(t *testing.T) {
		pFail := provider.NewMock(provider.MockConfig{Name: "primary-500", ErrorStatus: http.StatusInternalServerError})
		pOK := provider.NewMock(provider.MockConfig{Name: "backup-ok", ResponseText: "fallback works"})

		keyRec := testStreamAPIKey("key-fb-ok", rawKey)
		mux, _, _, _, _ := newStreamTestEnv(t, []provider.Provider{pFail, pOK}, keyRec, pii.PolicyOff, true)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"stream\":true}", "Bearer "+rawKey))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if rec.Header().Get("X-Gateway-Provider") != "backup-ok" || rec.Header().Get("X-Gateway-Fallback-Count") != "1" {
			t.Errorf("headers provider=%q fallback=%q, want backup-ok / 1", rec.Header().Get("X-Gateway-Provider"), rec.Header().Get("X-Gateway-Fallback-Count"))
		}

		// All fail before first chunk -> JSON error envelope, zero SSE frames, TPM & budget refunded
		keyFail := testStreamAPIKey("key-fb-allfail", rawKey)
		muxFail, mrFail, _, usageFail, _ := newStreamTestEnv(t, []provider.Provider{pFail}, keyFail, pii.PolicyOff, true)
		recFail := httptest.NewRecorder()
		muxFail.ServeHTTP(recFail, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"stream\":true}", "Bearer "+rawKey))
		if recFail.Code != http.StatusInternalServerError {
			t.Fatalf("all-fail status = %d, want 500", recFail.Code)
		}
		if ct := recFail.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("all-fail Content-Type = %q, want application/json", ct)
		}
		if strings.Contains(recFail.Body.String(), "data:") {
			t.Errorf("all-fail must not emit SSE frames: %s", recFail.Body.String())
		}
		if got := mrFail.HGet("rl:key-fb-allfail:29974320", "tpm"); got != "0" {
			t.Errorf("all-fail tpm = %q, want 0 (refunded)", got)
		}
		if got := mrFail.HGet("budget:key-fb-allfail:2026-12", "spent_micro_usd"); got != "0" {
			t.Errorf("all-fail budget spent = %q, want 0 (refunded)", got)
		}
		if usageFail.addCalls.Load() != 0 {
			t.Errorf("all-fail PG AddUsage calls = %d, want 0", usageFail.addCalls.Load())
		}
	})

	t.Run("SSE-07 mid-stream error does not fallback, emits SSE error event, trips breaker, and reconciles partial usage", func(t *testing.T) {
		pMidErr := provider.NewMock(provider.MockConfig{
			Name:             "primary-miderr",
			ResponseText:     "alpha beta gamma delta",
			MidStreamErrorAt: 3,
		})
		backup := &streamInspectingProvider{
			name:  "backup-unused",
			inner: provider.NewMock(provider.MockConfig{Name: "backup-unused", ResponseText: "should not run"}),
		}

		keyRec := testStreamAPIKey("key-miderr", rawKey)
		mux, mr, _, usageStore, _ := newStreamTestEnv(t, []provider.Provider{pMidErr, backup}, keyRec, pii.PolicyOff, true)

		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"stream\":true}", "Bearer "+rawKey))

		if rec.Code != http.StatusOK {
			t.Fatalf("mid-stream status = %d, want 200", rec.Code)
		}
		if backup.calls.Load() != 0 {
			t.Errorf("backup calls = %d, want 0 (no mid-stream fallback)", backup.calls.Load())
		}

		events := parseSSEBody(rec.Body.String())
		if len(events) != 3 {
			t.Fatalf("expected 2 data chunks + 1 error event, got %d: %+v", len(events), events)
		}
		last := events[len(events)-1]
		if last.Event != "error" || !strings.Contains(last.Data, "\"code\":\"stream_error\"") {
			t.Errorf("terminal event = %+v, want event:error with stream_error", last)
		}

		// Prompt est = 7, partial completion "alpha beta" (len 10 -> 3), total = 10; cost = 7*1 + 3*2 = 13
		if got := mr.HGet("rl:key-miderr:29974320", "tpm"); got != "10" {
			t.Errorf("mid-stream partial tpm = %q, want 10", got)
		}
		if got := mr.HGet("budget:key-miderr:2026-12", "spent_micro_usd"); got != "13" {
			t.Errorf("mid-stream partial budget spent = %q, want 13", got)
		}
		if usageStore.addCalls.Load() != 1 {
			t.Errorf("mid-stream PG AddUsage calls = %d, want 1", usageStore.addCalls.Load())
		}

		// Second mid-stream error opens the circuit (FailureThreshold = 2)
		rec2 := httptest.NewRecorder()
		mux.ServeHTTP(rec2, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"stream\":true}", "Bearer "+rawKey))
		// Third request skips OPEN primary-miderr and routes to backup-unused
		rec3 := httptest.NewRecorder()
		mux.ServeHTTP(rec3, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"stream\":true}", "Bearer "+rawKey))
		if rec3.Header().Get("X-Gateway-Provider") != "backup-unused" {
			t.Errorf("after 2 mid-stream failures, expected breaker OPEN and fallback to backup-unused, got %q", rec3.Header().Get("X-Gateway-Provider"))
		}
	})

	t.Run("SSE-08 client cancel mid-stream reconciles partial usage and does not trip circuit breaker", func(t *testing.T) {
		pSlow := provider.NewMock(provider.MockConfig{
			Name:         "primary-slow",
			ChunkDelay:   40 * time.Millisecond,
			ResponseText: "first second third fourth",
		})
		backup := &streamInspectingProvider{
			name:  "backup",
			inner: provider.NewMock(provider.MockConfig{Name: "backup", ResponseText: "backup"}),
		}

		keyRec := testStreamAPIKey("key-cancel", rawKey)
		mux, mr, _, usageStore, _ := newStreamTestEnv(t, []provider.Provider{pSlow, backup}, keyRec, pii.PolicyOff, true)

		for range 3 {
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				time.Sleep(15 * time.Millisecond)
				cancel()
			}()
			req := newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"stream\":true}", "Bearer "+rawKey).WithContext(ctx)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
		}

		if usageStore.addCalls.Load() != 3 {
			t.Errorf("PG AddUsage calls after 3 mid-stream cancels = %d, want 3", usageStore.addCalls.Load())
		}
		if spent, _ := strconv.ParseInt(mr.HGet("budget:key-cancel:2026-12", "spent_micro_usd"), 10, 64); spent <= 0 {
			t.Errorf("expected positive partial spend after mid-stream cancels, got %d", spent)
		}

		recOK := httptest.NewRecorder()
		mux.ServeHTTP(recOK, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hello\"}],\"stream\":true}", "Bearer "+rawKey))
		if recOK.Header().Get("X-Gateway-Provider") != "primary-slow" {
			t.Errorf("client cancels must not open breaker: got provider %q, want primary-slow", recOK.Header().Get("X-Gateway-Provider"))
		}
		if backup.calls.Load() != 0 {
			t.Errorf("backup calls = %d, want 0", backup.calls.Load())
		}
	})

	t.Run("SSE-09 and SSE-12 PII guardrail block/redact on streaming and safe structured logs", func(t *testing.T) {
		const rawEmail = "carlos.secret@example.com"
		spy := &streamInspectingProvider{
			name:  "mock-pii",
			inner: provider.NewMock(provider.MockConfig{Name: "mock-pii", ResponseText: "streamed safe reply"}),
		}

		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		defer slog.SetDefault(prev)

		// 1) Block policy -> 422 JSON, 0 upstream calls, 0 TPM/budget consumed
		blockPolicy := pii.PolicyBlock
		keyBlock := testStreamAPIKey("key-pii-block", rawKey)
		keyBlock.PIIPolicy = &blockPolicy
		muxBlock, mrBlock, _, _, _ := newStreamTestEnv(t, []provider.Provider{spy}, keyBlock, pii.PolicyOff, true)

		recBlock := httptest.NewRecorder()
		muxBlock.ServeHTTP(recBlock, newBudgetChatReq(fmt.Sprintf("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"email me at %s\"}],\"stream\":true}", rawEmail), "Bearer "+rawKey))
		if recBlock.Code != http.StatusUnprocessableEntity {
			t.Fatalf("block status = %d, want 422", recBlock.Code)
		}
		if spy.calls.Load() != 0 {
			t.Errorf("blocked stream called upstream %d times, want 0", spy.calls.Load())
		}
		if mrBlock.Exists("rl:key-pii-block:29974320") {
			t.Errorf("blocked stream must not consume rate limit")
		}

		// 2) Redact policy -> redacted prompt sent upstream, SSE 200, PII headers set, zero raw PII in logs
		redactPolicy := pii.PolicyRedact
		keyRedact := testStreamAPIKey("key-pii-redact", rawKey)
		keyRedact.PIIPolicy = &redactPolicy
		muxRedact, _, _, _, _ := newStreamTestEnv(t, []provider.Provider{spy}, keyRedact, pii.PolicyOff, true)

		recRedact := httptest.NewRecorder()
		muxRedact.ServeHTTP(recRedact, newBudgetChatReq(fmt.Sprintf("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"email me at %s\"}],\"stream\":true}", rawEmail), "Bearer "+rawKey))
		if recRedact.Code != http.StatusOK {
			t.Fatalf("redact status = %d, want 200", recRedact.Code)
		}
		if recRedact.Header().Get("X-Gateway-PII-Action") != pii.ActionRedacted || recRedact.Header().Get("X-Gateway-PII-Count") != "1" {
			t.Errorf("PII headers = %q / %q, want redacted / 1", recRedact.Header().Get("X-Gateway-PII-Action"), recRedact.Header().Get("X-Gateway-PII-Count"))
		}
		spy.mu.Lock()
		forwarded := spy.lastReq.Messages[0].Content
		spy.mu.Unlock()
		if strings.Contains(forwarded, rawEmail) || !strings.Contains(forwarded, "[EMAIL_1]") {
			t.Errorf("forwarded prompt = %q, want [EMAIL_1] without raw email", forwarded)
		}

		logs := logBuf.String()
		for _, forbidden := range []string{rawEmail, "streamed safe reply"} {
			if strings.Contains(logs, forbidden) {
				t.Errorf("logs leaked sensitive text %q: %s", forbidden, logs)
			}
		}
		for _, required := range []string{"\"stream\":true", "\"ttft_ms\":", "\"usage_source\":\"upstream\"", "\"pii_action\":\"redacted\""} {
			if !strings.Contains(logs, required) {
				t.Errorf("logs missing %s: %s", required, logs)
			}
		}
	})

	t.Run("SSE-10 rate limit 429 and budget 402 enforce pre-flight on streaming", func(t *testing.T) {
		mockProv := provider.NewMock(provider.MockConfig{Name: "mock", ResponseText: "ok"})

		// Budget 402
		tinyBudget := int64(1)
		keyBud := testStreamAPIKey("key-bud-402", rawKey)
		keyBud.MonthlyBudgetMicroUSD = &tinyBudget
		muxBud, _, _, _, _ := newStreamTestEnv(t, []provider.Provider{mockProv}, keyBud, pii.PolicyOff, true)
		rec402 := httptest.NewRecorder()
		muxBud.ServeHTTP(rec402, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"this prompt costs more than 1 microdollar\"}],\"stream\":true}", "Bearer "+rawKey))
		if rec402.Code != http.StatusPaymentRequired || rec402.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("budget exceeded: status=%d ct=%q, want 402 application/json", rec402.Code, rec402.Header().Get("Content-Type"))
		}

		// Rate limit 429
		rpmOne := 1
		keyRL := testStreamAPIKey("key-rl-429", rawKey)
		keyRL.RPMLimit = &rpmOne
		muxRL, _, _, _, _ := newStreamTestEnv(t, []provider.Provider{mockProv}, keyRL, pii.PolicyOff, true)
		rec1 := httptest.NewRecorder()
		muxRL.ServeHTTP(rec1, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"stream\":true}", "Bearer "+rawKey))
		if rec1.Code != http.StatusOK {
			t.Fatalf("first req status = %d, want 200", rec1.Code)
		}
		rec2 := httptest.NewRecorder()
		muxRL.ServeHTTP(rec2, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"stream\":true}", "Bearer "+rawKey))
		if rec2.Code != http.StatusTooManyRequests || rec2.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("second req: status=%d ct=%q, want 429 application/json", rec2.Code, rec2.Header().Get("Content-Type"))
		}
	})

	t.Run("SSE-11 concurrent streaming requests under -race reconcile Redis TPM and budget accurately", func(t *testing.T) {
		mockProv := provider.NewMock(provider.MockConfig{
			Name:         "mock-concurrent",
			ResponseText: "Hello concurrent world",
		})
		keyRec := testStreamAPIKey("key-concurrent", rawKey)
		mux, mr, _, usageStore, _ := newStreamTestEnv(t, []provider.Provider{mockProv}, keyRec, pii.PolicyOff, true)

		const workers = 16
		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, newBudgetChatReq("{\"model\":\"gpt-4o-mini\",\"messages\":[{\"role\":\"user\",\"content\":\"ping test\"}],\"stream\":true}", "Bearer "+rawKey))
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent status = %d, want 200", rec.Code)
					return
				}
				events := parseSSEBody(rec.Body.String())
				if len(events) < 2 || events[len(events)-1].Data != "[DONE]" {
					t.Errorf("concurrent stream missing [DONE]: %d events", len(events))
				}
			}()
		}
		wg.Wait()

		// Each request: prompt "ping test" (len 9 -> 3 tokens), completion "Hello concurrent world" (len 22 -> 6 tokens) -> 9 tokens
		// Cost per req = 3*1 + 6*2 = 15 microUSD -> 16 * 9 = 144 TPM, 16 * 15 = 240 microUSD
		if got := mr.HGet("rl:key-concurrent:29974320", "tpm"); got != "144" {
			t.Errorf("concurrent tpm = %q, want 144", got)
		}
		if got := mr.HGet("budget:key-concurrent:2026-12", "spent_micro_usd"); got != "240" {
			t.Errorf("concurrent budget spent = %q, want 240", got)
		}
		if usageStore.addCalls.Load() != workers {
			t.Errorf("concurrent PG AddUsage calls = %d, want %d", usageStore.addCalls.Load(), workers)
		}
	})
}
