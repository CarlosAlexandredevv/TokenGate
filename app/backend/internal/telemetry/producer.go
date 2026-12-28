package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	DefaultStreamKey      = "tokengate:telemetry:events"
	DefaultStreamMaxLen   = int64(100000)
	DefaultBufferSize     = 4096
	DefaultPublishTimeout = 2 * time.Second
)

// ProducerConfig configures the asynchronous Redis Streams telemetry producer.
type ProducerConfig struct {
	StreamKey      string
	MaxLen         int64
	BufferSize     int
	PublishTimeout time.Duration
	Logger         *slog.Logger
}

// ProducerStats exposes atomic counters for producer observability and testing.
type ProducerStats struct {
	Enqueued  int64
	Published int64
	Dropped   int64
	Failed    int64
}

// RedisProducer buffers telemetry events in memory and publishes them
// asynchronously to a Redis Stream via XADD with approximate MAXLEN trimming.
type RedisProducer struct {
	rdb    redis.Cmdable
	cfg    ProducerConfig
	logger *slog.Logger

	mu     sync.RWMutex
	closed bool
	ch     chan Event

	drainCtx    context.Context
	drainCancel context.CancelFunc
	done        chan struct{}

	enqueued  atomic.Int64
	published atomic.Int64
	dropped   atomic.Int64
	failed    atomic.Int64
}

// NewRedisProducer starts a background publisher goroutine writing to Redis Streams.
func NewRedisProducer(rdb redis.Cmdable, cfg ProducerConfig) (*RedisProducer, error) {
	if rdb == nil {
		return nil, errors.New("telemetry redis client is required")
	}
	if cfg.StreamKey == "" {
		cfg.StreamKey = DefaultStreamKey
	}
	if cfg.MaxLen <= 0 {
		cfg.MaxLen = DefaultStreamMaxLen
	}
	if cfg.BufferSize <= 0 {
		cfg.BufferSize = DefaultBufferSize
	}
	if cfg.PublishTimeout <= 0 {
		cfg.PublishTimeout = DefaultPublishTimeout
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	drainCtx, drainCancel := context.WithCancel(context.Background())
	p := &RedisProducer{
		rdb:         rdb,
		cfg:         cfg,
		logger:      logger,
		ch:          make(chan Event, cfg.BufferSize),
		drainCtx:    drainCtx,
		drainCancel: drainCancel,
		done:        make(chan struct{}),
	}
	go p.run()
	return p, nil
}

// Emit enqueues ev into the bounded in-memory buffer without blocking.
// It returns false and increments the dropped counter when the buffer is full
// or the producer has been closed.
func (p *RedisProducer) Emit(ev Event) bool {
	if ev.EventID == "" {
		ev.EventID = NewEventID()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	if len(ev.PIITypes) > 0 {
		copied := make([]string, len(ev.PIITypes))
		copy(copied, ev.PIITypes)
		ev.PIITypes = copied
	}

	p.mu.RLock()
	defer p.mu.RUnlock()

	if p.closed {
		p.dropped.Add(1)
		return false
	}

	select {
	case p.ch <- ev:
		p.enqueued.Add(1)
		return true
	default:
		dropped := p.dropped.Add(1)
		if dropped == 1 || dropped%100 == 0 {
			p.logger.Warn("telemetry buffer full; dropping event",
				"event_id", ev.EventID,
				"request_id", ev.RequestID,
				"dropped_total", dropped,
			)
		}
		return false
	}
}

// Close stops accepting new events and waits for buffered events to drain to
// Redis until either the buffer is empty or ctx expires. Safe to call multiple times.
func (p *RedisProducer) Close(ctx context.Context) error {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.ch)
	}
	p.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}

	select {
	case <-p.done:
		p.drainCancel()
		return nil
	case <-ctx.Done():
		p.drainCancel()
		<-p.done
		return ctx.Err()
	}
}

// Stats returns a point-in-time snapshot of producer counters.
func (p *RedisProducer) Stats() ProducerStats {
	return ProducerStats{
		Enqueued:  p.enqueued.Load(),
		Published: p.published.Load(),
		Dropped:   p.dropped.Load(),
		Failed:    p.failed.Load(),
	}
}

func (p *RedisProducer) run() {
	defer close(p.done)

	for ev := range p.ch {
		if p.drainCtx.Err() != nil {
			p.dropped.Add(1)
			continue
		}
		p.publishOne(ev)
	}
}

func (p *RedisProducer) publishOne(ev Event) {
	payload, err := json.Marshal(ev)
	if err != nil {
		p.failed.Add(1)
		p.logger.Warn("telemetry event marshal failed",
			"event_id", ev.EventID,
			"request_id", ev.RequestID,
			"error", err.Error(),
		)
		return
	}

	pubCtx, cancel := context.WithTimeout(p.drainCtx, p.cfg.PublishTimeout)
	defer cancel()

	err = p.rdb.XAdd(pubCtx, &redis.XAddArgs{
		Stream: p.cfg.StreamKey,
		MaxLen: p.cfg.MaxLen,
		Approx: true,
		Values: map[string]any{
			"event_id": ev.EventID,
			"payload":  string(payload),
		},
	}).Err()
	if err != nil {
		p.failed.Add(1)
		p.logger.Warn("telemetry stream publish failed",
			"event_id", ev.EventID,
			"request_id", ev.RequestID,
			"stream", p.cfg.StreamKey,
			"error", err.Error(),
		)
		return
	}
	p.published.Add(1)
}
