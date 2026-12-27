package budget

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// ErrInvalidInput is returned without calling Redis when required enforcer inputs are invalid.
var ErrInvalidInput = errors.New("invalid budget input")

// ErrCacheMissAfterHydrate is returned if the Redis hash vanishes immediately after hydration.
var ErrCacheMissAfterHydrate = errors.New("budget redis hash missing after hydration")

// Config configures a RedisEnforcer.
type Config struct {
	KeyTTL time.Duration
	// Clock is optional. When nil, Lua scripts read Redis server TIME so multiple
	// gateway instances share a single UTC clock.
	Clock func() time.Time
}

const luaBillingMonthUTC = `
local function billingMonthUTC(sec)
  local z = math.floor(sec / 86400) + 719468
  local era = math.floor(z / 146097)
  local doe = z - era * 146097
  local yoe = math.floor((doe - math.floor(doe / 1460) + math.floor(doe / 36524) - math.floor(doe / 146096)) / 365)
  local y = yoe + era * 400
  local doy = doe - (365 * yoe + math.floor(yoe / 4) - math.floor(yoe / 100))
  local mp = math.floor((5 * doy + 2) / 153)
  local m = mp + (mp < 10 and 3 or -9)
  if m <= 2 then
    y = y + 1
  end
  return string.format("%04d-%02d", y, m)
end
`

var reserveScript = redis.NewScript(luaBillingMonthUTC + `
local prefix = KEYS[1]
local nowSec = tonumber(ARGV[1])
if nowSec == 0 then
  local t = redis.call("TIME")
  nowSec = tonumber(t[1])
end
local budget = tonumber(ARGV[2])
local est = tonumber(ARGV[3])
local ttlSec = tonumber(ARGV[4])

local month = billingMonthUTC(nowSec)
local key = prefix .. ":" .. month

if redis.call("EXISTS", key) == 0 then
  return {-1, month, 0, 0, ""}
end

local epoch = redis.call("HGET", key, "epoch") or ""
local spent = tonumber(redis.call("HGET", key, "spent_micro_usd")) or 0
local alerted = tonumber(redis.call("HGET", key, "soft_limit_alerted")) or 0

if spent + est > budget then
  return {0, month, spent, 0, epoch}
end

local newSpent = spent + est
local softTriggered = 0
if newSpent * 5 >= budget * 4 and alerted == 0 then
  redis.call("HSET", key, "soft_limit_alerted", "1")
  softTriggered = 1
end
redis.call("HSET", key, "spent_micro_usd", tostring(newSpent))
redis.call("EXPIRE", key, ttlSec)
return {1, month, newSpent, softTriggered, epoch}
`)

var acquireLockScript = redis.NewScript(`
local lockKey = KEYS[1]
local token = ARGV[1]
local ttlMs = tonumber(ARGV[2])
if redis.call("SET", lockKey, token, "NX", "PX", ttlMs) then
  return 1
end
return 0
`)

var releaseLockScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

var hydrateScript = redis.NewScript(`
local key = KEYS[1]
local lockKey = KEYS[2]
local token = ARGV[1]
local spent = ARGV[2]
local alerted = ARGV[3]
local ttlSec = tonumber(ARGV[4])

if redis.call("GET", lockKey) ~= token then
  return 0
end

redis.call("HSETNX", key, "epoch", token)
redis.call("HSETNX", key, "spent_micro_usd", spent)
redis.call("HSETNX", key, "soft_limit_alerted", alerted)
if redis.call("TTL", key) < 0 then
  redis.call("EXPIRE", key, ttlSec)
end
redis.call("DEL", lockKey)
return 1
`)

var reconcileScript = redis.NewScript(`
local key = KEYS[1]
local delta = tonumber(ARGV[1])
local actual = tonumber(ARGV[2])
local budget = tonumber(ARGV[3])
local epoch = ARGV[4]
local isRefund = tonumber(ARGV[5])
local resetSoftIfRefunded = tonumber(ARGV[6])

if redis.call("EXISTS", key) == 0 then
  return {0, 0, 0}
end

local curEpoch = redis.call("HGET", key, "epoch") or ""
local spent = tonumber(redis.call("HGET", key, "spent_micro_usd")) or 0
local alerted = tonumber(redis.call("HGET", key, "soft_limit_alerted")) or 0

local newSpent = spent
if curEpoch ~= epoch then
  if isRefund == 1 then
    return {0, spent, 0}
  end
  newSpent = spent + actual
else
  newSpent = spent + delta
end
if newSpent < 0 then
  newSpent = 0
end

local softTriggered = 0
if isRefund == 1 then
  if resetSoftIfRefunded == 1 then
    redis.call("HSET", key, "soft_limit_alerted", "0")
  end
else
  if budget > 0 and newSpent * 5 >= budget * 4 and alerted == 0 then
    redis.call("HSET", key, "soft_limit_alerted", "1")
    softTriggered = 1
  end
end

redis.call("HSET", key, "spent_micro_usd", tostring(newSpent))
return {1, newSpent, softTriggered}
`)

