package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestLimiter(t *testing.T, cfg Config) (*RedisLimiter, *miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	rl, err := NewRedisLimiter(rdb, cfg)
	if err != nil {
		t.Fatalf("NewRedisLimiter: %v", err)
	}
	return rl, mr, rdb
}

func TestRL06AtomicAllowAndWindowTTL(t *testing.T) {
	ctx := context.Background()

	t.Run("RL-06 reserves RPM and TPM atomically with 120s TTL using Redis TIME", func(t *testing.T) {
		rl, mr, rdb := newTestLimiter(t, Config{})
		now := time.Unix(1700000080, 0).UTC() // 40s into minute window -> 20s left
		mr.SetTime(now)

		dec, err := rl.Allow(ctx, "key-1", Limits{RPM: 2, TPM: 100}, 40)
		if err != nil {
			t.Fatalf("Allow: %v", err)
		}
		windowID := now.UnixMilli() / 60000
		if !dec.Allowed || dec.FailOpen || dec.LimitedBy != "" {
			t.Fatalf("unexpected decision: %+v", dec)
		}
		if dec.WindowID != windowID || dec.ReservedTokens != 40 {
			t.Errorf("window=%d reserved=%d, want %d/40", dec.WindowID, dec.ReservedTokens, windowID)
		}
		if dec.LimitRPM != 2 || dec.RemainingRPM != 1 || dec.LimitTPM != 100 || dec.RemainingTPM != 60 {
			t.Errorf("unexpected remaining quotas: %+v", dec)
		}
		if dec.ResetSeconds != 20 {
			t.Errorf("ResetSeconds = %d, want 20", dec.ResetSeconds)
		}

		redisKey := fmt.Sprintf("rl:key-1:%d", windowID)
		if got := rdb.HGet(ctx, redisKey, "rpm").Val(); got != "1" {
			t.Errorf("redis rpm = %q, want 1", got)
		}
		if got := rdb.HGet(ctx, redisKey, "tpm").Val(); got != "40" {
			t.Errorf("redis tpm = %q, want 40", got)
		}
		if ttl := mr.TTL(redisKey); ttl <= 0 || ttl > 120*time.Second {
			t.Errorf("unexpected TTL %v, want (0, 120s]", ttl)
		}
	})

	t.Run("RL-06 TPM rejection does not increment RPM and RPM rejection does not increment TPM", func(t *testing.T) {
		now := time.Unix(1700000010, 0).UTC()
		rl, _, rdb := newTestLimiter(t, Config{Clock: func() time.Time { return now }})
		windowID := now.UnixMilli() / 60000
		redisKey := fmt.Sprintf("rl:key-atomic:%d", windowID)

		// TPM fails on first request -> neither rpm nor tpm mutated.
		dec, err := rl.Allow(ctx, "key-atomic", Limits{RPM: 2, TPM: 50}, 60)
		if err != nil {
			t.Fatalf("Allow TPM reject: %v", err)
		}
		if dec.Allowed || dec.LimitedBy != "tpm" || dec.RemainingRPM != 2 || dec.RemainingTPM != 50 || dec.ReservedTokens != 0 {
			t.Fatalf("unexpected TPM rejection: %+v", dec)
		}
		if exists := rdb.Exists(ctx, redisKey).Val(); exists != 0 {
			t.Fatalf("expected key %q not to be created on rejection", redisKey)
		}

		// Consume RPM=1, TPM=20.
		dec, err = rl.Allow(ctx, "key-atomic", Limits{RPM: 1, TPM: 100}, 20)
		if err != nil || !dec.Allowed {
			t.Fatalf("Allow valid: dec=%+v err=%v", dec, err)
		}

		// RPM fails -> tpm stays at 20.
		dec, err = rl.Allow(ctx, "key-atomic", Limits{RPM: 1, TPM: 100}, 20)
		if err != nil {
			t.Fatalf("Allow RPM reject: %v", err)
		}
		if dec.Allowed || dec.LimitedBy != "rpm" || dec.RemainingRPM != 0 || dec.RemainingTPM != 80 {
			t.Fatalf("unexpected RPM rejection: %+v", dec)
		}
		if got := rdb.HGet(ctx, redisKey, "tpm").Val(); got != "20" {
			t.Errorf("redis tpm mutated on RPM rejection: got %q, want 20", got)
		}
	})

	t.Run("RL-06 validates input bounds without calling Redis", func(t *testing.T) {
		rl, mr, _ := newTestLimiter(t, Config{})
		mr.Close()

		for _, tc := range []struct {
			keyID string
			lim   Limits
			est   int
		}{
			{keyID: "", lim: Limits{RPM: 1, TPM: 1}, est: 1},
			{keyID: "k1", lim: Limits{RPM: 0, TPM: 1}, est: 1},
			{keyID: "k1", lim: Limits{RPM: 1, TPM: 0}, est: 1},
			{keyID: "k1", lim: Limits{RPM: 1, TPM: 1}, est: -1},
		} {
			dec, err := rl.Allow(ctx, tc.keyID, tc.lim, tc.est)
			if !errors.Is(err, ErrInvalidInput) || dec.FailOpen {
				t.Errorf("Allow(%q, %+v, %d) = dec:%+v err:%v, want ErrInvalidInput without FailOpen", tc.keyID, tc.lim, tc.est, dec, err)
			}
		}
	})

	t.Run("RL-06 resets counters on next minute UTC window", func(t *testing.T) {
		now := time.Unix(1700000040, 0).UTC()
		rl, _, _ := newTestLimiter(t, Config{Clock: func() time.Time { return now }})

		if dec, err := rl.Allow(ctx, "key-roll", Limits{RPM: 1, TPM: 100}, 10); err != nil || !dec.Allowed {
			t.Fatalf("window 1 first call: dec=%+v err=%v", dec, err)
		}
		if dec, err := rl.Allow(ctx, "key-roll", Limits{RPM: 1, TPM: 100}, 10); err != nil || dec.Allowed {
			t.Fatalf("window 1 second call should reject: dec=%+v err=%v", dec, err)
		}

		now = now.Add(time.Minute)
		if dec, err := rl.Allow(ctx, "key-roll", Limits{RPM: 1, TPM: 100}, 10); err != nil || !dec.Allowed {
			t.Fatalf("window 2 first call should pass: dec=%+v err=%v", dec, err)
		}
	})
}

