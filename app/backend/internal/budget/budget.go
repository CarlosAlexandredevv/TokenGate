package budget

import (
	"context"
	"time"
)

const (
	// MaxBudgetMicroUSD caps monthly budgets at $9M so Redis Lua 5.1 IEEE-754 integers stay exact.
	MaxBudgetMicroUSD = int64(9_000_000_000_000)
	// MaxPriceMicroUSDPer1M caps per-1M-token prices at $1,000/1M.
	MaxPriceMicroUSDPer1M = int64(1_000_000_000)
	// DefaultKeyTTL keeps monthly hashes alive past month end for in-flight reconciliation.
	DefaultKeyTTL = 35 * 24 * time.Hour
	// DefaultPricingCacheTTL controls how long active model_pricing rows stay cached.
	DefaultPricingCacheTTL = 60 * time.Second
	// DefaultPricingErrorBackoff prevents hot-path stalls when PostgreSQL is degraded.
	DefaultPricingErrorBackoff = 15 * time.Second

	tokensPerMillion = int64(1_000_000)
)

// Defaults carries global fallback budget configuration.
type Defaults struct {
	MonthlyBudgetMicroUSD int64
}

// Price stores input and output model pricing in integer microdollars per 1M tokens.
type Price struct {
	InputMicroUSDPer1M  int64
	OutputMicroUSDPer1M int64
}

// UsageRecord represents persisted monthly spend and soft-limit state for a key.
type UsageRecord struct {
	SpentMicroUSD      int64
	SoftLimitAlertedAt *time.Time
}

// Decision describes the outcome of a pre-flight budget reservation.
type Decision struct {
	Allowed            bool
	BillingMonth       string
	Epoch              string
	LimitMicroUSD      int64
	SpentMicroUSD      int64
	ReservedMicroUSD   int64
	SoftLimitTriggered bool
}

// ReconcileResult describes the outcome of post-response reconciliation.
type ReconcileResult struct {
	OK                 bool
	SpentMicroUSD      int64
	SoftLimitTriggered bool
}

// Enforcer enforces per-API-key monthly microdollar budgets and resolves active prices.
type Enforcer interface {
	PriceFor(ctx context.Context, model string) Price
	Reserve(ctx context.Context, keyID string, budgetMicroUSD, estimatedMicroUSD int64) (Decision, error)
	Reconcile(ctx context.Context, keyID string, dec Decision, actualMicroUSD int64) (ReconcileResult, error)
	Refund(ctx context.Context, keyID string, dec Decision) (bool, error)
}

// UsageStore persists monthly budget usage and soft-limit alert timestamps.
type UsageStore interface {
	GetUsage(ctx context.Context, keyID, billingMonth string) (UsageRecord, error)
	AddUsage(ctx context.Context, keyID, billingMonth string, spentDeltaMicroUSD int64, softAlertedAt *time.Time) error
}

// PricingStore loads active versioned per-model pricing rows.
type PricingStore interface {
	ListActivePrices(ctx context.Context, at time.Time) (map[string]Price, error)
}

// EffectiveBudget resolves a key's active monthly budget in microdollars.
// Returning 0 means unlimited (budget enforcement bypassed).
func EffectiveBudget(keyBudget *int64, defaultBudget int64) int64 {
	if keyBudget != nil {
		if *keyBudget <= 0 {
			return 0
		}
		return *keyBudget
	}
	if defaultBudget <= 0 {
		return 0
	}
	return defaultBudget
}

// CalculateCostMicroUSD computes integer ceiling cost separately for prompt and completion tokens.
// Negative inputs are clamped to 0 so malformed upstream usage can never credit a budget.
func CalculateCostMicroUSD(promptTokens, completionTokens int, p Price) int64 {
	return ceilCost(promptTokens, p.InputMicroUSDPer1M) + ceilCost(completionTokens, p.OutputMicroUSDPer1M)
}

func ceilCost(tokens int, pricePer1M int64) int64 {
	if tokens <= 0 || pricePer1M <= 0 {
		return 0
	}
	n := int64(tokens)
	q := n / tokensPerMillion
	r := n % tokensPerMillion
	return q*pricePer1M + (r*pricePer1M+tokensPerMillion-1)/tokensPerMillion
}
