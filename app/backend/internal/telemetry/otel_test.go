package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestOTEL07WorkerSpansLinksAndMetrics(t *testing.T) {
	ctx := context.Background()
	spanExp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExp))
	defer func() { _ = tp.Shutdown(ctx) }()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(ctx) }()

	obs, err := observability.NewForTesting(tp, mp)
	if err != nil {
		t.Fatalf("NewForTesting: %v", err)
	}

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	store := newMemoryStore()
	w, err := NewWorker(rdb, store, WorkerConfig{
		StreamKey:     "tokengate:test:otel:events",
		DLQStreamKey:  "tokengate:test:otel:dlq",
		GroupName:     "otel-group",
		ConsumerName:  "otel-worker-1",
		BatchSize:     2,
		FlushInterval: 50 * time.Millisecond,
		BlockTimeout:  50 * time.Millisecond,
		MaxRetries:    3,
		ClaimMinIdle:  150 * time.Millisecond,
		ClaimInterval: 60 * time.Millisecond,
		WriteTimeout:  1 * time.Second,
		Observability: obs,
	})
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}

	if err := w.EnsureGroup(ctx); err != nil {
		t.Fatalf("EnsureGroup: %v", err)
	}

	const producerTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	const producerSpanID = "00f067aa0ba902b7"
	ev := sampleEvent("req-otel-1")
	ev.TraceParent = "00-" + producerTraceID + "-" + producerSpanID + "-01"
	payload, _ := json.Marshal(ev)

	// 1) Publish one valid event with traceparent and one poison message.
	if err := rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: "tokengate:test:otel:events",
		Values: map[string]any{"event_id": ev.EventID, "payload": string(payload)},
	}).Err(); err != nil {
		t.Fatalf("XAdd valid: %v", err)
	}
	if err := rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: "tokengate:test:otel:events",
		Values: map[string]any{"event_id": "poison", "payload": "{invalid-json"},
	}).Err(); err != nil {
		t.Fatalf("XAdd poison: %v", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- w.Run(runCtx)
	}()

	var (
		stopOnce sync.Once
		runErr   error
	)
	stopWorker := func() error {
		stopOnce.Do(func() {
			cancel()
			runErr = <-done
		})
		return runErr
	}
	defer func() { _ = stopWorker() }()

	waitForOtel(t, 2*time.Second, func() bool {
		st := w.Stats()
		return st.Persisted == 1 && st.DLQed == 1
	})

	// 2) Inject one transient DB error to verify retry + DB error metrics and error span.
	store.mu.Lock()
	store.failErr = errors.New("temporary pg outage")
	store.failUntil = store.insertCalls + 1
	store.mu.Unlock()

	ev2 := sampleEvent("req-otel-2")
	payload2, _ := json.Marshal(ev2)
	if err := rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: "tokengate:test:otel:events",
		Values: map[string]any{"event_id": ev2.EventID, "payload": string(payload2)},
	}).Err(); err != nil {
		t.Fatalf("XAdd ev2: %v", err)
	}

	waitForOtel(t, 2*time.Second, func() bool {
		return w.Stats().BatchErrors >= 1
	})
	waitForOtel(t, 2*time.Second, func() bool {
		mr.FastForward(200 * time.Millisecond)
		return w.Stats().Persisted >= 2
	})

	if err := stopWorker(); err != nil {
		t.Fatalf("worker.Run: %v", err)
	}

	spans := spanExp.GetSpans()
	var foundFlushWithLink, foundDBInsert bool
	for _, s := range spans {
		if s.Name == "tokengate.worker.flush_batch" && s.SpanKind == trace.SpanKindConsumer {
			for _, link := range s.Links {
				if link.SpanContext.TraceID().String() == producerTraceID && link.SpanContext.SpanID().String() == producerSpanID {
					foundFlushWithLink = true
				}
			}
		}
		if s.Name == "tokengate.worker.db.insert_batch" && s.SpanKind == trace.SpanKindClient {
			foundDBInsert = true
		}
	}
	if !foundFlushWithLink {
		t.Errorf("expected tokengate.worker.flush_batch consumer span with W3C trace link to %s/%s", producerTraceID, producerSpanID)
	}
	if !foundDBInsert {
		t.Errorf("expected tokengate.worker.db.insert_batch client span")
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
		}
	}
	for _, name := range []string{
		"tokengate.worker.events.consumed.total",
		"tokengate.worker.events.persisted.total",
		"tokengate.worker.events.dlq.total",
		"tokengate.worker.batch.flush.duration",
		"tokengate.worker.db.errors.total",
		"tokengate.worker.retries.total",
	} {
		if !seen[name] {
			t.Errorf("expected worker metric %q to be recorded", name)
		}
	}
}

func waitForOtel(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}
