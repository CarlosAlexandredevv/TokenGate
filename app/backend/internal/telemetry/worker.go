package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	DefaultDLQStreamKey  = "tokengate:telemetry:dlq"
	DefaultDLQMaxLen     = int64(50000)
	DefaultConsumerGroup = "tokengate-telemetry-workers"
	DefaultBatchSize     = 100
	DefaultFlushInterval = 1 * time.Second
	DefaultBlockTimeout  = 500 * time.Millisecond
	DefaultMaxRetries    = 3
	DefaultClaimMinIdle  = 30 * time.Second
	DefaultClaimInterval = 10 * time.Second
	DefaultWriteTimeout  = 5 * time.Second
)

// WorkerConfig configures the Redis Streams telemetry consumer worker.
type WorkerConfig struct {
	StreamKey     string
	DLQStreamKey  string
	DLQMaxLen     int64
	GroupName     string
	ConsumerName  string
	BatchSize     int
	FlushInterval time.Duration
	BlockTimeout  time.Duration
	MaxRetries    int
	ClaimMinIdle  time.Duration
	ClaimInterval time.Duration
	WriteTimeout  time.Duration
	Logger        *slog.Logger
	Observability *observability.Provider
}

// WorkerStats exposes atomic counters for worker observability and testing.
type WorkerStats struct {
	Persisted   int64
	Acked       int64
	DLQed       int64
	BatchErrors int64
	Reclaimed   int64
}

type streamEntry struct {
	id         string
	event      Event
	rawPayload string
}

// Worker consumes telemetry events from a Redis Stream consumer group,
// batch-inserts them into Store, XACKs only committed entries, reclaims stale
// pending entries via XAUTOCLAIM, and routes poison/exhausted entries to a DLQ.
type Worker struct {
	rdb    redis.Cmdable
	store  Store
	cfg    WorkerConfig
	logger *slog.Logger
	obs    *observability.Provider

	failures map[string]int

	persisted   atomic.Int64
	acked       atomic.Int64
	dlqed       atomic.Int64
	batchErrors atomic.Int64
	reclaimed   atomic.Int64
}

// NewWorker validates inputs and applies defaults for WorkerConfig.
func NewWorker(rdb redis.Cmdable, store Store, cfg WorkerConfig) (*Worker, error) {
	if rdb == nil {
		return nil, errors.New("telemetry worker redis client is required")
	}
	if store == nil {
		return nil, errors.New("telemetry worker store is required")
	}
	if cfg.StreamKey == "" {
		cfg.StreamKey = DefaultStreamKey
	}
	if cfg.DLQStreamKey == "" {
		cfg.DLQStreamKey = DefaultDLQStreamKey
	}
	if cfg.DLQMaxLen <= 0 {
		cfg.DLQMaxLen = DefaultDLQMaxLen
	}
	if cfg.GroupName == "" {
		cfg.GroupName = DefaultConsumerGroup
	}
	if cfg.ConsumerName == "" {
		cfg.ConsumerName = defaultConsumerName()
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = DefaultBatchSize
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = DefaultFlushInterval
	}
	if cfg.BlockTimeout <= 0 {
		cfg.BlockTimeout = DefaultBlockTimeout
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = DefaultMaxRetries
	}
	if cfg.ClaimMinIdle <= 0 {
		cfg.ClaimMinIdle = DefaultClaimMinIdle
	}
	if cfg.ClaimInterval <= 0 {
		cfg.ClaimInterval = DefaultClaimInterval
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = DefaultWriteTimeout
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	obs := cfg.Observability
	if obs == nil {
		obs = observability.Noop()
	}

	return &Worker{
		rdb:      rdb,
		store:    store,
		cfg:      cfg,
		logger:   logger,
		obs:      obs,
		failures: make(map[string]int),
	}, nil
}

func defaultConsumerName() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "worker"
	}
	return fmt.Sprintf("%s-%d", host, os.Getpid())
}

// EnsureGroup creates the Redis Stream and consumer group idempotently.
func (w *Worker) EnsureGroup(ctx context.Context) error {
	err := w.rdb.XGroupCreateMkStream(ctx, w.cfg.StreamKey, w.cfg.GroupName, "0").Err()
	if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("create telemetry consumer group: %w", err)
	}
	return nil
}

