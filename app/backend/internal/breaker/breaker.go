package breaker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/redis/go-redis/v9"
)

const (
	DefaultFailureThreshold  = 5
	DefaultCooldown          = 30 * time.Second
	DefaultHalfOpenMaxProbes = 1
	DefaultProbeLease        = 20 * time.Second
	minKeyTTL                = 60 * time.Second
)

// State represents the current state of a provider's circuit breaker.
type State string

const (
	StateClosed   State = "closed"
	StateOpen     State = "open"
	StateHalfOpen State = "half-open"
)

// Config configures a Redis-backed circuit breaker.
type Config struct {
	FailureThreshold  int
	Cooldown          time.Duration
	HalfOpenMaxProbes int
	ProbeLease        time.Duration
	KeyTTL            time.Duration
	// Clock is optional. When nil, Lua scripts read Redis server TIME so multiple
	// gateway instances share a single clock and avoid skew.
	Clock func() time.Time
	// Observability is optional. When nil, metrics are no-op.
	Observability *observability.Provider
}

// Validate checks circuit breaker bounds.
func (c Config) Validate() error {
	if c.FailureThreshold <= 0 {
		return errors.New("circuit breaker failure threshold must be positive")
	}
	if c.Cooldown <= 0 {
		return errors.New("circuit breaker cooldown must be positive")
	}
	if c.HalfOpenMaxProbes != 1 {
		return errors.New("circuit breaker half-open max probes must equal 1")
	}
	if c.ProbeLease <= 0 {
		return errors.New("circuit breaker probe lease must be positive")
	}
	if c.KeyTTL > 0 && (c.KeyTTL < c.Cooldown || c.KeyTTL < c.ProbeLease) {
		return errors.New("circuit breaker key TTL must be at least cooldown and probe lease")
	}
	return nil
}

func (c Config) effectiveKeyTTL() time.Duration {
	if c.KeyTTL > 0 {
		return c.KeyTTL
	}
	return max(c.Cooldown*2, c.ProbeLease*2, minKeyTTL)
}

// Permit describes the admission decision returned by Allow.
type Permit struct {
	Allowed  bool
	State    State
	Token    string
	IsProbe  bool
	FailOpen bool
}

// Breaker coordinates admission and outcome tracking for upstream providers.
type Breaker interface {
	Allow(ctx context.Context, provider string) (Permit, error)
	RecordSuccess(ctx context.Context, provider string, token string) error
	RecordFailure(ctx context.Context, provider string, token string) error
	ReleaseProbe(ctx context.Context, provider string, token string) error
}

const luaNowMs = `
local nowMs = tonumber(ARGV[1])
if nowMs == 0 then
  local t = redis.call("TIME")
  nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
end
`

var allowScript = redis.NewScript(`
local key = KEYS[1]
` + luaNowMs + `
local probeToken = ARGV[2]
local probeLeaseMs = tonumber(ARGV[3])
local keyTTLMs = tonumber(ARGV[4])

local state = redis.call("HGET", key, "state")
if not state or state == "closed" then
  return {1, "closed", "", ""}
end

if state == "open" then
  local openUntil = tonumber(redis.call("HGET", key, "open_until_ms")) or 0
  if nowMs < openUntil then
    return {0, "open", "", ""}
  end
  redis.call("HSET", key,
    "state", "half-open",
    "probe_token", probeToken,
    "probe_until_ms", tostring(nowMs + probeLeaseMs)
  )
  redis.call("PEXPIRE", key, keyTTLMs)
  return {1, "half-open", probeToken, "open"}
end

if state == "half-open" then
  local activeToken = redis.call("HGET", key, "probe_token") or ""
  local probeUntil = tonumber(redis.call("HGET", key, "probe_until_ms")) or 0
  if activeToken == "" or nowMs >= probeUntil then
    redis.call("HSET", key,
      "probe_token", probeToken,
      "probe_until_ms", tostring(nowMs + probeLeaseMs)
    )
    redis.call("PEXPIRE", key, keyTTLMs)
    return {1, "half-open", probeToken, ""}
  end
  return {0, "half-open", "", ""}
end

return {1, "closed", "", ""}
`)