func TestRL07ConcurrencyAndIsolation(t *testing.T) {
	ctx := context.Background()

	t.Run("RL-07 concurrent burst never exceeds rpm_limit and isolates keys", func(t *testing.T) {
		now := time.Unix(1700000010, 0).UTC()
		rl, _, _ := newTestLimiter(t, Config{Clock: func() time.Time { return now }})

		const (
			workers  = 40
			rpmLimit = 10
		)
		var (
			wg       sync.WaitGroup
			allowedA atomic.Int32
			allowedB atomic.Int32
		)
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				dec, err := rl.Allow(ctx, "key-a", Limits{RPM: rpmLimit, TPM: 100000}, 10)
				if err != nil {
					t.Errorf("key-a Allow error: %v", err)
					return
				}
				if dec.Allowed {
					allowedA.Add(1)
				}
			}()
			go func() {
				defer wg.Done()
				<-start
				dec, err := rl.Allow(ctx, "key-b", Limits{RPM: rpmLimit, TPM: 100000}, 10)
				if err != nil {
					t.Errorf("key-b Allow error: %v", err)
					return
				}
				if dec.Allowed {
					allowedB.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if got := allowedA.Load(); got != rpmLimit {
			t.Errorf("key-a allowed = %d, want %d", got, rpmLimit)
		}
		if got := allowedB.Load(); got != rpmLimit {
			t.Errorf("key-b allowed = %d, want %d", got, rpmLimit)
		}
	})
}

func TestRL11EstimatePromptTokens(t *testing.T) {
	cases := []struct {
		name string
		msgs []provider.Message
		want int
	}{
		{name: "empty slice has minimum 1", msgs: nil, want: 1},
		{name: "single short message", msgs: []provider.Message{{Role: "user", Content: "hi"}}, want: 6},                                 // (6+3)/4 + 4 = 2+4 = 6
		{name: "exact multiple of 4", msgs: []provider.Message{{Role: "user", Content: "1234"}}, want: 6},                                // (8+3)/4 + 4 = 2+4 = 6
		{name: "multiple messages summed", msgs: []provider.Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "hello"}}}, // calculated below
	}
	cases[3].want = ((9+3)/4 + 4) + ((9+3)/4 + 4) // 7 + 7 = 14

	for _, tc := range cases {
		t.Run("RL-11 "+tc.name, func(t *testing.T) {
			if got := EstimatePromptTokens(tc.msgs); got != tc.want {
				t.Errorf("EstimatePromptTokens() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestRL12RL13RL14ReconcileRefundAndFailOpen(t *testing.T) {
	ctx := context.Background()

	t.Run("RL-12 reconciles TPM delta, clamps at 0, and ignores expired windows", func(t *testing.T) {
		now := time.Unix(1700000080, 0).UTC()
		rl, mr, rdb := newTestLimiter(t, Config{Clock: func() time.Time { return now }})

		dec, err := rl.Allow(ctx, "key-rec", Limits{RPM: 5, TPM: 200}, 40)
		if err != nil || !dec.Allowed {
			t.Fatalf("Allow: dec=%+v err=%v", dec, err)
		}
		redisKey := fmt.Sprintf("rl:key-rec:%d", dec.WindowID)

		// Actual usage 90 -> delta +50 -> tpm=90, remaining=110.
		rem, ok, err := rl.Reconcile(ctx, "key-rec", dec.WindowID, 50, 200)
		if err != nil || !ok || rem != 110 {
			t.Fatalf("Reconcile(+50): rem=%d ok=%v err=%v, want 110/true/nil", rem, ok, err)
		}
		if got := rdb.HGet(ctx, redisKey, "tpm").Val(); got != "90" {
			t.Errorf("redis tpm = %q, want 90", got)
		}
		if got := rdb.HGet(ctx, redisKey, "rpm").Val(); got != "1" {
			t.Errorf("redis rpm = %q, want 1", got)
		}

		// Negative delta beyond current count clamps at 0.
		rem, ok, err = rl.Reconcile(ctx, "key-rec", dec.WindowID, -500, 200)
		if err != nil || !ok || rem != 200 {
			t.Fatalf("Reconcile(-500): rem=%d ok=%v err=%v, want 200/true/nil", rem, ok, err)
		}
		if got := rdb.HGet(ctx, redisKey, "tpm").Val(); got != "0" {
			t.Errorf("redis tpm = %q, want 0 (clamped)", got)
		}

		// Expired window must not be resurrected.
		mr.FastForward(121 * time.Second)
		rem, ok, err = rl.Reconcile(ctx, "key-rec", dec.WindowID, 25, 200)
		if err != nil || ok || rem != 0 {
			t.Fatalf("Reconcile expired: rem=%d ok=%v err=%v, want 0/false/nil", rem, ok, err)
		}
		if exists := rdb.Exists(ctx, redisKey).Val(); exists != 0 {
			t.Errorf("expired key %q was resurrected", redisKey)
		}
	})

	t.Run("RL-13 refunds reserved TPM while keeping RPM intact", func(t *testing.T) {
		now := time.Unix(1700000080, 0).UTC()
		rl, _, rdb := newTestLimiter(t, Config{Clock: func() time.Time { return now }})

		dec, err := rl.Allow(ctx, "key-ref", Limits{RPM: 1, TPM: 100}, 45)
		if err != nil || !dec.Allowed {
			t.Fatalf("Allow: dec=%+v err=%v", dec, err)
		}
		rem, ok, err := rl.Reconcile(ctx, "key-ref", dec.WindowID, -dec.ReservedTokens, 100)
		if err != nil || !ok || rem != 100 {
			t.Fatalf("Reconcile refund: rem=%d ok=%v err=%v, want 100/true/nil", rem, ok, err)
		}
		redisKey := fmt.Sprintf("rl:key-ref:%d", dec.WindowID)
		if got := rdb.HGet(ctx, redisKey, "tpm").Val(); got != "0" {
			t.Errorf("redis tpm = %q, want 0", got)
		}
		if got := rdb.HGet(ctx, redisKey, "rpm").Val(); got != "1" {
			t.Errorf("redis rpm = %q, want 1 (RPM retained)", got)
		}
	})

	t.Run("RL-14 fails open on Redis error and Reconcile validates input and returns error", func(t *testing.T) {
		rl, mr, _ := newTestLimiter(t, Config{})
		if _, _, err := rl.Reconcile(ctx, "", 1, 10, 100); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("Reconcile empty keyID err = %v, want ErrInvalidInput", err)
		}
		if _, _, err := rl.Reconcile(ctx, "k1", 1, 10, 0); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("Reconcile zero limitTPM err = %v, want ErrInvalidInput", err)
		}

		mr.Close()
		dec, err := rl.Allow(ctx, "k1", Limits{RPM: 1, TPM: 100}, 10)
		if err == nil {
			t.Fatal("expected Redis error from Allow on closed miniredis, got nil")
		}
		if !dec.Allowed || !dec.FailOpen {
			t.Errorf("Allow on Redis error = %+v, want Allowed=true FailOpen=true", dec)
		}
		if _, ok, err := rl.Reconcile(ctx, "k1", 1, 10, 100); err == nil || ok {
			t.Errorf("Reconcile on Redis error = ok:%v err:%v, want false/non-nil", ok, err)
		}
	})
}