// Stats returns a point-in-time snapshot of worker counters.
func (w *Worker) Stats() WorkerStats {
	return WorkerStats{
		Persisted:   w.persisted.Load(),
		Acked:       w.acked.Load(),
		DLQed:       w.dlqed.Load(),
		BatchErrors: w.batchErrors.Load(),
		Reclaimed:   w.reclaimed.Load(),
	}
}

// Run consumes from the Redis Stream until ctx is canceled, then drains any
// remaining buffered batch using a bounded shutdown context before returning.
func (w *Worker) Run(ctx context.Context) error {
	if err := w.EnsureGroup(ctx); err != nil {
		return err
	}

	batch := make([]streamEntry, 0, w.cfg.BatchSize)
	lastFlush := time.Now()
	lastClaim := time.Time{} // trigger initial reclaim check on startup

	for {
		if ctx.Err() != nil {
			w.drainOnShutdown(batch)
			return nil
		}

		// Periodically reclaim stale pending entries from crashed consumers or
		// prior transient batch failures.
		if lastClaim.IsZero() || time.Since(lastClaim) >= w.cfg.ClaimInterval {
			lastClaim = time.Now()
			w.reclaimPending(ctx, &batch)
			if len(batch) >= w.cfg.BatchSize {
				w.flushBatch(ctx, batch)
				batch = batch[:0]
				lastFlush = time.Now()
				continue
			}
		}

		if len(batch) > 0 && time.Since(lastFlush) >= w.cfg.FlushInterval {
			w.flushBatch(ctx, batch)
			batch = batch[:0]
			lastFlush = time.Now()
		}

		if ctx.Err() != nil {
			w.drainOnShutdown(batch)
			return nil
		}

		block := w.cfg.BlockTimeout
		if len(batch) > 0 {
			remaining := w.cfg.FlushInterval - time.Since(lastFlush)
			if remaining <= 0 {
				w.flushBatch(ctx, batch)
				batch = batch[:0]
				lastFlush = time.Now()
				continue
			}
			if remaining < block {
				block = remaining
			}
		}

		want := int64(w.cfg.BatchSize - len(batch))
		if want <= 0 {
			want = int64(w.cfg.BatchSize)
		}

		streams, err := w.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    w.cfg.GroupName,
			Consumer: w.cfg.ConsumerName,
			Streams:  []string{w.cfg.StreamKey, ">"},
			Count:    want,
			Block:    block,
		}).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				continue
			}
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				w.drainOnShutdown(batch)
				return nil
			}
			w.logger.Warn("telemetry xreadgroup failed",
				"stream", w.cfg.StreamKey,
				"group", w.cfg.GroupName,
				"error", err.Error(),
			)
			select {
			case <-ctx.Done():
				w.drainOnShutdown(batch)
				return nil
			case <-time.After(min(w.cfg.BlockTimeout, 200*time.Millisecond)):
			}
			continue
		}

		for _, st := range streams {
			if len(st.Messages) > 0 {
				w.obs.Instruments().RecordWorkerConsumed(ctx, "stream", int64(len(st.Messages)))
			}
			for _, msg := range st.Messages {
				if len(batch) == 0 {
					lastFlush = time.Now()
				}
				w.handleMessage(ctx, msg, &batch)
				if len(batch) >= w.cfg.BatchSize {
					w.flushBatch(ctx, batch)
					batch = batch[:0]
					lastFlush = time.Now()
				}
			}
		}
	}
}

func (w *Worker) drainOnShutdown(batch []streamEntry) {
	if len(batch) == 0 {
		return
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), w.cfg.WriteTimeout+2*time.Second)
	defer cancel()
	w.flushBatch(shutdownCtx, batch)
}

func (w *Worker) reclaimPending(ctx context.Context, batch *[]streamEntry) {
	if ctx.Err() != nil {
		return
	}
	msgs, _, err := w.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{
		Stream:   w.cfg.StreamKey,
		Group:    w.cfg.GroupName,
		Consumer: w.cfg.ConsumerName,
		MinIdle:  w.cfg.ClaimMinIdle,
		Start:    "0-0",
		Count:    int64(w.cfg.BatchSize),
	}).Result()
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, redis.Nil) {
			return
		}
		w.logger.Warn("telemetry xautoclaim failed",
			"stream", w.cfg.StreamKey,
			"group", w.cfg.GroupName,
			"error", err.Error(),
		)
		return
	}
	if len(msgs) > 0 {
		w.obs.Instruments().RecordWorkerConsumed(ctx, "reclaim", int64(len(msgs)))
	}
	for _, msg := range msgs {
		w.reclaimed.Add(1)
		w.handleMessage(ctx, msg, batch)
	}
}