var recordSuccessScript = redis.NewScript(`
local key = KEYS[1]
local token = ARGV[1]
local keyTTLMs = tonumber(ARGV[2])

local state = redis.call("HGET", key, "state")
if not state or state == "closed" then
  local failures = tonumber(redis.call("HGET", key, "failures")) or 0
  if failures > 0 then
    redis.call("HSET", key, "failures", "0")
    redis.call("PEXPIRE", key, keyTTLMs)
  end
  return {"closed", ""}
end

if state == "half-open" then
  local activeToken = redis.call("HGET", key, "probe_token") or ""
  if token ~= "" and activeToken == token then
    redis.call("HSET", key,
      "state", "closed",
      "failures", "0",
      "open_until_ms", "0",
      "probe_token", "",
      "probe_until_ms", "0"
    )
    redis.call("PEXPIRE", key, keyTTLMs)
    return {"closed", "half-open"}
  end
  return {"half-open", ""}
end

return {state, ""}
`)

var recordFailureScript = redis.NewScript(`
local key = KEYS[1]
` + luaNowMs + `
local threshold = tonumber(ARGV[2])
local cooldownMs = tonumber(ARGV[3])
local token = ARGV[4]
local keyTTLMs = tonumber(ARGV[5])

local state = redis.call("HGET", key, "state")
if state == "half-open" then
  local activeToken = redis.call("HGET", key, "probe_token") or ""
  if token ~= "" and activeToken == token then
    redis.call("HSET", key,
      "state", "open",
      "failures", tostring(threshold),
      "open_until_ms", tostring(nowMs + cooldownMs),
      "probe_token", "",
      "probe_until_ms", "0"
    )
    redis.call("PEXPIRE", key, keyTTLMs)
    return {"open", "half-open"}
  end
  return {"half-open", ""}
end

if state == "open" then
  return {"open", ""}
end

local failures = (tonumber(redis.call("HGET", key, "failures")) or 0) + 1
if failures >= threshold then
  redis.call("HSET", key,
    "state", "open",
    "failures", tostring(failures),
    "open_until_ms", tostring(nowMs + cooldownMs),
    "probe_token", "",
    "probe_until_ms", "0"
  )
  redis.call("PEXPIRE", key, keyTTLMs)
  return {"open", "closed"}
end

redis.call("HSET", key,
  "state", "closed",
  "failures", tostring(failures)
)
redis.call("PEXPIRE", key, keyTTLMs)
return {"closed", ""}
`)

var releaseProbeScript = redis.NewScript(`
local key = KEYS[1]
local token = ARGV[1]
local keyTTLMs = tonumber(ARGV[2])

local state = redis.call("HGET", key, "state")
if state == "half-open" then
  local activeToken = redis.call("HGET", key, "probe_token") or ""
  if token ~= "" and activeToken == token then
    redis.call("HSET", key,
      "probe_token", "",
      "probe_until_ms", "0"
    )
    redis.call("PEXPIRE", key, keyTTLMs)
    return 1
  end
end
return 0
`)

// RedisBreaker stores circuit breaker state in Redis under hash key cb:{provider}.
type RedisBreaker struct {
	client redis.Scripter
	cfg    Config
}

