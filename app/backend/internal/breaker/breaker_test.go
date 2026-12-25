package breaker

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestBreaker(t *testing.T, cfg Config) (*RedisBreaker, *miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	br, err := NewRedisBreaker(rdb, cfg)
	if err != nil {
		t.Fatalf("NewRedisBreaker: %v", err)
	}
	return br, mr, rdb
}

func TestRedisBreakerStateTransitions(t *testing.T) {
	ctx := context.Background()

	t.Run("CB-01 opens after failureThreshold consecutive failures", func(t *testing.T) {
		now := time.Unix(1700000000, 0)
		br, mr, rdb := newTestBreaker(t, Config{
			FailureThreshold:  3,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        20 * time.Second,
			Clock:             func() time.Time { return now },
		})

		for i := 0; i < 2; i++ {
			if err := br.RecordFailure(ctx, "openai", ""); err != nil {
				t.Fatalf("RecordFailure %d: %v", i, err)
			}
			permit, err := br.Allow(ctx, "openai")
			if err != nil || !permit.Allowed || permit.State != StateClosed {
				t.Fatalf("after %d failures: permit=%+v err=%v, want allowed closed", i+1, permit, err)
			}
		}

		if err := br.RecordFailure(ctx, "openai", ""); err != nil {
			t.Fatalf("RecordFailure 3: %v", err)
		}
		state := rdb.HGet(ctx, "cb:openai", "state").Val()
		if state != string(StateOpen) {
			t.Fatalf("redis state = %q, want open", state)
		}
		if ttl := mr.TTL("cb:openai"); ttl <= 0 {
			t.Fatalf("expected positive TTL on cb:openai, got %v", ttl)
		}
	})

	t.Run("CB-02 denies calls while OPEN before cooldown expires", func(t *testing.T) {
		now := time.Unix(1700000000, 0)
		br, _, _ := newTestBreaker(t, Config{
			FailureThreshold:  1,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        20 * time.Second,
			Clock:             func() time.Time { return now },
		})

		if err := br.RecordFailure(ctx, "anthropic", ""); err != nil {
			t.Fatalf("RecordFailure: %v", err)
		}
		now = now.Add(29 * time.Second)
		permit, err := br.Allow(ctx, "anthropic")
		if err != nil {
			t.Fatalf("Allow: %v", err)
		}
		if permit.Allowed || permit.State != StateOpen {
			t.Fatalf("permit = %+v, want denied open", permit)
		}
	})

	t.Run("CB-03 transitions OPEN to HALF-OPEN after cooldown using Redis TIME", func(t *testing.T) {
		br, mr, rdb := newTestBreaker(t, Config{
			FailureThreshold:  1,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        20 * time.Second,
			// Clock == nil verifies production path using Redis server TIME.
		})
		start := time.Unix(1700000000, 0)
		mr.SetTime(start)

		if err := br.RecordFailure(ctx, "gemini", ""); err != nil {
			t.Fatalf("RecordFailure: %v", err)
		}
		if permit, _ := br.Allow(ctx, "gemini"); permit.Allowed {
			t.Fatalf("expected OPEN denial before cooldown, got %+v", permit)
		}

		mr.FastForward(30 * time.Second)
		mr.SetTime(start.Add(30 * time.Second))

		permit, err := br.Allow(ctx, "gemini")
		if err != nil {
			t.Fatalf("Allow: %v", err)
		}
		if !permit.Allowed || permit.State != StateHalfOpen || !permit.IsProbe || permit.Token == "" {
			t.Fatalf("permit = %+v, want allowed half-open probe with token", permit)
		}
		if got := rdb.HGet(ctx, "cb:gemini", "state").Val(); got != string(StateHalfOpen) {
			t.Fatalf("redis state = %q, want half-open", got)
		}
	})

	t.Run("CB-06 closes HALF-OPEN and resets failures on probe success", func(t *testing.T) {
		now := time.Unix(1700000000, 0)
		br, _, rdb := newTestBreaker(t, Config{
			FailureThreshold:  1,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        20 * time.Second,
			Clock:             func() time.Time { return now },
		})

		_ = br.RecordFailure(ctx, "p1", "")
		now = now.Add(31 * time.Second)
		probe, err := br.Allow(ctx, "p1")
		if err != nil || !probe.IsProbe {
			t.Fatalf("Allow probe: %+v err=%v", probe, err)
		}

		if err := br.RecordSuccess(ctx, "p1", probe.Token); err != nil {
			t.Fatalf("RecordSuccess: %v", err)
		}
		if got := rdb.HGet(ctx, "cb:p1", "state").Val(); got != string(StateClosed) {
			t.Fatalf("state = %q, want closed", got)
		}
		if got := rdb.HGet(ctx, "cb:p1", "failures").Val(); got != "0" {
			t.Fatalf("failures = %q, want 0", got)
		}
		if got := rdb.HGet(ctx, "cb:p1", "probe_token").Val(); got != "" {
			t.Fatalf("probe_token = %q, want empty", got)
		}
	})

	t.Run("CB-07 re-opens HALF-OPEN with fresh cooldown on probe failure", func(t *testing.T) {
		now := time.Unix(1700000000, 0)
		br, _, rdb := newTestBreaker(t, Config{
			FailureThreshold:  1,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        20 * time.Second,
			Clock:             func() time.Time { return now },
		})

		_ = br.RecordFailure(ctx, "p1", "")
		now = now.Add(31 * time.Second)
		probe, err := br.Allow(ctx, "p1")
		if err != nil || !probe.IsProbe {
			t.Fatalf("Allow probe: %+v err=%v", probe, err)
		}

		if err := br.RecordFailure(ctx, "p1", probe.Token); err != nil {
			t.Fatalf("RecordFailure: %v", err)
		}
		if got := rdb.HGet(ctx, "cb:p1", "state").Val(); got != string(StateOpen) {
			t.Fatalf("state = %q, want open", got)
		}
		now = now.Add(29 * time.Second)
		if permit, _ := br.Allow(ctx, "p1"); permit.Allowed {
			t.Fatalf("expected OPEN denial during new cooldown, got %+v", permit)
		}
	})

	t.Run("CB-04 release probe frees HALF-OPEN lease without tripping OPEN", func(t *testing.T) {
		now := time.Unix(1700000000, 0)
		br, _, rdb := newTestBreaker(t, Config{
			FailureThreshold:  1,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        20 * time.Second,
			Clock:             func() time.Time { return now },
		})

		_ = br.RecordFailure(ctx, "p1", "")
		now = now.Add(31 * time.Second)
		probe1, err := br.Allow(ctx, "p1")
		if err != nil || !probe1.IsProbe {
			t.Fatalf("Allow probe1: %+v err=%v", probe1, err)
		}
		if err := br.ReleaseProbe(ctx, "p1", probe1.Token); err != nil {
			t.Fatalf("ReleaseProbe: %v", err)
		}
		if got := rdb.HGet(ctx, "cb:p1", "state").Val(); got != string(StateHalfOpen) {
			t.Fatalf("state = %q, want half-open", got)
		}
		probe2, err := br.Allow(ctx, "p1")
		if err != nil || !probe2.Allowed || !probe2.IsProbe || probe2.Token == probe1.Token {
			t.Fatalf("probe2 = %+v err=%v, want new probe allowed", probe2, err)
		}
	})

	t.Run("CB-05 concurrent requests in HALF-OPEN allow at most 1 probe", func(t *testing.T) {
		now := time.Unix(1700000000, 0)
		br, _, _ := newTestBreaker(t, Config{
			FailureThreshold:  1,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        20 * time.Second,
			Clock:             func() time.Time { return now },
		})

		_ = br.RecordFailure(ctx, "p1", "")
		now = now.Add(31 * time.Second)

		const callers = 20
		var allowedCount atomic.Int32
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(callers)
		for i := 0; i < callers; i++ {
			go func() {
				defer wg.Done()
				<-start
				permit, err := br.Allow(ctx, "p1")
				if err == nil && permit.Allowed {
					allowedCount.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if got := allowedCount.Load(); got != 1 {
			t.Fatalf("allowed probes = %d, want exactly 1", got)
		}

		// After lease expiry, a stale crashed probe must not wedge HALF-OPEN forever.
		now = now.Add(21 * time.Second)
		permit, err := br.Allow(ctx, "p1")
		if err != nil || !permit.Allowed || !permit.IsProbe {
			t.Fatalf("after lease expiry: permit=%+v err=%v, want allowed probe", permit, err)
		}
	})

	t.Run("CB-05 key TTL covers long probe lease longer than 2x cooldown", func(t *testing.T) {
		now := time.Unix(1700000000, 0)
		br, mr, rdb := newTestBreaker(t, Config{
			FailureThreshold:  1,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        80 * time.Second,
			Clock:             func() time.Time { return now },
		})

		_ = br.RecordFailure(ctx, "long-lease", "")
		now = now.Add(31 * time.Second)
		probe, err := br.Allow(ctx, "long-lease")
		if err != nil || !probe.Allowed || !probe.IsProbe {
			t.Fatalf("Allow probe: %+v err=%v", probe, err)
		}

		// Advancing past 2x cooldown (61s) must NOT delete cb:long-lease while the 80s probe lease is active.
		mr.FastForward(61 * time.Second)
		now = now.Add(61 * time.Second)
		if got := rdb.HGet(ctx, "cb:long-lease", "state").Val(); got != string(StateHalfOpen) {
			t.Fatalf("state after 61s = %q, want half-open", got)
		}
		if permit, _ := br.Allow(ctx, "long-lease"); permit.Allowed {
			t.Fatalf("expected concurrent caller denied while 80s probe lease active, got %+v", permit)
		}

		if _, err := NewRedisBreaker(rdb, Config{
			FailureThreshold:  1,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        80 * time.Second,
			KeyTTL:            60 * time.Second,
		}); err == nil {
			t.Fatal("expected validation error when KeyTTL < ProbeLease, got nil")
		}
	})

	t.Run("CB-09 fails open and logs error when Redis is unreachable", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		mr := miniredis.RunT(t)
		addr := mr.Addr()
		mr.Close()

		rdb := redis.NewClient(&redis.Options{
			Addr:         addr,
			DialTimeout:  100 * time.Millisecond,
			ReadTimeout:  100 * time.Millisecond,
			WriteTimeout: 100 * time.Millisecond,
			MaxRetries:   0,
		})
		t.Cleanup(func() { _ = rdb.Close() })

		br, err := NewRedisBreaker(rdb, Config{
			FailureThreshold:  1,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        20 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewRedisBreaker: %v", err)
		}

		permit, err := br.Allow(ctx, "down-redis-provider")
		if err == nil {
			t.Fatal("expected redis error, got nil")
		}
		if !permit.Allowed || !permit.FailOpen {
			t.Fatalf("permit = %+v, want Allowed=true FailOpen=true", permit)
		}
		logs := logBuf.String()
		for _, want := range []string{`"level":"ERROR"`, `"provider":"down-redis-provider"`, `"op":"allow"`} {
			if !strings.Contains(logs, want) {
				t.Errorf("log missing %s: %s", want, logs)
			}
		}
	})

	t.Run("CB-10 logs all state transitions with provider, from_state, and to_state", func(t *testing.T) {
		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })

		now := time.Unix(1700000000, 0)
		br, _, _ := newTestBreaker(t, Config{
			FailureThreshold:  1,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        20 * time.Second,
			Clock:             func() time.Time { return now },
		})

		_ = br.RecordFailure(ctx, "tr-prov", "")
		now = now.Add(31 * time.Second)
		probe1, _ := br.Allow(ctx, "tr-prov")
		_ = br.RecordFailure(ctx, "tr-prov", probe1.Token)
		now = now.Add(31 * time.Second)
		probe2, _ := br.Allow(ctx, "tr-prov")
		_ = br.RecordSuccess(ctx, "tr-prov", probe2.Token)

		logs := logBuf.String()
		for _, want := range []string{
			`"provider":"tr-prov","from_state":"closed","to_state":"open"`,
			`"provider":"tr-prov","from_state":"open","to_state":"half-open"`,
			`"provider":"tr-prov","from_state":"half-open","to_state":"open"`,
			`"provider":"tr-prov","from_state":"half-open","to_state":"closed"`,
		} {
			if !strings.Contains(logs, want) {
				t.Errorf("log missing transition %s: %s", want, logs)
			}
		}
	})

	t.Run("CB-08 resets consecutive failures on success in CLOSED", func(t *testing.T) {
		now := time.Unix(1700000000, 0)
		br, _, rdb := newTestBreaker(t, Config{
			FailureThreshold:  3,
			Cooldown:          30 * time.Second,
			HalfOpenMaxProbes: 1,
			ProbeLease:        20 * time.Second,
			Clock:             func() time.Time { return now },
		})

		_ = br.RecordFailure(ctx, "p1", "")
		_ = br.RecordFailure(ctx, "p1", "")
		if err := br.RecordSuccess(ctx, "p1", ""); err != nil {
			t.Fatalf("RecordSuccess: %v", err)
		}
		if got := rdb.HGet(ctx, "cb:p1", "failures").Val(); got != "0" {
			t.Fatalf("failures = %q, want 0", got)
		}
		// Two more failures must not open the breaker because the counter reset.
		_ = br.RecordFailure(ctx, "p1", "")
		_ = br.RecordFailure(ctx, "p1", "")
		permit, err := br.Allow(ctx, "p1")
		if err != nil || !permit.Allowed || permit.State != StateClosed {
			t.Fatalf("permit = %+v err=%v, want allowed closed", permit, err)
		}
	})
}