func (w *Worker) handleMessage(ctx context.Context, msg redis.XMessage, batch *[]streamEntry) {
	ev, rawPayload, err := parseStreamMessage(msg)
	if err != nil {
		w.logger.Warn("telemetry poison message routed to dlq",
			"stream_id", msg.ID,
			"reason", err.Error(),
		)
		if dlqErr := w.sendToDLQ(ctx, msg.ID, "", rawPayload, "malformed: "+err.Error(), 1); dlqErr != nil {
			w.logger.Error("telemetry dlq write failed for poison message",
				"stream_id", msg.ID,
				"error", dlqErr.Error(),
			)
			return
		}
		w.obs.Instruments().RecordWorkerDLQ(ctx, "malformed", 1)
		if ackErr := w.rdb.XAck(ctx, w.cfg.StreamKey, w.cfg.GroupName, msg.ID).Err(); ackErr != nil {
			w.logger.Warn("telemetry xack failed after poison dlq",
				"stream_id", msg.ID,
				"error", ackErr.Error(),
			)
			return
		}
		w.acked.Add(1)
		delete(w.failures, msg.ID)
		return
	}

	*batch = append(*batch, streamEntry{
		id:         msg.ID,
		event:      ev,
		rawPayload: rawPayload,
	})
}

func parseStreamMessage(msg redis.XMessage) (Event, string, error) {
	rawVal, ok := msg.Values["payload"]
	if !ok {
		return Event{}, "", errors.New("missing payload field")
	}

	var raw string
	switch v := rawVal.(type) {
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return Event{}, "", fmt.Errorf("unexpected payload type %T", rawVal)
	}

	if strings.TrimSpace(raw) == "" {
		return Event{}, raw, errors.New("empty payload")
	}

	var ev Event
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		return Event{}, raw, fmt.Errorf("invalid json: %w", err)
	}
	if err := ev.Validate(); err != nil {
		return Event{}, raw, err
	}
	return ev, raw, nil
}

func (w *Worker) flushBatch(ctx context.Context, batch []streamEntry) {
	if len(batch) == 0 {
		return
	}

	links := w.extractTraceLinks(batch)
	batchCtx, batchSpan := w.obs.Tracer().Start(ctx, "tokengate.worker.flush_batch",
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithLinks(links...),
		trace.WithAttributes(
			attribute.String("telemetry.stream", w.cfg.StreamKey),
			attribute.String("telemetry.consumer_group", w.cfg.GroupName),
			attribute.Int("telemetry.batch_size", len(batch)),
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "INSERT"),
		),
	)
	defer batchSpan.End()

	events := make([]Event, len(batch))
	ids := make([]string, len(batch))
	for i, entry := range batch {
		events[i] = entry.event
		ids[i] = entry.id
	}

	flushStart := time.Now()
	dbCtx, dbSpan := w.obs.Tracer().Start(batchCtx, "tokengate.worker.db.insert_batch",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "INSERT"),
			attribute.Int("telemetry.batch_size", len(events)),
		),
	)
	writeCtx, cancel := context.WithTimeout(dbCtx, w.cfg.WriteTimeout)
	err := w.store.InsertBatch(writeCtx, events)
	cancel()
	flushDur := time.Since(flushStart)
	if err != nil {
		dbSpan.SetStatus(codes.Error, "db_insert_failed")
	} else {
		dbSpan.SetStatus(codes.Ok, "")
	}
	dbSpan.End()

	w.obs.Instruments().RecordWorkerBatchFlush(batchCtx, int64(len(events)), flushDur, err)

	if err == nil {
		w.persisted.Add(int64(len(events)))
		if ackErr := w.rdb.XAck(batchCtx, w.cfg.StreamKey, w.cfg.GroupName, ids...).Err(); ackErr != nil {
			batchSpan.SetAttributes(
				attribute.Int("telemetry.persisted_count", len(events)),
				attribute.Int("telemetry.acked_count", 0),
			)
			batchSpan.SetStatus(codes.Error, "xack_failed")
			w.logger.Warn("telemetry xack failed after commit",
				"batch_size", len(ids),
				"error", ackErr.Error(),
			)
			return
		}
		w.acked.Add(int64(len(ids)))
		for _, id := range ids {
			delete(w.failures, id)
		}
		batchSpan.SetAttributes(
			attribute.Int("telemetry.persisted_count", len(events)),
			attribute.Int("telemetry.acked_count", len(ids)),
			attribute.Int("telemetry.dlq_count", 0),
			attribute.Int("telemetry.retry_count", 0),
		)
		batchSpan.SetStatus(codes.Ok, "")
		return
	}

	w.batchErrors.Add(1)
	w.logger.Warn("telemetry batch insert failed",
		"batch_size", len(batch),
		"error", err.Error(),
	)

	var (
		retryCount int64
		dlqCount   int64
		ackedCount int
	)

	// Entries remain un-ACK'd in the PEL unless they have exhausted MaxRetries.
	for _, entry := range batch {
		attempts := w.recordFailure(batchCtx, entry.id)
		if attempts < w.cfg.MaxRetries {
			retryCount++
			continue
		}

		reason := "persist_failed: " + err.Error()
		if dlqErr := w.sendToDLQ(batchCtx, entry.id, entry.event.EventID, entry.rawPayload, reason, attempts); dlqErr != nil {
			w.logger.Error("telemetry dlq write failed",
				"stream_id", entry.id,
				"event_id", entry.event.EventID,
				"error", dlqErr.Error(),
			)
			continue
		}
		dlqCount++
		if ackErr := w.rdb.XAck(batchCtx, w.cfg.StreamKey, w.cfg.GroupName, entry.id).Err(); ackErr != nil {
			w.logger.Warn("telemetry xack failed after dlq",
				"stream_id", entry.id,
				"event_id", entry.event.EventID,
				"error", ackErr.Error(),
			)
			continue
		}
		ackedCount++
		w.acked.Add(1)
		delete(w.failures, entry.id)
	}

	w.obs.Instruments().RecordWorkerRetry(batchCtx, retryCount)
	w.obs.Instruments().RecordWorkerDLQ(batchCtx, "persist_failed", dlqCount)
	batchSpan.SetAttributes(
		attribute.Int("telemetry.persisted_count", 0),
		attribute.Int("telemetry.acked_count", ackedCount),
		attribute.Int64("telemetry.dlq_count", dlqCount),
		attribute.Int64("telemetry.retry_count", retryCount),
	)
	batchSpan.SetStatus(codes.Error, "batch_insert_failed")
}

