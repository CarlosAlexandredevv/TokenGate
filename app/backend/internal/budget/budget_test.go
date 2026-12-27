package budget

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type fakePricingStore struct {
	calls atomic.Int32
	data  map[string]Price
	err   error
}

func (f *fakePricingStore) ListActivePrices(_ context.Context, _ time.Time) (map[string]Price, error) {
	f.calls.Add(1)
	if f.err != nil {
		return nil, f.err
	}
	out := make(map[string]Price, len(f.data))
	for k, v := range f.data {
		out[k] = v
	}
	return out, nil
}

func TestBUD05EffectiveBudget(t *testing.T) {
	pos := int64(5_000_000)
	zero := int64(0)
	neg := int64(-100)

	cases := []struct {
		name string
		key  *int64
		def  int64
		want int64
	}{
		{name: "key override wins over default", key: &pos, def: 1_000_000, want: 5_000_000},
		{name: "nil key falls back to default", key: nil, def: 1_000_000, want: 1_000_000},
		{name: "nil key with zero default is unlimited", key: nil, def: 0, want: 0},
		{name: "zero key disables enforcement", key: &zero, def: 1_000_000, want: 0},
		{name: "negative key disables enforcement", key: &neg, def: 1_000_000, want: 0},
		{name: "negative default is unlimited", key: nil, def: -5, want: 0},
	}

	for _, tc := range cases {
		t.Run("BUD-05 "+tc.name, func(t *testing.T) {
			if got := EffectiveBudget(tc.key, tc.def); got != tc.want {
				t.Errorf("EffectiveBudget() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestBUD06PricingMathAndCache(t *testing.T) {
	t.Run("BUD-06 ceiling integer math per direction with zero float drift", func(t *testing.T) {
		p := Price{InputMicroUSDPer1M: 150_000, OutputMicroUSDPer1M: 600_000}
		if got := CalculateCostMicroUSD(1, 0, p); got != 1 {
			t.Errorf("1 prompt token cost = %d, want 1", got)
		}
		if got := CalculateCostMicroUSD(0, 1, p); got != 1 {
			t.Errorf("1 completion token cost = %d, want 1", got)
		}
		if got := CalculateCostMicroUSD(1, 1, p); got != 2 {
			t.Errorf("1+1 token cost = %d, want 2", got)
		}
		if got := CalculateCostMicroUSD(1_000_000, 1_000_000, p); got != 750_000 {
			t.Errorf("1M+1M token cost = %d, want 750000", got)
		}
		if got := CalculateCostMicroUSD(1_000_001, 0, p); got != 150_001 {
			t.Errorf("1_000_001 prompt tokens cost = %d, want 150001", got)
		}
	})

	t.Run("BUD-06 clamps negative tokens and prices to zero", func(t *testing.T) {
		p := Price{InputMicroUSDPer1M: 150_000, OutputMicroUSDPer1M: 600_000}
		if got := CalculateCostMicroUSD(-50_000, 10, p); got != 6 {
			t.Errorf("negative prompt tokens cost = %d, want 6", got)
		}
		if got := CalculateCostMicroUSD(10, -100, p); got != 2 {
			t.Errorf("negative completion tokens cost = %d, want 2", got)
		}
		if got := CalculateCostMicroUSD(100, 100, Price{InputMicroUSDPer1M: -5, OutputMicroUSDPer1M: -10}); got != 0 {
			t.Errorf("negative prices cost = %d, want 0", got)
		}
	})

	t.Run("BUD-06 caches active prices for TTL and falls back for unlisted models", func(t *testing.T) {
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		store := &fakePricingStore{
			data: map[string]Price{
				"gpt-4o-mini": {InputMicroUSDPer1M: 150_000, OutputMicroUSDPer1M: 600_000},
				"mock":        {InputMicroUSDPer1M: 0, OutputMicroUSDPer1M: 0},
			},
		}
		fallback := Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 3_000_000}
		cache := NewPricingCache(store, PricingConfig{
			TTL:          60 * time.Second,
			ErrorBackoff: 15 * time.Second,
			Fallback:     fallback,
			Clock:        func() time.Time { return now },
		})

		got := cache.PriceFor(context.Background(), " gpt-4o-mini ")
		if got != store.data["gpt-4o-mini"] {
			t.Fatalf("got %+v, want %+v", got, store.data["gpt-4o-mini"])
		}
		if mockPrice := cache.PriceFor(context.Background(), "mock"); mockPrice != (Price{}) {
			t.Fatalf("mock price = %+v, want 0/0", mockPrice)
		}
		if unk := cache.PriceFor(context.Background(), "unknown-model"); unk != fallback {
			t.Fatalf("unknown price = %+v, want fallback %+v", unk, fallback)
		}
		if calls := store.calls.Load(); calls != 1 {
			t.Fatalf("store calls within TTL = %d, want 1", calls)
		}

		// After TTL expires, refresh reloads updated prices.
		now = now.Add(60 * time.Second)
		store.data["gpt-4o-mini"] = Price{InputMicroUSDPer1M: 200_000, OutputMicroUSDPer1M: 800_000}
		if got := cache.PriceFor(context.Background(), "gpt-4o-mini"); got.InputMicroUSDPer1M != 200_000 {
			t.Fatalf("after TTL got %+v, want input=200000", got)
		}
		if calls := store.calls.Load(); calls != 2 {
			t.Fatalf("store calls after TTL = %d, want 2", calls)
		}
	})

	t.Run("BUD-06 backs off on store errors and retains last loaded prices", func(t *testing.T) {
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		store := &fakePricingStore{
			data: map[string]Price{
				"gpt-4o": {InputMicroUSDPer1M: 2_500_000, OutputMicroUSDPer1M: 10_000_000},
			},
		}
		fallback := Price{InputMicroUSDPer1M: 1_000_000, OutputMicroUSDPer1M: 3_000_000}
		cache := NewPricingCache(store, PricingConfig{
			TTL:          60 * time.Second,
			ErrorBackoff: 15 * time.Second,
			Fallback:     fallback,
			Clock:        func() time.Time { return now },
		})

		_ = cache.PriceFor(context.Background(), "gpt-4o")
		store.err = errors.New("db down")
		now = now.Add(61 * time.Second)

		if got := cache.PriceFor(context.Background(), "gpt-4o"); got.InputMicroUSDPer1M != 2_500_000 {
			t.Fatalf("expected retained price on refresh error, got %+v", got)
		}
		// Inside backoff window: must not hammer the DB.
		now = now.Add(10 * time.Second)
		_ = cache.PriceFor(context.Background(), "gpt-4o")
		if calls := store.calls.Load(); calls != 2 {
			t.Fatalf("store calls during backoff = %d, want 2", calls)
		}

		// After backoff expires: retries refresh.
		now = now.Add(6 * time.Second)
		_ = cache.PriceFor(context.Background(), "gpt-4o")
		if calls := store.calls.Load(); calls != 3 {
			t.Fatalf("store calls after backoff = %d, want 3", calls)
		}
	})
}
