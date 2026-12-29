package breaker

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestRedisBreakerInspectStates(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	now := time.Date(2026, 12, 29, 17, 0, 0, 0, time.UTC)
	br, err := NewRedisBreaker(rdb, Config{
		FailureThreshold:  2,
		Cooldown:          30 * time.Second,
		HalfOpenMaxProbes: 1,
		ProbeLease:        10 * time.Second,
		Clock:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewRedisBreaker: %v", err)
	}

	ctx := context.Background()

	// 1. Fresh provider -> CLOSED
	snap, err := br.Inspect(ctx, "openai-primary")
	if err != nil {
		t.Fatalf("Inspect(fresh): %v", err)
	}
	if snap.State != StateClosed || snap.Failures != 0 || snap.FailureThreshold != 2 {
		t.Fatalf("unexpected fresh snapshot: %+v", snap)
	}

	// 2. One failure -> still CLOSED with failures=1
	if err := br.RecordFailure(ctx, "openai-primary", ""); err != nil {
		t.Fatalf("RecordFailure(1): %v", err)
	}
	snap, err = br.Inspect(ctx, "openai-primary")
	if err != nil || snap.State != StateClosed || snap.Failures != 1 {
		t.Fatalf("expected closed/1, got %+v err=%v", snap, err)
	}

	// 3. Second failure -> OPEN
	if err := br.RecordFailure(ctx, "openai-primary", ""); err != nil {
		t.Fatalf("RecordFailure(2): %v", err)
	}
	snap, err = br.Inspect(ctx, "openai-primary")
	if err != nil || snap.State != StateOpen || snap.OpenUntil == nil {
		t.Fatalf("expected open with OpenUntil, got %+v err=%v", snap, err)
	}

	// 4. Advance past cooldown -> Inspect reports HALF-OPEN without mutating Redis
	now = now.Add(31 * time.Second)
	snap, err = br.Inspect(ctx, "openai-primary")
	if err != nil || snap.State != StateHalfOpen {
		t.Fatalf("expected half-open after cooldown, got %+v err=%v", snap, err)
	}

	// 5. Allow acquires active probe -> Inspect reports HALF-OPEN with ProbeUntil
	permit, err := br.Allow(ctx, "openai-primary")
	if err != nil || !permit.Allowed || !permit.IsProbe {
		t.Fatalf("expected probe permit, got %+v err=%v", permit, err)
	}
	snap, err = br.Inspect(ctx, "openai-primary")
	if err != nil || snap.State != StateHalfOpen || snap.ProbeUntil == nil {
		t.Fatalf("expected half-open with ProbeUntil, got %+v err=%v", snap, err)
	}

	// 6. Success closes breaker
	if err := br.RecordSuccess(ctx, "openai-primary", permit.Token); err != nil {
		t.Fatalf("RecordSuccess: %v", err)
	}
	snap, err = br.Inspect(ctx, "openai-primary")
	if err != nil || snap.State != StateClosed || snap.Failures != 0 {
		t.Fatalf("expected closed/0 after probe success, got %+v err=%v", snap, err)
	}
}

func TestMemoryBreakerLifecycleAndReset(t *testing.T) {
	now := time.Date(2026, 12, 29, 17, 0, 0, 0, time.UTC)
	mb, err := NewMemoryBreaker(Config{
		FailureThreshold:  2,
		Cooldown:          15 * time.Second,
		HalfOpenMaxProbes: 1,
		ProbeLease:        5 * time.Second,
		Clock:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewMemoryBreaker: %v", err)
	}
	ctx := context.Background()

	_ = mb.RecordFailure(ctx, "sandbox-primary", "")
	_ = mb.RecordFailure(ctx, "sandbox-primary", "")
	p, _ := mb.Allow(ctx, "sandbox-primary")
	if p.Allowed || p.State != StateOpen {
		t.Fatalf("expected blocked/open, got %+v", p)
	}

	snap, _ := mb.Inspect(ctx, "sandbox-primary")
	if snap.State != StateOpen {
		t.Fatalf("expected open snapshot, got %+v", snap)
	}

	mb.Reset()
	snap, _ = mb.Inspect(ctx, "sandbox-primary")
	if snap.State != StateClosed || snap.Failures != 0 {
		t.Fatalf("expected closed/0 after Reset, got %+v", snap)
	}
}
