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

func TestBUD14RehydrationAndFailClosed(t *testing.T) {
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
