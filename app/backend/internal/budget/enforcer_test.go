package budget

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type memoryUsageStore struct {
	mu          sync.Mutex
	rows        map[string]UsageRecord
	getErr      error
	addErr      error
	getCalls    atomic.Int32
	addCalls    atomic.Int32
	lastDelta   int64
	lastAlerted *time.Time
}

func newMemoryUsageStore() *memoryUsageStore {
	return &memoryUsageStore{rows: make(map[string]UsageRecord)}
}

func (m *memoryUsageStore) usageKey(keyID, month string) string {
	return keyID + ":" + month
}

func (m *memoryUsageStore) GetUsage(_ context.Context, keyID, billingMonth string) (UsageRecord, error) {
	m.getCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return UsageRecord{}, m.getErr
	}
	return m.rows[m.usageKey(keyID, billingMonth)], nil
}

func (m *memoryUsageStore) AddUsage(_ context.Context, keyID, billingMonth string, spentDeltaMicroUSD int64, softAlertedAt *time.Time) error {
	m.addCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastDelta = spentDeltaMicroUSD
	if m.addErr != nil {
		return m.addErr
	}
	k := m.usageKey(keyID, billingMonth)
	rec := m.rows[k]
	rec.SpentMicroUSD += spentDeltaMicroUSD
	if rec.SoftLimitAlertedAt == nil && softAlertedAt != nil {
		t := softAlertedAt.UTC()
		rec.SoftLimitAlertedAt = &t
		m.lastAlerted = &t
	}
	m.rows[k] = rec
	return nil
}

func newTestEnforcer(t *testing.T, mr *miniredis.Miniredis, usage UsageStore, clock func() time.Time) (*RedisEnforcer, *redis.Client) {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := NewPricingCache(&fakePricingStore{data: map[string]Price{}}, PricingConfig{
		Fallback: Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 3_000_000},
		Clock:    clock,
	})
	enf, err := NewRedisEnforcer(rdb, usage, cache, Config{Clock: clock})
	if err != nil {
		t.Fatalf("NewRedisEnforcer: %v", err)
	}
	return enf, rdb
}

func TestBUD07AtomicReserveAndRollover(t *testing.T) {
	t.Run("BUD-07 allows exact boundary, denies +1 without incrementing, and sets 35d TTL", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		usage := newMemoryUsageStore()
		enf, rdb := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		dec1, err := enf.Reserve(context.Background(), "key-1", 100, 60)
		if err != nil {
			t.Fatalf("Reserve 1: %v", err)
		}
		if !dec1.Allowed || dec1.BillingMonth != "2026-12" || dec1.SpentMicroUSD != 60 || dec1.ReservedMicroUSD != 60 || dec1.Epoch == "" {
			t.Fatalf("unexpected dec1: %+v", dec1)
		}

		// Exact boundary (60 + 40 == 100) must be allowed.
		dec2, err := enf.Reserve(context.Background(), "key-1", 100, 40)
		if err != nil {
			t.Fatalf("Reserve 2: %v", err)
		}
		if !dec2.Allowed || dec2.SpentMicroUSD != 100 || dec2.Epoch != dec1.Epoch {
			t.Fatalf("unexpected dec2: %+v", dec2)
		}

		// Over budget (100 + 1 > 100) must be denied without incrementing spent.
		dec3, err := enf.Reserve(context.Background(), "key-1", 100, 1)
		if err != nil {
			t.Fatalf("Reserve 3: %v", err)
		}
		if dec3.Allowed || dec3.SpentMicroUSD != 100 || dec3.ReservedMicroUSD != 0 {
			t.Fatalf("unexpected dec3: %+v", dec3)
		}

		ttl, err := rdb.TTL(context.Background(), "budget:key-1:2026-12").Result()
		if err != nil {
			t.Fatalf("TTL: %v", err)
		}
		if ttl < 34*24*time.Hour || ttl > 36*24*time.Hour {
			t.Errorf("TTL = %s, want ~35 days", ttl)
		}
	})

	t.Run("BUD-07 rolls over billing_month accurately across leap day and year boundary", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2024, 2, 29, 23, 59, 59, 0, time.UTC)
		usage := newMemoryUsageStore()
		enf, _ := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		dLeap, err := enf.Reserve(context.Background(), "key-r", 100, 10)
		if err != nil || dLeap.BillingMonth != "2024-02" {
			t.Fatalf("leap day month = %q err=%v, want 2024-02", dLeap.BillingMonth, err)
		}

		now = time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
		dDec, err := enf.Reserve(context.Background(), "key-r", 100, 10)
		if err != nil || dDec.BillingMonth != "2026-12" {
			t.Fatalf("dec 31 month = %q err=%v, want 2026-12", dDec.BillingMonth, err)
		}

		now = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
		dJan, err := enf.Reserve(context.Background(), "key-r", 100, 100)
		if err != nil || !dJan.Allowed || dJan.BillingMonth != "2027-01" || dJan.SpentMicroUSD != 100 {
			t.Fatalf("jan 1 rollover = %+v err=%v", dJan, err)
		}
	})
}

