package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type memoryStore struct {
	mu          sync.Mutex
	events      map[string]Event
	insertCalls int
	batchSizes  []int
	failErr     error
	failUntil   int // fail first N calls if > 0
}

func newMemoryStore() *memoryStore {
	return &memoryStore{
		events: make(map[string]Event),
	}
}

func (m *memoryStore) InsertBatch(_ context.Context, events []Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.insertCalls++
	m.batchSizes = append(m.batchSizes, len(events))
	if m.failErr != nil && (m.failUntil == 0 || m.insertCalls <= m.failUntil) {
		return m.failErr
	}
	for _, ev := range events {
		if _, exists := m.events[ev.EventID]; !exists {
			m.events[ev.EventID] = ev
		}
	}
	return nil
}

func (m *memoryStore) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.events)
}

func (m *memoryStore) Get(eventID string) (Event, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ev, ok := m.events[eventID]
	return ev, ok
}

func (m *memoryStore) BatchSizes() []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := make([]int, len(m.batchSizes))
	copy(cp, m.batchSizes)
	return cp
}

func sampleEvent(reqID string) Event {
	ttft := int64(42)
	return Event{
		EventID:          NewEventID(),
		RequestID:        reqID,
		Timestamp:        time.Now().UTC(),
		TenantID:         "tenant-acme",
		APIKeyID:         "key-123",
		APIKeyPrefix:     "tgk_live_abc",
		Model:            "gpt-4o-mini",
		Provider:         "mock",
		Stream:           true,
		StatusCode:       200,
		Outcome:          OutcomeSuccess,
		PromptTokens:     120,
		CompletionTokens: 80,
		TotalTokens:      200,
		UsageSource:      "upstream",
		CostMicroUSD:     66,
		LatencyMS:        185,
		TTFTMS:           &ttft,
		FallbackCount:    0,
		SkippedOpenCount: 0,
		PIIAction:        "none",
		PIIEntitiesCount: 0,
	}
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

type slowRedisCmdable struct {
	redis.Cmdable
	delay time.Duration
	calls atomic.Int64
}

func (s *slowRedisCmdable) XAdd(ctx context.Context, args *redis.XAddArgs) *redis.StringCmd {
	s.calls.Add(1)
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		cmd := redis.NewStringCmd(ctx)
		cmd.SetErr(ctx.Err())
		return cmd
	}
	return s.Cmdable.XAdd(ctx, args)
}