// RedisEnforcer enforces monthly budgets atomically in Redis backed by PostgreSQL rehydration.
// Methods return errors without logging so the HTTP handler owns single structured error logging.
type RedisEnforcer struct {
	client redis.Scripter
	usage  UsageStore
	prices *PricingCache
	cfg    Config
}

// NewRedisEnforcer validates dependencies and returns a RedisEnforcer.
func NewRedisEnforcer(client redis.Scripter, usage UsageStore, prices *PricingCache, cfg Config) (*RedisEnforcer, error) {
	if client == nil {
		return nil, errors.New("redis client must not be nil")
	}
	if usage == nil {
		return nil, errors.New("usage store must not be nil")
	}
	if prices == nil {
		return nil, errors.New("pricing cache must not be nil")
	}
	if cfg.KeyTTL < 0 {
		return nil, errors.New("budget key TTL must not be negative")
	}
	if cfg.KeyTTL == 0 {
		cfg.KeyTTL = DefaultKeyTTL
	}
	return &RedisEnforcer{
		client: client,
		usage:  usage,
		prices: prices,
		cfg:    cfg,
	}, nil
}

// PriceFor delegates active model price lookup to the configured PricingCache.
func (r *RedisEnforcer) PriceFor(ctx context.Context, model string) Price {
	return r.prices.PriceFor(ctx, model)
}

// Reserve atomically checks and reserves estimatedMicroUSD against budgetMicroUSD.
// On cache miss it loads persisted monthly usage from PostgreSQL, hydrates Redis via HSETNX,
// and retries once. Any Redis or PostgreSQL error is returned so callers fail closed.
func (r *RedisEnforcer) Reserve(ctx context.Context, keyID string, budgetMicroUSD, estimatedMicroUSD int64) (Decision, error) {
	if keyID == "" || budgetMicroUSD <= 0 || estimatedMicroUSD < 0 {
		return Decision{}, ErrInvalidInput
	}

	prefix := "budget:" + keyID
	nowSec := r.nowSecArg()
	ttlSec := int64(r.cfg.KeyTTL / time.Second)
	if ttlSec < 1 {
		ttlSec = 1
	}

	const (
		hydrateLockTTLMs   = 3000
		maxHydrateAttempts = 5
		hydrateRetryWait   = 20 * time.Millisecond
	)

	var (
		status        int64
		month         string
		spent         int64
		softTriggered bool
		epoch         string
		err           error
	)

	for attempt := 0; attempt < maxHydrateAttempts; attempt++ {
		status, month, spent, softTriggered, epoch, err = r.evalReserve(ctx, prefix, nowSec, budgetMicroUSD, estimatedMicroUSD, ttlSec)
		if err != nil {
			return Decision{}, err
		}
		if status != -1 {
			break
		}

		lockKey := "budget_lock:" + keyID + ":" + month
		token, err := generateEpoch()
		if err != nil {
			return Decision{}, err
		}
		acquired, err := acquireLockScript.Run(ctx, r.client, []string{lockKey}, token, hydrateLockTTLMs).Int64()
		if err != nil {
			return Decision{}, err
		}
		if acquired != 1 {
			select {
			case <-ctx.Done():
				return Decision{}, ctx.Err()
			case <-time.After(hydrateRetryWait):
			}
			continue
		}

		rec, err := r.usage.GetUsage(ctx, keyID, month)
		if err != nil {
			r.releaseLock(ctx, lockKey, token)
			return Decision{}, err
		}
		alerted := "0"
		if rec.SoftLimitAlertedAt != nil {
			alerted = "1"
		}
		key := prefix + ":" + month
		hydrated, err := hydrateScript.Run(ctx, r.client, []string{key, lockKey}, token, rec.SpentMicroUSD, alerted, ttlSec).Int64()
		if err != nil {
			r.releaseLock(ctx, lockKey, token)
			return Decision{}, err
		}
		if hydrated != 1 {
			// Fencing lock vanished (eviction/flush/expiry) while reading PostgreSQL; retry with fresh read.
			continue
		}

		status, month, spent, softTriggered, epoch, err = r.evalReserve(ctx, prefix, nowSec, budgetMicroUSD, estimatedMicroUSD, ttlSec)
		if err != nil {
			return Decision{}, err
		}
		if status != -1 {
			break
		}
	}
	if status == -1 {
		return Decision{}, ErrCacheMissAfterHydrate
	}

	allowed := status == 1
	reserved := int64(0)
	if allowed {
		reserved = estimatedMicroUSD
	}
	return Decision{
		Allowed:            allowed,
		BillingMonth:       month,
		Epoch:              epoch,
		LimitMicroUSD:      budgetMicroUSD,
		SpentMicroUSD:      spent,
		ReservedMicroUSD:   reserved,
		SoftLimitTriggered: softTriggered,
	}, nil
}