func TestBUD08ConcurrencyAndIsolation(t *testing.T) {
	t.Run("BUD-08 concurrent reservations never exceed cap and isolate keys", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		usage := newMemoryUsageStore()
		enf, _ := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		const (
			goroutines = 40
			capMicro   = int64(100)
			costEach   = int64(10)
		)
		var (
			wg      sync.WaitGroup
			allowed atomic.Int32
		)
		start := make(chan struct{})
		for i := 0; i < goroutines; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				dec, err := enf.Reserve(context.Background(), "key-hot", capMicro, costEach)
				if err != nil {
					t.Errorf("Reserve error: %v", err)
					return
				}
				if dec.Allowed {
					allowed.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if got := allowed.Load(); got != 10 {
			t.Fatalf("allowed = %d, want 10 (exact cap 100 / 10)", got)
		}

		// Separate key must remain completely unaffected.
		other, err := enf.Reserve(context.Background(), "key-other", capMicro, capMicro)
		if err != nil || !other.Allowed || other.SpentMicroUSD != capMicro {
			t.Fatalf("key-other = %+v err=%v, want allowed", other, err)
		}
	})
}

type pausingUsageStore struct {
	*memoryUsageStore
	onFirstGet func()
	once       sync.Once
}

func (p *pausingUsageStore) GetUsage(ctx context.Context, keyID, billingMonth string) (UsageRecord, error) {
	rec, err := p.memoryUsageStore.GetUsage(ctx, keyID, billingMonth)
	if p.onFirstGet != nil {
		p.once.Do(p.onFirstGet)
	}
	return rec, err
}

func TestBUD14RehydrationAndFailClosed(t *testing.T) {
	t.Run("BUD-14 aborts stale rehydration after Redis eviction and retries fresh PostgreSQL state", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		base := newMemoryUsageStore()
		alertedAt := now
		usage := &pausingUsageStore{
			memoryUsageStore: base,
			onFirstGet: func() {
				// Simulate Request B completing and persisting 80 + alerted=true to PostgreSQL,
				// followed by a Redis flush/eviction while Request A holds the stale (0, nil) read.
				base.mu.Lock()
				base.rows["key-stale:2026-12"] = UsageRecord{
					SpentMicroUSD:      80,
					SoftLimitAlertedAt: &alertedAt,
				}
				base.mu.Unlock()
				mr.FlushAll()
			},
		}
		enf, _ := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		dec, err := enf.Reserve(context.Background(), "key-stale", 100, 50)
		if err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		if dec.Allowed || dec.SpentMicroUSD != 80 {
			t.Fatalf("expected denied against fresh PG spent=80, got %+v", dec)
		}
		if got := mr.HGet("budget:key-stale:2026-12", "spent_micro_usd"); got != "80" {
			t.Errorf("redis spent = %q, want 80", got)
		}
		if got := mr.HGet("budget:key-stale:2026-12", "soft_limit_alerted"); got != "1" {
			t.Errorf("redis soft_limit_alerted = %q, want 1", got)
		}
		if calls := base.getCalls.Load(); calls != 2 {
			t.Errorf("GetUsage calls = %d, want 2 (retried after fencing lock vanished)", calls)
		}
	})

	t.Run("BUD-14 rehydrates Redis from PostgreSQL after eviction using HSETNX", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		alertedAt := now.Add(-time.Hour)
		usage := newMemoryUsageStore()
		usage.rows["key-rehy:2026-12"] = UsageRecord{
			SpentMicroUSD:      80,
			SoftLimitAlertedAt: &alertedAt,
		}
		enf, _ := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		// First call hits cache miss and hydrates 80 micro-USD + alerted=1 from PG.
		dec1, err := enf.Reserve(context.Background(), "key-rehy", 100, 15)
		if err != nil {
			t.Fatalf("Reserve 1: %v", err)
		}
		if !dec1.Allowed || dec1.SpentMicroUSD != 95 || dec1.SoftLimitTriggered {
			t.Fatalf("expected allowed with spent=95 and no duplicate soft alert, got %+v", dec1)
		}

		// Second call hits warm Redis (no extra GetUsage call) and gets denied (95+10 > 100).
		dec2, err := enf.Reserve(context.Background(), "key-rehy", 100, 10)
		if err != nil {
			t.Fatalf("Reserve 2: %v", err)
		}
		if dec2.Allowed || dec2.SpentMicroUSD != 95 {
			t.Fatalf("expected denied at 95, got %+v", dec2)
		}
		if got := usage.getCalls.Load(); got != 1 {
			t.Errorf("GetUsage calls = %d, want 1", got)
		}

		// Flush Redis to simulate restart/eviction; next call must rehydrate 80 from PG again.
		mr.FlushAll()
		dec3, err := enf.Reserve(context.Background(), "key-rehy", 100, 25)
		if err != nil {
			t.Fatalf("Reserve 3 after flush: %v", err)
		}
		if dec3.Allowed || dec3.SpentMicroUSD != 80 {
			t.Fatalf("expected denied against rehydrated 80, got %+v", dec3)
		}
	})

	t.Run("BUD-14 returns error when PostgreSQL fails during rehydration", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		usage := newMemoryUsageStore()
		usage.getErr = errors.New("postgres unreachable")
		enf, _ := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		if _, err := enf.Reserve(context.Background(), "key-err", 100, 10); err == nil {
			t.Fatal("expected error when PostgreSQL fails during rehydration, got nil")
		}
	})
}

