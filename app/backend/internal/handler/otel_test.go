package handler

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/budget"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/CarlosAlexandredevv/TokenGate/internal/pii"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func newTestObservability(t *testing.T) (*observability.Provider, *tracetest.InMemoryExporter, *sdkmetric.ManualReader) {
	t.Helper()
	spanExp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	obs, err := observability.NewForTesting(tp, mp)
	if err != nil {
		t.Fatalf("NewForTesting: %v", err)
	}
	return obs, spanExp, reader
}

func findSpanByName(spans tracetest.SpanStubs, name string) (tracetest.SpanStub, bool) {
	for _, s := range spans {
		if s.Name == name {
			return s, true
		}
	}
	return tracetest.SpanStub{}, false
}

func spanAttrValue(s tracetest.SpanStub, key string) (attribute.Value, bool) {
	for _, kv := range s.Attributes {
		if string(kv.Key) == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}

func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	out := make(map[string]metricdata.Metrics)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

func TestOTEL04TraceparentPropagationAndRequestID(t *testing.T) {
	obs, spanExp, reader := newTestObservability(t)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	rl, err := ratelimit.NewRedisLimiter(rdb, ratelimit.Config{})
	if err != nil {
		t.Fatalf("NewRedisLimiter: %v", err)
	}
	usageStore := newStubUsageStore()
	pricingStore := &stubPricingStore{data: map[string]budget.Price{"gpt-4o-mini": {InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 3_000_000}}}
	pCache := budget.NewPricingCache(pricingStore, budget.PricingConfig{Fallback: budget.Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 3_000_000}})
	enf, err := budget.NewRedisEnforcer(rdb, usageStore, pCache, budget.Config{})
	if err != nil {
		t.Fatalf("NewRedisEnforcer: %v", err)
	}

	br, err := breaker.NewRedisBreaker(rdb, breaker.Config{
		FailureThreshold:  2,
		Cooldown:          10 * time.Second,
		HalfOpenMaxProbes: 1,
		ProbeLease:        5 * time.Second,
		Observability:     obs,
	})
	if err != nil {
		t.Fatalf("NewRedisBreaker: %v", err)
	}

	exec, err := fallback.New(fallback.Config{
		AttemptTimeout: 2 * time.Second,
		Observability:  obs,
	}, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "mock"})}, br)
	if err != nil {
		t.Fatalf("fallback.New: %v", err)
	}

	rawKey := "sk-gw-traceparent-test-key"
	ks := newMemoryKeyStore(apikey.Record{
		ID:                    "key-otel-1",
		TenantID:              "tenant-otel-1",
		KeyPrefix:             "sk-gw-tr",
		KeyHash:               apikey.Hash(rawKey),
		Status:                apikey.StatusActive,
		AllowedModels:         []string{"*"},
		MonthlyBudgetMicroUSD: otelInt64Ptr(10_000_000),
		PIIPolicy:             otelStrPtr(pii.PolicyRedact),
	})

	telRec := &recordingEmitter{}
	mux := NewMux(
		exec,
		ks,
		"admin-secret",
		WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 10000}),
		WithBudgetEnforcer(enf, budget.Defaults{MonthlyBudgetMicroUSD: 10_000_000}),
		WithDefaultPIIPolicy(pii.PolicyRedact),
		WithTelemetry(telRec),
		WithObservability(obs),
	)

	const incomingTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	const incomingParentSpanID = "00f067aa0ba902b7"
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hello world"}]}`))
	req.Header.Set("Authorization", "Bearer "+rawKey)
	req.Header.Set("X-Request-Id", "req-otel-123")
	req.Header.Set("traceparent", fmt.Sprintf("00-%s-%s-01", incomingTraceID, incomingParentSpanID))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	spans := spanExp.GetSpans()
	requiredSpans := []string{
		"POST /v1/chat/completions",
		"tokengate.auth",
		"tokengate.pii",
		"tokengate.ratelimit",
		"tokengate.budget",
		"tokengate.fallback.execute",
		"tokengate.provider.attempt",
	}
	for _, name := range requiredSpans {
		s, ok := findSpanByName(spans, name)
		if !ok {
			t.Fatalf("missing expected span %q; got %d spans", name, len(spans))
		}
		if s.SpanContext.TraceID().String() != incomingTraceID {
			t.Errorf("span %q trace ID = %s, want %s", name, s.SpanContext.TraceID().String(), incomingTraceID)
		}
	}

	root, _ := findSpanByName(spans, "POST /v1/chat/completions")
	if root.Parent.SpanID().String() != incomingParentSpanID {
		t.Errorf("root parent span ID = %s, want %s", root.Parent.SpanID().String(), incomingParentSpanID)
	}
	if v, ok := spanAttrValue(root, "request.id"); !ok || v.AsString() != "req-otel-123" {
		t.Errorf("root span missing request.id=req-otel-123, got %v (%v)", v, ok)
	}
	if v, ok := spanAttrValue(root, "http.response.status_code"); !ok || v.AsInt64() != 200 {
		t.Errorf("root span http.response.status_code = %v, want 200", v)
	}

	// Telemetry event should carry traceparent linked to the incoming trace ID.
	events := telRec.Events()
	if len(events) != 1 || !strings.Contains(events[0].TraceParent, incomingTraceID) {
		t.Errorf("expected telemetry event to carry traceparent with trace ID %s, got %+v", incomingTraceID, events)
	}

	metrics := collectMetrics(t, reader)
	for _, mName := range []string{"tokengate.requests.total", "tokengate.request.duration", "tokengate.upstream.duration", "tokengate.tokens.total"} {
		if _, ok := metrics[mName]; !ok {
			t.Errorf("expected metric %q to be recorded", mName)
		}
	}
}

