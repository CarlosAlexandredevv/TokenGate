package observability

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestOTEL01NoopDefaultAndSafeShutdown(t *testing.T) {
	ctx := context.Background()

	// Default config is disabled/noop.
	cfg := DefaultConfig(DefaultGatewayServiceName)
	if cfg.Enabled {
		t.Fatalf("expected DefaultConfig to be disabled by default")
	}

	p, err := Setup(ctx, cfg)
	if err != nil {
		t.Fatalf("Setup(default noop) failed: %v", err)
	}
	if p.Enabled() {
		t.Fatalf("expected noop provider Enabled() == false")
	}
	if p.Tracer() == nil || p.Meter() == nil || p.Propagator() == nil || p.Instruments() == nil {
		t.Fatalf("expected non-nil tracer, meter, propagator, and instruments in noop mode")
	}

	_, span := p.Tracer().Start(ctx, "noop.span")
	span.End()
	p.Instruments().RecordRequest(ctx, "mock", "gpt-4o-mini", 200, false, "success", 10*time.Millisecond)

	if err := p.Shutdown(ctx); err != nil {
		t.Fatalf("noop Shutdown failed: %v", err)
	}

	// Nil receiver safety.
	var nilProvider *Provider
	if nilProvider.Enabled() {
		t.Fatalf("nil Provider should report Enabled() == false")
	}
	if nilProvider.Tracer() == nil || nilProvider.Meter() == nil || nilProvider.Propagator() == nil || nilProvider.Instruments() == nil {
		t.Fatalf("nil Provider helpers must never return nil")
	}
	if err := nilProvider.Shutdown(ctx); err != nil {
		t.Fatalf("nil Provider Shutdown failed: %v", err)
	}
}

func TestOTEL02ConfigValidationAndExporters(t *testing.T) {
	t.Run("stdout exporters setup and shutdown", func(t *testing.T) {
		ctx := context.Background()
		cfg := Config{
			Enabled:            true,
			ServiceName:        "tokengate-test",
			ServiceVersion:     "0.1.0",
			TracesExporter:     ExporterStdout,
			MetricsExporter:    ExporterStdout,
			TracesSampleRatio:  1.0,
			MetricExportPeriod: 10 * time.Second,
		}
		p, err := Setup(ctx, cfg)
		if err != nil {
			t.Fatalf("Setup(stdout) failed: %v", err)
		}
		if !p.Enabled() {
			t.Fatalf("expected stdout provider Enabled() == true")
		}
		if err := p.Shutdown(ctx); err != nil {
			t.Fatalf("stdout Shutdown failed: %v", err)
		}
	})

	t.Run("enabled with both exporters none falls back to noop", func(t *testing.T) {
		p, err := Setup(context.Background(), Config{
			Enabled:         true,
			TracesExporter:  ExporterNone,
			MetricsExporter: ExporterNone,
		})
		if err != nil {
			t.Fatalf("Setup(none) failed: %v", err)
		}
		if p.Enabled() {
			t.Fatalf("expected Enabled() == false when both exporters are none")
		}
		if err := p.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown failed: %v", err)
		}
	})

	t.Run("validation rejects invalid exporters, protocol, endpoint, and sampler", func(t *testing.T) {
		cases := []Config{
			{Enabled: true, TracesExporter: "jaeger"},
			{Enabled: true, MetricsExporter: "prometheus"},
			{Enabled: true, TracesExporter: ExporterOTLP, OTLPProtocol: "thrift"},
			{Enabled: true, TracesExporter: ExporterOTLP, OTLPProtocol: ProtocolHTTP, OTLPEndpoint: "localhost:4318"},
			{Enabled: true, TracesExporter: ExporterOTLP, OTLPProtocol: ProtocolGRPC, OTLPEndpoint: "invalid-no-port"},
			{Enabled: true, TracesExporter: ExporterStdout, TracesSampleRatio: 1.5},
			{Enabled: true, TracesExporter: ExporterStdout, TracesSampleRatio: -0.1},
		}
		for i, tc := range cases {
			if _, err := tc.NormalizeAndValidate(); err == nil {
				t.Errorf("case %d (%+v): expected validation error, got nil", i, tc)
			}
		}
	})

	t.Run("valid gRPC and HTTP endpoints normalize", func(t *testing.T) {
		c1, err := (Config{Enabled: true, OTLPProtocol: ProtocolGRPC}).NormalizeAndValidate()
		if err != nil || c1.OTLPEndpoint != DefaultOTLPGRPCEndpoint {
			t.Fatalf("unexpected gRPC normalization: cfg=%+v err=%v", c1, err)
		}
		c2, err := (Config{Enabled: true, OTLPProtocol: ProtocolHTTP}).NormalizeAndValidate()
		if err != nil || c2.OTLPEndpoint != DefaultOTLPHTTPEndpoint {
			t.Fatalf("unexpected HTTP normalization: cfg=%+v err=%v", c2, err)
		}
	})
}

