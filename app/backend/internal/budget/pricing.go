package budget

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// PricingConfig configures a PricingCache.
type PricingConfig struct {
	TTL          time.Duration
	ErrorBackoff time.Duration
	Fallback     Price
	Clock        func() time.Time
}

// PricingCache caches active model_pricing rows in memory with bounded failure backoff.
type PricingCache struct {
	store PricingStore
	cfg   PricingConfig

	mu          sync.RWMutex
	prices      map[string]Price
	nextRefresh time.Time
}

// NewPricingCache creates a PricingCache with safe default TTL (60s) and error backoff (15s).
func NewPricingCache(store PricingStore, cfg PricingConfig) *PricingCache {
	if cfg.TTL <= 0 {
		cfg.TTL = DefaultPricingCacheTTL
	}
	if cfg.ErrorBackoff <= 0 {
		cfg.ErrorBackoff = DefaultPricingErrorBackoff
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	return &PricingCache{
		store: store,
		cfg:   cfg,
	}
}

// PriceFor returns the active Price for model, refreshing the cache when stale.
// If the backing store fails, it logs one warning per failed refresh, backs off,
// and falls back to the last loaded map (or cfg.Fallback if never loaded).
func (c *PricingCache) PriceFor(ctx context.Context, model string) Price {
	key := strings.TrimSpace(model)
	now := c.cfg.Clock().UTC()

	c.mu.RLock()
	if !now.Before(c.nextRefresh) || c.nextRefresh.IsZero() {
		c.mu.RUnlock()
		c.refresh(ctx, now)
		c.mu.RLock()
	}
	p, ok := c.prices[key]
	c.mu.RUnlock()

	if ok {
		return p
	}
	return c.cfg.Fallback
}

func (c *PricingCache) refresh(ctx context.Context, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.nextRefresh.IsZero() && now.Before(c.nextRefresh) {
		return
	}
	if c.store == nil {
		c.nextRefresh = now.Add(c.cfg.ErrorBackoff)
		return
	}

	loaded, err := c.store.ListActivePrices(ctx, now)
	if err != nil {
		slog.Default().Warn("failed to refresh model pricing; using cached/fallback prices",
			"backoff", c.cfg.ErrorBackoff.String(),
			"error", err,
		)
		c.nextRefresh = now.Add(c.cfg.ErrorBackoff)
		return
	}

	c.prices = loaded
	c.nextRefresh = now.Add(c.cfg.TTL)
}