func TestBUD11ReconcileAndEpochGuard(t *testing.T) {
	t.Run("BUD-11 applies positive and negative deltas, clamps at 0, and persists actual spend", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		usage := newMemoryUsageStore()
		enf, _ := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		dec, err := enf.Reserve(context.Background(), "key-rec", 100, 30)
		if err != nil || !dec.Allowed {
			t.Fatalf("Reserve: %+v err=%v", dec, err)
		}

		// Positive delta (actual 50 > reserved 30)
		res, err := enf.Reconcile(context.Background(), "key-rec", dec, 50)
		if err != nil || !res.OK || res.SpentMicroUSD != 50 {
			t.Fatalf("Reconcile positive: %+v err=%v", res, err)
		}
		if got := usage.rows["key-rec:2026-12"].SpentMicroUSD; got != 50 {
			t.Errorf("PG spent = %d, want 50", got)
		}

		// Negative delta (actual 10 < reserved 40)
		dec2, err := enf.Reserve(context.Background(), "key-rec", 100, 40)
		if err != nil || !dec2.Allowed {
			t.Fatalf("Reserve 2: %+v err=%v", dec2, err)
		}
		res2, err := enf.Reconcile(context.Background(), "key-rec", dec2, 10)
		if err != nil || !res2.OK || res2.SpentMicroUSD != 60 {
			t.Fatalf("Reconcile negative: %+v err=%v", res2, err)
		}
		if got := usage.rows["key-rec:2026-12"].SpentMicroUSD; got != 60 {
			t.Errorf("PG spent = %d, want 60", got)
		}
	})

	t.Run("BUD-11 on epoch mismatch adds actualMicroUSD directly instead of relative delta", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		usage := newMemoryUsageStore()
		enf, _ := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		decA, err := enf.Reserve(context.Background(), "key-ep", 200, 30)
		if err != nil || !decA.Allowed {
			t.Fatalf("Reserve A: %+v err=%v", decA, err)
		}
		// Simulate Redis restart/eviction and Request B rehydrating a new epoch.
		mr.FlushAll()
		decB, err := enf.Reserve(context.Background(), "key-ep", 200, 20)
		if err != nil || !decB.Allowed || decB.Epoch == decA.Epoch {
			t.Fatalf("Reserve B: %+v err=%v", decB, err)
		}

		// Request A finishes with actual == reserved (30); Redis must become 20 + 30 = 50 (not 20 + 0).
		resA, err := enf.Reconcile(context.Background(), "key-ep", decA, 30)
		if err != nil || !resA.OK || resA.SpentMicroUSD != 50 {
			t.Fatalf("Reconcile A after epoch change: %+v err=%v, want spent=50", resA, err)
		}
		if got := usage.rows["key-ep:2026-12"].SpentMicroUSD; got != 30 {
			t.Errorf("PG spent = %d, want 30", got)
		}
	})
}