func (w *Worker) extractTraceLinks(batch []streamEntry) []trace.Link {
	const maxLinks = 64
	links := make([]trace.Link, 0, min(len(batch), maxLinks))
	prop := w.obs.Propagator()
	for _, entry := range batch {
		if entry.event.TraceParent == "" {
			continue
		}
		carrier := propagation.MapCarrier{"traceparent": entry.event.TraceParent}
		extracted := prop.Extract(context.Background(), carrier)
		sc := trace.SpanContextFromContext(extracted)
		if sc.IsValid() {
			links = append(links, trace.Link{SpanContext: sc})
			if len(links) >= maxLinks {
				break
			}
		}
	}
	return links
}

func (w *Worker) recordFailure(ctx context.Context, msgID string) int {
	attempts := w.failures[msgID] + 1
	if pending, err := w.rdb.XPendingExt(ctx, &redis.XPendingExtArgs{
		Stream: w.cfg.StreamKey,
		Group:  w.cfg.GroupName,
		Start:  msgID,
		End:    msgID,
		Count:  1,
	}).Result(); err == nil && len(pending) == 1 {
		if rc := int(pending[0].RetryCount); rc > attempts {
			attempts = rc
		}
	}
	w.failures[msgID] = attempts
	return attempts
}

func (w *Worker) sendToDLQ(ctx context.Context, originalID, eventID, rawPayload, reason string, attempts int) error {
	dlqCtx, cancel := context.WithTimeout(ctx, w.cfg.WriteTimeout)
	defer cancel()

	err := w.rdb.XAdd(dlqCtx, &redis.XAddArgs{
		Stream: w.cfg.DLQStreamKey,
		MaxLen: w.cfg.DLQMaxLen,
		Approx: true,
		Values: map[string]any{
			"original_id":     originalID,
			"original_stream": w.cfg.StreamKey,
			"event_id":        eventID,
			"reason":          reason,
			"attempts":        strconv.Itoa(attempts),
			"payload":         rawPayload,
			"failed_at":       time.Now().UTC().Format(time.RFC3339Nano),
		},
	}).Err()
	if err != nil {
		return err
	}
	w.dlqed.Add(1)
	return nil
}