func TestOTEL05FallbackCircuitBreakerAndSSEStreamSpansAndMetrics(t *testing.T) {
	obs, spanExp, reader := newTestObservability(t)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	br, err := breaker.NewRedisBreaker(rdb, breaker.Config{
		FailureThreshold:  1,
		Cooldown:          30 * time.Second,
		HalfOpenMaxProbes: 1,
		ProbeLease:        5 * time.Second,
		Observability:     obs,
	})
	if err != nil {
		t.Fatalf("NewRedisBreaker: %v", err)
	}

	primary := provider.NewMock(provider.MockConfig{Name: "primary", ErrorStatus: http.StatusInternalServerError})
	backup := provider.NewMock(provider.MockConfig{Name: "backup", ResponseText: "ok from backup"})
	exec, err := fallback.New(fallback.Config{
		AttemptTimeout: 2 * time.Second,
		Observability:  obs,
	}, []provider.Provider{primary, backup}, br)
	if err != nil {
		t.Fatalf("fallback.New: %v", err)
	}

	rawKey := "sk-gw-stream-fallback-key"
	ks := newMemoryKeyStore(apikey.Record{
		ID:            "key-otel-2",
		TenantID:      "tenant-otel-2",
		KeyPrefix:     "sk-gw-st",
		KeyHash:       apikey.Hash(rawKey),
		Status:        apikey.StatusActive,
		AllowedModels: []string{"*"},
	})
	mux := NewMux(exec, ks, "admin-secret", WithObservability(obs))

	// 1) Non-streaming request triggers primary 500 -> circuit opens -> fallback to backup.
	req1 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
	req1.Header.Set("Authorization", "Bearer "+rawKey)
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("req1 expected 200, got %d: %s", rec1.Code, rec1.Body.String())
	}

	// 2) Streaming request skips open primary circuit and streams from backup.
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"stream please"}]}`))
	req2.Header.Set("Authorization", "Bearer "+rawKey)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("req2 expected 200, got %d: %s", rec2.Code, rec2.Body.String())
	}

	spans := spanExp.GetSpans()
	streamSpan, ok := findSpanByName(spans, "tokengate.stream")
	if !ok {
		t.Fatalf("expected tokengate.stream span")
	}
	if v, ok := spanAttrValue(streamSpan, "stream.chunk_count"); !ok || v.AsInt64() < 1 {
		t.Errorf("expected stream.chunk_count >= 1, got %v", v)
	}
	if v, ok := spanAttrValue(streamSpan, "stream.outcome"); !ok || v.AsString() != "success" {
		t.Errorf("expected stream.outcome=success, got %v", v)
	}

	metrics := collectMetrics(t, reader)
	for _, mName := range []string{
		"tokengate.fallbacks.total",
		"tokengate.circuit_breaker.transitions.total",
		"tokengate.circuit_breaker.state",
		"tokengate.upstream.duration",
		"tokengate.requests.total",
		"tokengate.tokens.total",
	} {
		if _, ok := metrics[mName]; !ok {
			t.Errorf("expected metric %q to be recorded", mName)
		}
	}
}

func TestOTEL06GuardrailRejectionsAndAuthErrors(t *testing.T) {
	obs, spanExp, reader := newTestObservability(t)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	rl, _ := ratelimit.NewRedisLimiter(rdb, ratelimit.Config{})
	usageStore := newStubUsageStore()
	pricingStore := &stubPricingStore{data: map[string]budget.Price{"gpt-4o-mini": {InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 3_000_000}}}
	pCache := budget.NewPricingCache(pricingStore, budget.PricingConfig{Fallback: budget.Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 3_000_000}})
	enf, _ := budget.NewRedisEnforcer(rdb, usageStore, pCache, budget.Config{})
	exec, _ := fallback.New(fallback.Config{AttemptTimeout: 2 * time.Second, Observability: obs}, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "mock"})}, nil)

	keyPII := "sk-gw-guardrail-pii"
	keyRL := "sk-gw-guardrail-rl"
	keyBudget := "sk-gw-guardrail-budget"
	ks := newMemoryKeyStore(
		apikey.Record{ID: "k-pii", TenantID: "t1", KeyPrefix: "sk-gw-pi", KeyHash: apikey.Hash(keyPII), Status: apikey.StatusActive, AllowedModels: []string{"*"}, PIIPolicy: otelStrPtr(pii.PolicyBlock)},
		apikey.Record{ID: "k-rl", TenantID: "t1", KeyPrefix: "sk-gw-rl", KeyHash: apikey.Hash(keyRL), Status: apikey.StatusActive, AllowedModels: []string{"*"}, RPMLimit: otelIntPtr(1), TPMLimit: otelIntPtr(10000)},
		apikey.Record{ID: "k-bud", TenantID: "t1", KeyPrefix: "sk-gw-bu", KeyHash: apikey.Hash(keyBudget), Status: apikey.StatusActive, AllowedModels: []string{"*"}, MonthlyBudgetMicroUSD: otelInt64Ptr(1)},
	)
	mux := NewMux(exec, ks, "admin-secret",
		WithRateLimiter(rl, ratelimit.Limits{RPM: 60, TPM: 10000}),
		WithBudgetEnforcer(enf, budget.Defaults{}),
		WithObservability(obs),
	)

	// 401 Auth rejection
	r401 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString("{}"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r401)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// 422 PII block
	r422 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"contact bob@example.com"}]}`))
	r422.Header.Set("Authorization", "Bearer "+keyPII)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, r422)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d", rec.Code)
	}

	// 429 Rate limit (first passes, second blocked)
	for i := 0; i < 2; i++ {
		r429 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hello"}]}`))
		r429.Header.Set("Authorization", "Bearer "+keyRL)
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, r429)
		if i == 1 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on second request, got %d", rec.Code)
		}
	}

	// 402 Budget exceeded (tiny 1 microUSD cap)
	r402 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"this message exceeds a one micro dollar budget cap easily"}]}`))
	r402.Header.Set("Authorization", "Bearer "+keyBudget)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, r402)
	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("expected 402, got %d", rec.Code)
	}

	spans := spanExp.GetSpans()
	for _, sName := range []string{"tokengate.auth", "tokengate.pii", "tokengate.ratelimit", "tokengate.budget"} {
		if _, ok := findSpanByName(spans, sName); !ok {
			t.Errorf("expected span %q", sName)
		}
	}

	metrics := collectMetrics(t, reader)
	for _, mName := range []string{
		"tokengate.pii.events.total",
		"tokengate.ratelimit.rejections.total",
		"tokengate.budget.rejections.total",
	} {
		if _, ok := metrics[mName]; !ok {
			t.Errorf("expected metric %q to be recorded", mName)
		}
	}
}

func TestOTEL08PrivacyNoLeakInvariant(t *testing.T) {
	obs, spanExp, reader := newTestObservability(t)

	exec, _ := fallback.New(fallback.Config{
		AttemptTimeout: 2 * time.Second,
		Observability:  obs,
	}, []provider.Provider{provider.NewMock(provider.MockConfig{Name: "mock"})}, nil)

	const (
		validSecretKey   = "sk-gw-super-secret-virtual-key-9999"
		invalidSecretKey = "sk-gw-invalid-secret-token-7777"
		sensitiveEmail   = "alice.secret@example.com"
		sensitiveCPF     = "52998224725"
		sensitivePhone   = "11987654321"
		promptPhrase     = "confidential-prompt-phrase-xyz"
	)

	ks := newMemoryKeyStore(
		apikey.Record{ID: "key-priv-redact", TenantID: "t-priv", KeyPrefix: "sk-gw-su", KeyHash: apikey.Hash(validSecretKey), Status: apikey.StatusActive, AllowedModels: []string{"*"}, PIIPolicy: otelStrPtr(pii.PolicyRedact)},
	)
	mux := NewMux(exec, ks, "admin-secret", WithObservability(obs))

	body := fmt.Sprintf(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"%s %s %s %s"}]}`,
		promptPhrase, sensitiveEmail, sensitiveCPF, sensitivePhone)

	// 1) Valid request with PII redaction.
	r1 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	r1.Header.Set("Authorization", "Bearer "+validSecretKey)
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, r1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec1.Code, rec1.Body.String())
	}

	// 2) Invalid Bearer token rejection.
	r2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	r2.Header.Set("Authorization", "Bearer "+invalidSecretKey)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, r2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec2.Code)
	}

	forbidden := []string{
		validSecretKey,
		invalidSecretKey,
		apikey.Hash(validSecretKey),
		sensitiveEmail,
		sensitiveCPF,
		sensitivePhone,
		promptPhrase,
	}

	// Check every span name, attribute key/value, status description, and event.
	for _, s := range spanExp.GetSpans() {
		checkNoLeak(t, "span.name", s.Name, forbidden)
		checkNoLeak(t, "span.status", s.Status.Description, forbidden)
		for _, kv := range s.Attributes {
			checkNoLeak(t, "span.attr.key", string(kv.Key), forbidden)
			checkNoLeak(t, "span.attr.val", kv.Value.Emit(), forbidden)
		}
		for _, ev := range s.Events {
			checkNoLeak(t, "span.event.name", ev.Name, forbidden)
			for _, kv := range ev.Attributes {
				checkNoLeak(t, "span.event.attr.key", string(kv.Key), forbidden)
				checkNoLeak(t, "span.event.attr.val", kv.Value.Emit(), forbidden)
			}
		}
	}

	// Check every metric name and attribute key/value.
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			checkNoLeak(t, "metric.name", m.Name, forbidden)
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						checkNoLeak(t, "metric.attr", string(kv.Key)+"="+kv.Value.Emit(), forbidden)
					}
				}
			case metricdata.Gauge[int64]:
				for _, dp := range data.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						checkNoLeak(t, "metric.attr", string(kv.Key)+"="+kv.Value.Emit(), forbidden)
					}
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						checkNoLeak(t, "metric.attr", string(kv.Key)+"="+kv.Value.Emit(), forbidden)
					}
				}
			}
		}
	}
}

func checkNoLeak(t *testing.T, where, value string, forbidden []string) {
	t.Helper()
	for _, secret := range forbidden {
		if strings.Contains(value, secret) {
			t.Fatalf("PRIVACY LEAK in %s: found %q inside %q", where, secret, value)
		}
	}
}

func otelIntPtr(v int) *int { return &v }

func otelInt64Ptr(v int64) *int64 { return &v }
func otelStrPtr(v string) *string { return &v }
