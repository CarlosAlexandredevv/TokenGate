package breaker

import (
	"context"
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