// Reconcile adjusts Redis spend by actualMicroUSD - dec.ReservedMicroUSD (or adds actualMicroUSD
// directly on epoch mismatch) and persists confirmed spend and soft-limit state to PostgreSQL.
func (r *RedisEnforcer) Reconcile(ctx context.Context, keyID string, dec Decision, actualMicroUSD int64) (ReconcileResult, error) {
	if keyID == "" || dec.BillingMonth == "" || actualMicroUSD < 0 {
		return ReconcileResult{}, ErrInvalidInput
	}

	key := "budget:" + keyID + ":" + dec.BillingMonth
	delta := actualMicroUSD - dec.ReservedMicroUSD

	var (
		ok            bool
		newSpent      int64
		scriptSoft    bool
		redisErr      error
		pgErr         error
		softTriggered = dec.SoftLimitTriggered
	)

	res, err := reconcileScript.Run(ctx, r.client, []string{key},
		delta,
		actualMicroUSD,
		dec.LimitMicroUSD,
		dec.Epoch,
		0,
		0,
	).Slice()
	if err != nil {
		redisErr = err
	} else if len(res) != 3 {
		redisErr = fmt.Errorf("unexpected reconcile script result length %d", len(res))
	} else {
		ok = asInt64(res[0]) == 1
		newSpent = asInt64(res[1])
		scriptSoft = asInt64(res[2]) == 1
		softTriggered = softTriggered || scriptSoft
	}

	if actualMicroUSD > 0 || softTriggered {
		var alertedAt *time.Time
		if softTriggered {
			now := r.nowUTC()
			alertedAt = &now
		}
		pgErr = r.usage.AddUsage(ctx, keyID, dec.BillingMonth, actualMicroUSD, alertedAt)
	}

	return ReconcileResult{
		OK:                 ok,
		SpentMicroUSD:      newSpent,
		SoftLimitTriggered: softTriggered,
	}, errors.Join(redisErr, pgErr)
}

// Refund releases dec.ReservedMicroUSD from Redis when the hash epoch matches.
// It never writes to PostgreSQL budget_usage.
func (r *RedisEnforcer) Refund(ctx context.Context, keyID string, dec Decision) (bool, error) {
	if keyID == "" || dec.BillingMonth == "" || dec.ReservedMicroUSD < 0 {
		return false, ErrInvalidInput
	}
	if dec.ReservedMicroUSD == 0 && !dec.SoftLimitTriggered {
		return true, nil
	}

	resetSoft := 0
	if dec.SoftLimitTriggered {
		resetSoft = 1
	}

	key := "budget:" + keyID + ":" + dec.BillingMonth
	res, err := reconcileScript.Run(ctx, r.client, []string{key},
		-dec.ReservedMicroUSD,
		0,
		0,
		dec.Epoch,
		1,
		resetSoft,
	).Slice()
	if err != nil {
		return false, err
	}
	if len(res) != 3 {
		return false, fmt.Errorf("unexpected refund script result length %d", len(res))
	}
	return asInt64(res[0]) == 1, nil
}

func (r *RedisEnforcer) evalReserve(ctx context.Context, prefix string, nowSec, budget, est, ttlSec int64) (status int64, month string, spent int64, softTriggered bool, epoch string, err error) {
	res, err := reserveScript.Run(ctx, r.client, []string{prefix}, nowSec, budget, est, ttlSec).Slice()
	if err != nil {
		return 0, "", 0, false, "", err
	}
	if len(res) != 5 {
		return 0, "", 0, false, "", fmt.Errorf("unexpected reserve script result length %d", len(res))
	}
	return asInt64(res[0]), asString(res[1]), asInt64(res[2]), asInt64(res[3]) == 1, asString(res[4]), nil
}

func (r *RedisEnforcer) releaseLock(reqCtx context.Context, lockKey, token string) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), 500*time.Millisecond)
	defer cancel()
	_ = releaseLockScript.Run(rctx, r.client, []string{lockKey}, token).Err()
}

func (r *RedisEnforcer) nowSecArg() int64 {
	if r.cfg.Clock == nil {
		return 0
	}
	return r.cfg.Clock().Unix()
}

func (r *RedisEnforcer) nowUTC() time.Time {
	if r.cfg.Clock == nil {
		return time.Now().UTC()
	}
	return r.cfg.Clock().UTC()
}

func generateEpoch() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate budget epoch: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

func asInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	default:
		return 0
	}
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}