func TestOTEL03InMemoryMetricsAndHelpers(t *testing.T) {
	ctx := context.Background()
	spanExp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExp))
	defer func() { _ = tp.Shutdown(ctx) }()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(ctx) }()

	obs, err := NewForTesting(tp, mp)
	if err != nil {
		t.Fatalf("NewForTesting failed: %v", err)
	}

	inst := obs.Instruments()
	inst.RecordRequest(ctx, "mock", "gpt-4o-mini", 200, false, "success", 25*time.Millisecond)
	inst.RecordUpstreamAttempt(ctx, "mock", "gpt-4o-mini", false, "success", 12*time.Millisecond)
	inst.RecordTokens(ctx, "mock", "gpt-4o-mini", 10, 20, 30)
	inst.RecordFallback(ctx, "primary", "backup", "upstream_5xx")
	inst.RecordRateLimitRejection(ctx, "rpm", "gpt-4o-mini")
	inst.RecordBudgetRejection(ctx, "budget_exceeded", "gpt-4o-mini")
	inst.RecordPIIEvents(ctx, "redact", []string{"email", "cpf"})
	inst.RecordCircuitBreakerTransition(ctx, "primary", "closed", "open")
	inst.RecordWorkerConsumed(ctx, "stream", 5)
	inst.RecordWorkerBatchFlush(ctx, 5, 15*time.Millisecond, nil)
	inst.RecordWorkerBatchFlush(ctx, 0, 5*time.Millisecond, errors.New("db down"))
	inst.RecordWorkerDLQ(ctx, "malformed", 1)
	inst.RecordWorkerRetry(ctx, 2)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect failed: %v", err)
	}

	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}

	expected := []string{
		"tokengate.requests.total",
		"tokengate.request.duration",
		"tokengate.upstream.duration",
		"tokengate.tokens.total",
		"tokengate.fallbacks.total",
		"tokengate.ratelimit.rejections.total",
		"tokengate.budget.rejections.total",
		"tokengate.pii.events.total",
		"tokengate.circuit_breaker.transitions.total",
		"tokengate.circuit_breaker.state",
		"tokengate.worker.events.consumed.total",
		"tokengate.worker.events.persisted.total",
		"tokengate.worker.events.dlq.total",
		"tokengate.worker.batch.flush.duration",
		"tokengate.worker.db.errors.total",
		"tokengate.worker.retries.total",
	}
	for _, name := range expected {
		if !seen[name] {
			t.Errorf("expected metric %q to be recorded", name)
		}
	}

	if CircuitStateValue("closed") != 0 || CircuitStateValue("half-open") != 1 || CircuitStateValue("open") != 2 {
		t.Errorf("unexpected CircuitStateValue mapping")
	}
	if StatusClass(200) != "2xx" || StatusClass(429) != "4xx" || StatusClass(503) != "5xx" || StatusClass(0) != "canceled" {
		t.Errorf("unexpected StatusClass mapping")
	}
}