// NewRedisBreaker validates configuration and returns a RedisBreaker.
func NewRedisBreaker(client redis.Scripter, cfg Config) (*RedisBreaker, error) {
	if client == nil {
		return nil, errors.New("redis client must not be nil")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &RedisBreaker{client: client, cfg: cfg}, nil
}

// Allow decides whether a call to provider may proceed. On Redis failure it logs and fails open.
func (r *RedisBreaker) Allow(ctx context.Context, provider string) (Permit, error) {
	key := redisKey(provider)
	token := randomHex16()
	res, err := allowScript.Run(ctx, r.client, []string{key},
		r.nowMsArg(),
		token,
		r.cfg.ProbeLease.Milliseconds(),
		r.cfg.effectiveKeyTTL().Milliseconds(),
	).Slice()
	if err != nil {
		slog.Default().Error("circuit breaker redis error; failing open",
			"provider", provider,
			"op", "allow",
			"error", err,
		)
		return Permit{Allowed: true, FailOpen: true}, err
	}
	if len(res) != 4 {
		err := fmt.Errorf("unexpected allow script result length %d", len(res))
		slog.Default().Error("circuit breaker redis error; failing open",
			"provider", provider,
			"op", "allow",
			"error", err,
		)
		return Permit{Allowed: true, FailOpen: true}, err
	}

	allowed := asInt64(res[0]) == 1
	state := State(asString(res[1]))
	grantedToken := asString(res[2])
	fromState := asString(res[3])
	if fromState != "" {
		logTransition(provider, State(fromState), state)
		r.cfg.Observability.Instruments().RecordCircuitBreakerTransition(ctx, provider, fromState, string(state))
	} else {
		r.cfg.Observability.Instruments().RecordCircuitBreakerState(ctx, provider, string(state))
	}
	return Permit{
		Allowed: allowed,
		State:   state,
		Token:   grantedToken,
		IsProbe: grantedToken != "",
	}, nil
}

// RecordSuccess resets failure count in CLOSED or closes HALF-OPEN for the matching probe token.
func (r *RedisBreaker) RecordSuccess(ctx context.Context, provider, token string) error {
	key := redisKey(provider)
	res, err := recordSuccessScript.Run(ctx, r.client, []string{key},
		token,
		r.cfg.effectiveKeyTTL().Milliseconds(),
	).Slice()
	if err != nil {
		slog.Default().Error("circuit breaker redis error",
			"provider", provider,
			"op", "record_success",
			"error", err,
		)
		return err
	}
	if len(res) == 2 {
		if fromState := asString(res[1]); fromState != "" {
			toState := State(asString(res[0]))
			logTransition(provider, State(fromState), toState)
			r.cfg.Observability.Instruments().RecordCircuitBreakerTransition(ctx, provider, fromState, string(toState))
		}
	}
	return nil
}

// RecordFailure increments consecutive failures in CLOSED or re-opens HALF-OPEN for the matching probe token.
func (r *RedisBreaker) RecordFailure(ctx context.Context, provider, token string) error {
	key := redisKey(provider)
	res, err := recordFailureScript.Run(ctx, r.client, []string{key},
		r.nowMsArg(),
		r.cfg.FailureThreshold,
		r.cfg.Cooldown.Milliseconds(),
		token,
		r.cfg.effectiveKeyTTL().Milliseconds(),
	).Slice()
	if err != nil {
		slog.Default().Error("circuit breaker redis error",
			"provider", provider,
			"op", "record_failure",
			"error", err,
		)
		return err
	}
	if len(res) == 2 {
		if fromState := asString(res[1]); fromState != "" {
			toState := State(asString(res[0]))
			logTransition(provider, State(fromState), toState)
			r.cfg.Observability.Instruments().RecordCircuitBreakerTransition(ctx, provider, fromState, string(toState))
		}
	}
	return nil
}

// ReleaseProbe clears an active HALF-OPEN probe lease without recording a failure.
func (r *RedisBreaker) ReleaseProbe(ctx context.Context, provider, token string) error {
	if token == "" {
		return nil
	}
	key := redisKey(provider)
	if err := releaseProbeScript.Run(ctx, r.client, []string{key},
		token,
		r.cfg.effectiveKeyTTL().Milliseconds(),
	).Err(); err != nil {
		slog.Default().Error("circuit breaker redis error",
			"provider", provider,
			"op", "release_probe",
			"error", err,
		)
		return err
	}
	return nil
}

func (r *RedisBreaker) nowMsArg() int64 {
	if r.cfg.Clock == nil {
		return 0
	}
	return r.cfg.Clock().UnixMilli()
}

func redisKey(provider string) string {
	return "cb:" + provider
}

func logTransition(provider string, from, to State) {
	attrs := []any{
		"provider", provider,
		"from_state", string(from),
		"to_state", string(to),
	}
	if to == StateClosed {
		slog.Default().Info("circuit breaker state changed", attrs...)
		return
	}
	slog.Default().Warn("circuit breaker state changed", attrs...)
}

func randomHex16() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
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