func TestTEL01EventValidationAndNoopEmitter(t *testing.T) {
	ev := sampleEvent("req-1")
	if err := ev.Validate(); err != nil {
		t.Fatalf("valid event failed Validate(): %v", err)
	}

	if id1, id2 := NewEventID(), NewEventID(); id1 == id2 || !strings.HasPrefix(id1, "evt_") {
		t.Fatalf("unexpected NewEventID values: %q, %q", id1, id2)
	}

	badNeg := int64(-1)
	cases := []struct {
		name string
		mod  func(*Event)
	}{
		{"missing event_id", func(e *Event) { e.EventID = "" }},
		{"missing request_id", func(e *Event) { e.RequestID = "" }},
		{"zero timestamp", func(e *Event) { e.Timestamp = time.Time{} }},
		{"missing outcome", func(e *Event) { e.Outcome = "" }},
		{"negative tokens", func(e *Event) { e.PromptTokens = -1 }},
		{"negative cost", func(e *Event) { e.CostMicroUSD = -5 }},
		{"negative latency", func(e *Event) { e.LatencyMS = -1 }},
		{"negative ttft", func(e *Event) { e.TTFTMS = &badNeg }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := sampleEvent("req-bad")
			tc.mod(&e)
			if err := e.Validate(); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	var noop NoopEmitter
	if !noop.Emit(ev) {
		t.Fatal("NoopEmitter.Emit should return true")
	}
}

func TestTEL02TEL03ProducerNonBlockingBackpressureAndCloseDrain(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	t.Run("publishes events via XADD and drains on Close", func(t *testing.T) {
		p, err := NewRedisProducer(rdb, ProducerConfig{
			StreamKey:  "tel:test:drain",
			MaxLen:     100,
			BufferSize: 16,
		})
		if err != nil {
			t.Fatalf("NewRedisProducer: %v", err)
		}

		for i := 0; i < 10; i++ {
			if !p.Emit(sampleEvent(fmt.Sprintf("req-%d", i))) {
				t.Fatalf("Emit %d unexpectedly dropped", i)
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := p.Close(ctx); err != nil {
			t.Fatalf("Close: %v", err)
		}
		// Idempotent second Close.
		if err := p.Close(ctx); err != nil {
			t.Fatalf("second Close: %v", err)
		}
		// Emit after Close drops immediately.
		if p.Emit(sampleEvent("req-after-close")) {
			t.Fatal("expected Emit after Close to return false")
		}

		stats := p.Stats()
		if stats.Enqueued != 10 || stats.Published != 10 || stats.Dropped != 1 || stats.Failed != 0 {
			t.Fatalf("unexpected stats: %+v", stats)
		}

		n, err := rdb.XLen(context.Background(), "tel:test:drain").Result()
		if err != nil || n != 10 {
			t.Fatalf("XLen = %d, err = %v; want 10", n, err)
		}
	})

	t.Run("non-blocking drop when buffer is full under slow Redis", func(t *testing.T) {
		slow := &slowRedisCmdable{Cmdable: rdb, delay: 80 * time.Millisecond}
		p, err := NewRedisProducer(slow, ProducerConfig{
			StreamKey:      "tel:test:slow",
			BufferSize:     2,
			PublishTimeout: 500 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewRedisProducer: %v", err)
		}

		start := time.Now()
		var dropped int
		for i := 0; i < 20; i++ {
			if !p.Emit(sampleEvent(fmt.Sprintf("slow-%d", i))) {
				dropped++
			}
		}
		elapsed := time.Since(start)
		if elapsed > 25*time.Millisecond {
			t.Fatalf("Emit blocked for %s, expected non-blocking (<25ms)", elapsed)
		}
		if dropped == 0 {
			t.Fatal("expected at least one event to be dropped when buffer is full")
		}

		// Close with short timeout cancels cleanly without leaking goroutines.
		shortCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_ = p.Close(shortCtx)
	})

	t.Run("redis outage increments Failed without blocking Emit", func(t *testing.T) {
		downMR := miniredis.RunT(t)
		downRDB := redis.NewClient(&redis.Options{
			Addr:        downMR.Addr(),
			DialTimeout: 50 * time.Millisecond,
			MaxRetries:  0,
		})
		t.Cleanup(func() { _ = downRDB.Close() })
		downMR.Close() // simulate Redis outage

		p, err := NewRedisProducer(downRDB, ProducerConfig{
			StreamKey:      "tel:test:down",
			BufferSize:     8,
			PublishTimeout: 100 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewRedisProducer: %v", err)
		}

		start := time.Now()
		if !p.Emit(sampleEvent("down-1")) {
			t.Fatal("expected Emit to enqueue into buffer even when Redis is down")
		}
		if time.Since(start) > 20*time.Millisecond {
			t.Fatal("Emit blocked during Redis outage")
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := p.Close(ctx); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if p.Stats().Failed != 1 {
			t.Fatalf("expected Failed=1, got %+v", p.Stats())
		}
	})
}

func TestTEL05TEL06WorkerBatchingAckAndIdempotency(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	streamKey := "tel:test:batch"
	groupName := "grp-batch"
	st := newMemoryStore()

	w, err := NewWorker(rdb, st, WorkerConfig{
		StreamKey:     streamKey,
		DLQStreamKey:  "tel:test:batch:dlq",
		GroupName:     groupName,
		ConsumerName:  "c1",
		BatchSize:     3,
		FlushInterval: 150 * time.Millisecond,
		BlockTimeout:  50 * time.Millisecond,
		ClaimMinIdle:  1 * time.Second,
		ClaimInterval: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}

	// EnsureGroup is idempotent.
	if err := w.EnsureGroup(context.Background()); err != nil {
		t.Fatalf("EnsureGroup 1: %v", err)
	}
	if err := w.EnsureGroup(context.Background()); err != nil {
		t.Fatalf("EnsureGroup 2 (BUSYGROUP): %v", err)
	}

	// Add 5 events (with 1 duplicate event_id to verify idempotency):
	// First 3 should flush immediately by BatchSize, remaining 2 by FlushInterval.
	dupEv := sampleEvent("req-dup")
	events := []Event{
		sampleEvent("req-1"),
		sampleEvent("req-2"),
		dupEv,
		dupEv, // duplicate event_id
		sampleEvent("req-5"),
	}
	for _, ev := range events {
		raw, _ := json.Marshal(ev)
		if err := rdb.XAdd(context.Background(), &redis.XAddArgs{
			Stream: streamKey,
			Values: map[string]any{"event_id": ev.EventID, "payload": string(raw)},
		}).Err(); err != nil {
			t.Fatalf("XAdd: %v", err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()

	waitUntil(t, 2*time.Second, func() bool {
		return w.Stats().Acked == 5
	}, "all 5 stream entries ACKed")

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("worker Run returned error: %v", err)
	}

	// 4 unique event_ids persisted despite 5 stream entries.
	if st.Count() != 4 {
		t.Fatalf("store count = %d, want 4 unique events", st.Count())
	}
	sizes := st.BatchSizes()
	if len(sizes) < 2 || sizes[0] != 3 || sizes[1] != 2 {
		t.Fatalf("unexpected batch sizes %v, want [3 2]", sizes)
	}

	pending, err := rdb.XPending(context.Background(), streamKey, groupName).Result()
	if err != nil {
		t.Fatalf("XPending: %v", err)
	}
	if pending.Count != 0 {
		t.Fatalf("pending count = %d, want 0 after XACK", pending.Count)
	}
}

func TestTEL06TEL07WorkerPoisonAndRetryDLQ(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	t.Run("poison malformed message moves to DLQ and XACKs without stalling valid messages", func(t *testing.T) {
		streamKey := "tel:test:poison"
		dlqKey := "tel:test:poison:dlq"
		st := newMemoryStore()

		w, err := NewWorker(rdb, st, WorkerConfig{
			StreamKey:     streamKey,
			DLQStreamKey:  dlqKey,
			GroupName:     "grp-poison",
			ConsumerName:  "c1",
			BatchSize:     5,
			FlushInterval: 50 * time.Millisecond,
			BlockTimeout:  30 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewWorker: %v", err)
		}

		// 1. Malformed JSON
		_ = rdb.XAdd(context.Background(), &redis.XAddArgs{
			Stream: streamKey,
			Values: map[string]any{"payload": "{not-valid-json"},
		}).Err()
		// 2. Valid JSON but missing required request_id
		_ = rdb.XAdd(context.Background(), &redis.XAddArgs{
			Stream: streamKey,
			Values: map[string]any{"payload": `{"event_id":"evt_only"}`},
		}).Err()
		// 3. Valid event
		good := sampleEvent("req-good")
		rawGood, _ := json.Marshal(good)
		_ = rdb.XAdd(context.Background(), &redis.XAddArgs{
			Stream: streamKey,
			Values: map[string]any{"event_id": good.EventID, "payload": string(rawGood)},
		}).Err()

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- w.Run(ctx) }()

		waitUntil(t, 2*time.Second, func() bool {
			return st.Count() == 1 && w.Stats().DLQed == 2 && w.Stats().Acked == 3
		}, "poison routed to DLQ and valid event persisted")

		cancel()
		if err := <-done; err != nil {
			t.Fatalf("worker Run: %v", err)
		}

		dlqEntries, err := rdb.XRange(context.Background(), dlqKey, "-", "+").Result()
		if err != nil || len(dlqEntries) != 2 {
			t.Fatalf("DLQ len = %d, err = %v; want 2", len(dlqEntries), err)
		}
		if reason, _ := dlqEntries[0].Values["reason"].(string); !strings.Contains(reason, "malformed") {
			t.Fatalf("expected malformed reason in DLQ, got %q", reason)
		}
	})

	t.Run("DB failures leave entries un-ACKed until MaxRetries then move to DLQ", func(t *testing.T) {
		streamKey := "tel:test:retry"
		dlqKey := "tel:test:retry:dlq"
		groupName := "grp-retry"
		st := newMemoryStore()
		st.failErr = errors.New("db connection refused")

		w, err := NewWorker(rdb, st, WorkerConfig{
			StreamKey:     streamKey,
			DLQStreamKey:  dlqKey,
			GroupName:     groupName,
			ConsumerName:  "c1",
			BatchSize:     1,
			FlushInterval: 30 * time.Millisecond,
			BlockTimeout:  20 * time.Millisecond,
			MaxRetries:    2,
			ClaimMinIdle:  10 * time.Millisecond,
			ClaimInterval: 30 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewWorker: %v", err)
		}

		ev := sampleEvent("req-fail-persist")
		raw, _ := json.Marshal(ev)
		_ = rdb.XAdd(context.Background(), &redis.XAddArgs{
			Stream: streamKey,
			Values: map[string]any{"event_id": ev.EventID, "payload": string(raw)},
		}).Err()

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- w.Run(ctx) }()

		// Wait for first failed attempt — entry must NOT be ACKed yet.
		waitUntil(t, 2*time.Second, func() bool {
			return w.Stats().BatchErrors >= 1
		}, "first batch error")

		// Advance miniredis clock so XAUTOCLAIM reclaims the un-ACKed pending entry for attempt 2.
		for i := 0; i < 20 && w.Stats().DLQed == 0; i++ {
			mr.FastForward(50 * time.Millisecond)
			time.Sleep(25 * time.Millisecond)
		}

		waitUntil(t, 2*time.Second, func() bool {
			return w.Stats().DLQed == 1 && w.Stats().Acked == 1
		}, "retry-exhausted entry routed to DLQ and ACKed")

		cancel()
		if err := <-done; err != nil {
			t.Fatalf("worker Run: %v", err)
		}

		if st.Count() != 0 {
			t.Fatalf("expected 0 persisted events, got %d", st.Count())
		}
		dlqEntries, err := rdb.XRange(context.Background(), dlqKey, "-", "+").Result()
		if err != nil || len(dlqEntries) != 1 {
			t.Fatalf("DLQ len = %d, err = %v; want 1", len(dlqEntries), err)
		}
		if dlqEntries[0].Values["event_id"] != ev.EventID {
			t.Fatalf("DLQ event_id = %v, want %s", dlqEntries[0].Values["event_id"], ev.EventID)
		}
		pending, err := rdb.XPending(context.Background(), streamKey, groupName).Result()
		if err != nil || pending.Count != 0 {
			t.Fatalf("pending count = %d, err = %v; want 0", pending.Count, err)
		}
	})
}

func TestTEL08WorkerReclaimsStalePendingFromCrashedConsumer(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	streamKey := "tel:test:reclaim"
	groupName := "grp-reclaim"
	ctx := context.Background()

	if err := rdb.XGroupCreateMkStream(ctx, streamKey, groupName, "0").Err(); err != nil {
		t.Fatalf("XGroupCreateMkStream: %v", err)
	}

	ev := sampleEvent("req-orphaned")
	raw, _ := json.Marshal(ev)
	if err := rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: streamKey,
		Values: map[string]any{"event_id": ev.EventID, "payload": string(raw)},
	}).Err(); err != nil {
		t.Fatalf("XAdd: %v", err)
	}

	// Simulate a crashed consumer that reads the message and never ACKs it.
	if _, err := rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group:    groupName,
		Consumer: "crashed-worker",
		Streams:  []string{streamKey, ">"},
		Count:    1,
	}).Result(); err != nil {
		t.Fatalf("crashed consumer XReadGroup: %v", err)
	}

	// Advance miniredis time past ClaimMinIdle.
	mr.FastForward(2 * time.Second)

	st := newMemoryStore()
	w, err := NewWorker(rdb, st, WorkerConfig{
		StreamKey:     streamKey,
		DLQStreamKey:  "tel:test:reclaim:dlq",
		GroupName:     groupName,
		ConsumerName:  "healthy-worker",
		BatchSize:     10,
		FlushInterval: 40 * time.Millisecond,
		BlockTimeout:  30 * time.Millisecond,
		ClaimMinIdle:  1 * time.Second,
		ClaimInterval: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(runCtx) }()

	waitUntil(t, 2*time.Second, func() bool {
		return st.Count() == 1 && w.Stats().Reclaimed >= 1 && w.Stats().Acked == 1
	}, "orphaned entry reclaimed, persisted, and ACKed")

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("worker Run: %v", err)
	}

	if _, ok := st.Get(ev.EventID); !ok {
		t.Fatalf("expected reclaimed event %s in store", ev.EventID)
	}
}

func TestTEL09WorkerGracefulShutdownFlushesInFlightBatch(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	streamKey := "tel:test:shutdown"
	groupName := "grp-shutdown"
	st := newMemoryStore()

	w, err := NewWorker(rdb, st, WorkerConfig{
		StreamKey:     streamKey,
		DLQStreamKey:  "tel:test:shutdown:dlq",
		GroupName:     groupName,
		ConsumerName:  "c1",
		BatchSize:     50,               // larger than 3 events
		FlushInterval: 10 * time.Second, // won't fire before cancel
		BlockTimeout:  40 * time.Millisecond,
		ClaimInterval: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}

	for i := 0; i < 3; i++ {
		ev := sampleEvent(fmt.Sprintf("req-shut-%d", i))
		raw, _ := json.Marshal(ev)
		_ = rdb.XAdd(context.Background(), &redis.XAddArgs{
			Stream: streamKey,
			Values: map[string]any{"event_id": ev.EventID, "payload": string(raw)},
		}).Err()
	}

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(runCtx) }()

	// Wait until worker has pulled all 3 entries into PEL (in-flight batch, not yet flushed).
	waitUntil(t, 2*time.Second, func() bool {
		p, err := rdb.XPending(context.Background(), streamKey, groupName).Result()
		return err == nil && p.Count == 3
	}, "worker read 3 entries into in-flight batch")

	if st.Count() != 0 {
		t.Fatalf("expected 0 persisted before shutdown flush, got %d", st.Count())
	}

	// Trigger graceful shutdown — worker must flush the 3 in-flight events before exiting.
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("worker Run: %v", err)
	}

	if st.Count() != 3 {
		t.Fatalf("expected 3 persisted events after graceful shutdown drain, got %d", st.Count())
	}
	if w.Stats().Acked != 3 {
		t.Fatalf("expected 3 ACKed events, got %d", w.Stats().Acked)
	}
}

func TestTEL12ConcurrentEndToEndProducerAndWorker(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	streamKey := "tel:test:e2e"
	st := newMemoryStore()

	producer, err := NewRedisProducer(rdb, ProducerConfig{
		StreamKey:  streamKey,
		BufferSize: 256,
	})
	if err != nil {
		t.Fatalf("NewRedisProducer: %v", err)
	}

	worker, err := NewWorker(rdb, st, WorkerConfig{
		StreamKey:     streamKey,
		DLQStreamKey:  "tel:test:e2e:dlq",
		GroupName:     "grp-e2e",
		ConsumerName:  "c-e2e",
		BatchSize:     10,
		FlushInterval: 40 * time.Millisecond,
		BlockTimeout:  30 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}

	workerCtx, cancelWorker := context.WithCancel(context.Background())
	workerDone := make(chan error, 1)
	go func() { workerDone <- worker.Run(workerCtx) }()

	const goroutines = 10
	const perGoroutine = 5
	const total = goroutines * perGoroutine

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(gid int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				producer.Emit(sampleEvent(fmt.Sprintf("g%d-req-%d", gid, i)))
			}
		}(g)
	}
	wg.Wait()

	closeCtx, cancelClose := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelClose()
	if err := producer.Close(closeCtx); err != nil {
		t.Fatalf("producer Close: %v", err)
	}

	waitUntil(t, 3*time.Second, func() bool {
		return st.Count() == total && worker.Stats().Acked == total
	}, "all concurrent events persisted and ACKed")

	cancelWorker()
	if err := <-workerDone; err != nil {
		t.Fatalf("worker Run: %v", err)
	}
}
