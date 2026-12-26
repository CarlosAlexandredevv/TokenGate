package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/redis/go-redis/v9"
)

const (
	// DefaultKeyTTL keeps fixed 1-minute windows alive long enough for post-response reconciliation.
	DefaultKeyTTL = 120 * time.Second
)

// ErrInvalidInput is returned without calling Redis when required limiter inputs are invalid.
var ErrInvalidInput = errors.New("invalid rate limit input")

// Config configures a RedisLimiter.
type Config struct {
	KeyTTL time.Duration
	// Clock is optional. When nil, Lua scripts read Redis server TIME so multiple
	// gateway instances share a single clock.
	Clock func() time.Time
}

// Decision describes the result of a pre-flight RPM/TPM rate-limit check.
type Decision struct {
	Allowed        bool
	FailOpen       bool
	LimitedBy      string
	WindowID       int64
	ReservedTokens int
	LimitRPM       int
	RemainingRPM   int
	LimitTPM       int
	RemainingTPM   int
	ResetSeconds   int
}

// Limiter enforces per-key RPM and TPM quotas.
type Limiter interface {
	Allow(ctx context.Context, keyID string, limits Limits, estimatedTokens int) (Decision, error)
	Reconcile(ctx context.Context, keyID string, windowID int64, deltaTokens int, limitTPM int) (remainingTPM int, ok bool, err error)
}

var allowScript = redis.NewScript(`
local prefix = KEYS[1]
local nowMs = tonumber(ARGV[1])
if nowMs == 0 then
  local t = redis.call("TIME")
  nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
end
local rpmLimit = tonumber(ARGV[2])
local tpmLimit = tonumber(ARGV[3])
local estimated = tonumber(ARGV[4])
local keyTTLMs = tonumber(ARGV[5])

local windowID = math.floor(nowMs / 60000)
local nextWindowMs = (windowID + 1) * 60000
local resetSec = math.ceil((nextWindowMs - nowMs) / 1000)
if resetSec < 1 then
  resetSec = 1
end

local key = prefix .. ":" .. tostring(windowID)
local curRPM = tonumber(redis.call("HGET", key, "rpm")) or 0
local curTPM = tonumber(redis.call("HGET", key, "tpm")) or 0

if curRPM + 1 > rpmLimit then
  return {0, "rpm", windowID, math.max(0, rpmLimit - curRPM), math.max(0, tpmLimit - curTPM), resetSec}
end
if curTPM + estimated > tpmLimit then
  return {0, "tpm", windowID, math.max(0, rpmLimit - curRPM), math.max(0, tpmLimit - curTPM), resetSec}
end

local newRPM = curRPM + 1
local newTPM = curTPM + estimated
redis.call("HSET", key, "rpm", tostring(newRPM), "tpm", tostring(newTPM))
redis.call("PEXPIRE", key, keyTTLMs)
return {1, "", windowID, math.max(0, rpmLimit - newRPM), math.max(0, tpmLimit - newTPM), resetSec}
`)

var reconcileScript = redis.NewScript(`
local key = KEYS[1]
local delta = tonumber(ARGV[1])
local tpmLimit = tonumber(ARGV[2])

if redis.call("EXISTS", key) == 0 then
  return {0, 0}
end

local curTPM = tonumber(redis.call("HGET", key, "tpm")) or 0
local newTPM = curTPM + delta
if newTPM < 0 then
  newTPM = 0
end
redis.call("HSET", key, "tpm", tostring(newTPM))
return {1, math.max(0, tpmLimit - newTPM)}
`)

// RedisLimiter stores per-key fixed 1-minute counters in Redis under rl:{key_id}:{window_id}.
type RedisLimiter struct {
	client redis.Scripter
	cfg    Config
}

// NewRedisLimiter validates configuration and returns a RedisLimiter.
func NewRedisLimiter(client redis.Scripter, cfg Config) (*RedisLimiter, error) {
	if client == nil {
		return nil, errors.New("redis client must not be nil")
	}
	if cfg.KeyTTL < 0 {
		return nil, errors.New("rate limit key TTL must not be negative")
	}
	if cfg.KeyTTL == 0 {
		cfg.KeyTTL = DefaultKeyTTL
	}
	return &RedisLimiter{client: client, cfg: cfg}, nil
}

// Allow atomically checks and reserves 1 RPM and estimatedTokens TPM for keyID.
// On Redis or script errors it fails open (Allowed=true, FailOpen=true) and returns err
// without logging so the HTTP handler owns single structured error logging.
func (r *RedisLimiter) Allow(ctx context.Context, keyID string, limits Limits, estimatedTokens int) (Decision, error) {
	if keyID == "" || limits.RPM <= 0 || limits.TPM <= 0 || estimatedTokens < 0 {
		return Decision{}, ErrInvalidInput
	}

	prefix := "rl:" + keyID
	res, err := allowScript.Run(ctx, r.client, []string{prefix},
		r.nowMsArg(),
		limits.RPM,
		limits.TPM,
		estimatedTokens,
		r.cfg.KeyTTL.Milliseconds(),
	).Slice()
	if err != nil {
		return Decision{Allowed: true, FailOpen: true}, err
	}
	if len(res) != 6 {
		return Decision{Allowed: true, FailOpen: true}, fmt.Errorf("unexpected allow script result length %d", len(res))
	}

	allowed := asInt64(res[0]) == 1
	reserved := 0
	if allowed {
		reserved = estimatedTokens
	}
	return Decision{
		Allowed:        allowed,
		LimitedBy:      asString(res[1]),
		WindowID:       asInt64(res[2]),
		ReservedTokens: reserved,
		LimitRPM:       limits.RPM,
		RemainingRPM:   int(asInt64(res[3])),
		LimitTPM:       limits.TPM,
		RemainingTPM:   int(asInt64(res[4])),
		ResetSeconds:   int(asInt64(res[5])),
	}, nil
}

// Reconcile adjusts a reservation window's TPM counter by deltaTokens (clamped at >= 0).
// If the window key no longer exists it is a no-op returning ok=false.
// It returns Redis errors without logging so the HTTP handler owns single structured error logging.
func (r *RedisLimiter) Reconcile(ctx context.Context, keyID string, windowID int64, deltaTokens int, limitTPM int) (int, bool, error) {
	if keyID == "" || limitTPM <= 0 {
		return 0, false, ErrInvalidInput
	}
	key := fmt.Sprintf("rl:%s:%d", keyID, windowID)
	res, err := reconcileScript.Run(ctx, r.client, []string{key}, deltaTokens, limitTPM).Slice()
	if err != nil {
		return 0, false, err
	}
	if len(res) != 2 {
		return 0, false, fmt.Errorf("unexpected reconcile script result length %d", len(res))
	}
	if asInt64(res[0]) == 0 {
		return 0, false, nil
	}
	return int(asInt64(res[1])), true, nil
}

// EstimatePromptTokens deterministically estimates prompt tokens using
// sum(ceil(len(msg.Role + msg.Content) / 4) + 4), with a minimum of 1.
func EstimatePromptTokens(messages []provider.Message) int {
	total := 0
	for _, msg := range messages {
		n := len(msg.Role) + len(msg.Content)
		total += (n+3)/4 + 4
	}
	if total < 1 {
		return 1
	}
	return total
}

func (r *RedisLimiter) nowMsArg() int64 {
	if r.cfg.Clock == nil {
		return 0
	}
	return r.cfg.Clock().UnixMilli()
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