func TestBUD12RefundAndEpochGuard(t *testing.T) {
	t.Run("BUD-12 refunds reservation in Redis without writing PostgreSQL and ignores mismatched epoch", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		usage := newMemoryUsageStore()
		enf, _ := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		dec, err := enf.Reserve(context.Background(), "key-ref", 100, 40)
		if err != nil || !dec.Allowed {
			t.Fatalf("Reserve: %+v err=%v", dec, err)
		}
		ok, err := enf.Refund(context.Background(), "key-ref", dec)
		if err != nil || !ok {
			t.Fatalf("Refund: ok=%v err=%v", ok, err)
		}
		if got := mr.HGet("budget:key-ref:2026-12", "spent_micro_usd"); got != "0" {
			t.Errorf("redis spent after refund = %q, want 0", got)
		}
		if calls := usage.addCalls.Load(); calls != 0 {
			t.Errorf("AddUsage calls on refund = %d, want 0", calls)
		}

		// Orphaned refund across epoch boundary must be a no-op and never wipe Request B.
		decA, err := enf.Reserve(context.Background(), "key-ref", 100, 40)
		if err != nil || !decA.Allowed {
			t.Fatalf("Reserve A: %+v err=%v", decA, err)
		}
		mr.FlushAll()
		decB, err := enf.Reserve(context.Background(), "key-ref", 100, 25)
		if err != nil || !decB.Allowed {
			t.Fatalf("Reserve B: %+v err=%v", decB, err)
		}
		okA, err := enf.Refund(context.Background(), "key-ref", decA)
		if err != nil || okA {
			t.Fatalf("orphaned Refund A = ok:%v err:%v, want ok:false err:nil", okA, err)
		}
		if got := mr.HGet("budget:key-ref:2026-12", "spent_micro_usd"); got != "25" {
			t.Errorf("redis spent after orphaned refund = %q, want 25 (B preserved)", got)
		}
	})
}

func TestBUD13SoftLimitSingleShot(t *testing.T) {
	t.Run("BUD-13 fires once at exact 80 percent under concurrency, persists alerted_at, and resets on refunded reserve", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		usage := newMemoryUsageStore()
		enf, _ := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		// 79 / 100 must not trigger.
		d79, err := enf.Reserve(context.Background(), "key-soft", 100, 79)
		if err != nil || d79.SoftLimitTriggered {
			t.Fatalf("79/100 unexpected soft trigger: %+v err=%v", d79, err)
		}

		// 20 concurrent requests of 1 micro-USD each crossing 80/100: exactly 1 triggers.
		var (
			wg        sync.WaitGroup
			triggered atomic.Int32
		)
		start := make(chan struct{})
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				d, err := enf.Reserve(context.Background(), "key-soft", 100, 1)
				if err != nil {
					t.Errorf("Reserve error: %v", err)
					return
				}
				if d.SoftLimitTriggered {
					triggered.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if got := triggered.Load(); got != 1 {
			t.Fatalf("SoftLimitTriggered count = %d, want 1", got)
		}

		// Zero-cost reconcile on a reservation that crossed 80% must still persist soft_limit_alerted_at.
		mr.FlushAll()
		dZero, err := enf.Reserve(context.Background(), "key-zero", 100, 80)
		if err != nil || !dZero.SoftLimitTriggered {
			t.Fatalf("Reserve 80/100: %+v err=%v", dZero, err)
		}
		if _, err := enf.Reconcile(context.Background(), "key-zero", dZero, 0); err != nil {
			t.Fatalf("Reconcile zero: %v", err)
		}
		if usage.rows["key-zero:2026-12"].SoftLimitAlertedAt == nil {
			t.Fatal("expected soft_limit_alerted_at persisted even when actualMicroUSD == 0")
		}

		// Refunding the request that triggered soft-limit on Reserve resets soft_limit_alerted so next real crossing alerts.
		dFail, err := enf.Reserve(context.Background(), "key-reset", 100, 85)
		if err != nil || !dFail.SoftLimitTriggered {
			t.Fatalf("Reserve fail-soft: %+v err=%v", dFail, err)
		}
		if _, err := enf.Refund(context.Background(), "key-reset", dFail); err != nil {
			t.Fatalf("Refund fail-soft: %v", err)
		}
		if got := mr.HGet("budget:key-reset:2026-12", "soft_limit_alerted"); got != "0" {
			t.Errorf("soft_limit_alerted after refund = %q, want 0", got)
		}
	})
}

func TestBUD16ReconcileErrorsJoined(t *testing.T) {
	t.Run("BUD-16 joins Redis and PostgreSQL errors and still preserves SoftLimitTriggered", func(t *testing.T) {
		mr := miniredis.RunT(t)
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		usage := newMemoryUsageStore()
		enf, _ := newTestEnforcer(t, mr, usage, func() time.Time { return now })

		dec, err := enf.Reserve(context.Background(), "key-dual", 100, 80)
		if err != nil || !dec.SoftLimitTriggered {
			t.Fatalf("Reserve: %+v err=%v", dec, err)
		}
		mr.Close()
		pgErr := errors.New("postgres write failed")
		usage.addErr = pgErr

		res, recErr := enf.Reconcile(context.Background(), "key-dual", dec, 85)
		if recErr == nil || !errors.Is(recErr, pgErr) {
			t.Fatalf("expected joined error containing pgErr, got %v", recErr)
		}
		if !res.SoftLimitTriggered {
			t.Errorf("expected SoftLimitTriggered preserved even on Redis+PG error")
		}
		if usage.addCalls.Load() != 1 {
			t.Errorf("AddUsage calls = %d, want 1 (attempted even when Redis failed)", usage.addCalls.Load())
		}
	})
}
