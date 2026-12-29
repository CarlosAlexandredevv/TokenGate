package breaker

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Snapshot is a read-only view of a provider's circuit breaker state.
type Snapshot struct {
	Provider         string     `json:"provider"`
	State            State      `json:"state"`
	Failures         int        `json:"failures"`
	FailureThreshold int        `json:"failure_threshold"`
	CooldownMs       int64      `json:"cooldown_ms"`
	OpenUntil        *time.Time `json:"open_until,omitempty"`
	ProbeUntil       *time.Time `json:"probe_until,omitempty"`
	Unavailable      bool       `json:"unavailable,omitempty"`
}

// Inspector reads live circuit breaker state without mutating it.
type Inspector interface {
	Inspect(ctx context.Context, provider string) (Snapshot, error)
}

var inspectScript = redis.NewScript(`
local key = KEYS[1]
` + luaNowMs + `

local state = redis.call("HGET", key, "state")
local failures = tonumber(redis.call("HGET", key, "failures")) or 0
local openUntil = tonumber(redis.call("HGET", key, "open_until_ms")) or 0
local probeUntil = tonumber(redis.call("HGET", key, "probe_until_ms")) or 0

if not state or state == "closed" then
  return {"closed", tostring(failures), "0", "0"}
end

if state == "open" then
  if nowMs < openUntil then
    return {"open", tostring(failures), tostring(openUntil), "0"}
  end
  return {"half-open", tostring(failures), tostring(openUntil), "0"}
end

if state == "half-open" then
  return {"half-open", tostring(failures), tostring(openUntil), tostring(probeUntil)}
end

return {"closed", "0", "0", "0"}
`)

// Inspect returns the current effective circuit breaker state for provider from Redis without mutating state.
func (r *RedisBreaker) Inspect(ctx context.Context, provider string) (Snapshot, error) {
	base := Snapshot{
		Provider:         provider,
		State:            StateClosed,
		FailureThreshold: r.cfg.FailureThreshold,
		CooldownMs:       r.cfg.Cooldown.Milliseconds(),
	}
	res, err := inspectScript.Run(ctx, r.client, []string{redisKey(provider)}, r.nowMsArg()).Slice()
	if err != nil {
		base.Unavailable = true
		return base, err
	}
	if len(res) != 4 {
		base.Unavailable = true
		return base, nil
	}

	base.State = State(asString(res[0]))
	if f, err := strconv.Atoi(asString(res[1])); err == nil && f >= 0 {
		base.Failures = f
	}
	if openMs, err := strconv.ParseInt(asString(res[2]), 10, 64); err == nil && openMs > 0 {
		t := time.UnixMilli(openMs).UTC()
		base.OpenUntil = &t
	}
	if probeMs, err := strconv.ParseInt(asString(res[3]), 10, 64); err == nil && probeMs > 0 {
		t := time.UnixMilli(probeMs).UTC()
		base.ProbeUntil = &t
	}
	return base, nil
}

// MemoryBreaker is a thread-safe in-memory Breaker + Inspector used for isolated Sandbox execution.
type MemoryBreaker struct {
	mu      sync.Mutex
	cfg     Config
	entries map[string]*memEntry
}

type memEntry struct {
	state      State
	failures   int
	openUntil  time.Time
	probeToken string
	probeUntil time.Time
}

// NewMemoryBreaker creates an isolated in-memory circuit breaker.
func NewMemoryBreaker(cfg Config) (*MemoryBreaker, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &MemoryBreaker{
		cfg:     cfg,
		entries: make(map[string]*memEntry),
	}, nil
}

func (m *MemoryBreaker) now() time.Time {
	if m.cfg.Clock != nil {
		return m.cfg.Clock().UTC()
	}
	return time.Now().UTC()
}

func (m *MemoryBreaker) entry(provider string) *memEntry {
	e, ok := m.entries[provider]
	if !ok {
		e = &memEntry{state: StateClosed}
		m.entries[provider] = e
	}
	return e
}

// Allow decides whether a call to provider may proceed.
func (m *MemoryBreaker) Allow(_ context.Context, provider string) (Permit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	e := m.entry(provider)
	switch e.state {
	case "", StateClosed:
		e.state = StateClosed
		return Permit{Allowed: true, State: StateClosed}, nil
	case StateOpen:
		if now.Before(e.openUntil) {
			return Permit{Allowed: false, State: StateOpen}, nil
		}
		tok := randomHex16()
		e.state = StateHalfOpen
		e.probeToken = tok
		e.probeUntil = now.Add(m.cfg.ProbeLease)
		return Permit{Allowed: true, State: StateHalfOpen, Token: tok, IsProbe: true}, nil
	case StateHalfOpen:
		if e.probeToken != "" && now.Before(e.probeUntil) {
			return Permit{Allowed: false, State: StateHalfOpen}, nil
		}
		tok := randomHex16()
		e.probeToken = tok
		e.probeUntil = now.Add(m.cfg.ProbeLease)
		return Permit{Allowed: true, State: StateHalfOpen, Token: tok, IsProbe: true}, nil
	default:
		e.state = StateClosed
		return Permit{Allowed: true, State: StateClosed}, nil
	}
}

// RecordSuccess resets failure counts or closes HALF-OPEN for the matching probe token.
func (m *MemoryBreaker) RecordSuccess(_ context.Context, provider, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	e := m.entry(provider)
	if e.state == StateHalfOpen {
		if token != "" && e.probeToken == token {
			e.state = StateClosed
			e.failures = 0
			e.openUntil = time.Time{}
			e.probeToken = ""
			e.probeUntil = time.Time{}
		}
		return nil
	}
	e.state = StateClosed
	e.failures = 0
	return nil
}

// RecordFailure increments failures in CLOSED or re-opens HALF-OPEN for the matching probe token.
func (m *MemoryBreaker) RecordFailure(_ context.Context, provider, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	e := m.entry(provider)
	if e.state == StateHalfOpen {
		if token != "" && e.probeToken == token {
			e.state = StateOpen
			e.failures = m.cfg.FailureThreshold
			e.openUntil = now.Add(m.cfg.Cooldown)
			e.probeToken = ""
			e.probeUntil = time.Time{}
		}
		return nil
	}
	e.failures++
	if e.failures >= m.cfg.FailureThreshold {
		e.state = StateOpen
		e.openUntil = now.Add(m.cfg.Cooldown)
	}
	return nil
}

// ReleaseProbe clears an active HALF-OPEN probe lease without recording a failure.
func (m *MemoryBreaker) ReleaseProbe(_ context.Context, provider, token string) error {
	if token == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	e := m.entry(provider)
	if e.state == StateHalfOpen && e.probeToken == token {
		e.probeToken = ""
		e.probeUntil = time.Time{}
	}
	return nil
}

// Inspect returns a read-only snapshot of provider's current circuit breaker state.
func (m *MemoryBreaker) Inspect(_ context.Context, provider string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	snap := Snapshot{
		Provider:         provider,
		State:            StateClosed,
		FailureThreshold: m.cfg.FailureThreshold,
		CooldownMs:       m.cfg.Cooldown.Milliseconds(),
	}
	e, ok := m.entries[provider]
	if !ok {
		return snap, nil
	}
	snap.Failures = e.failures
	switch e.state {
	case StateOpen:
		t := e.openUntil.UTC()
		snap.OpenUntil = &t
		if now.Before(e.openUntil) {
			snap.State = StateOpen
		} else {
			snap.State = StateHalfOpen
		}
	case StateHalfOpen:
		snap.State = StateHalfOpen
		if !e.openUntil.IsZero() {
			t := e.openUntil.UTC()
			snap.OpenUntil = &t
		}
		if !e.probeUntil.IsZero() {
			t := e.probeUntil.UTC()
			snap.ProbeUntil = &t
		}
	default:
		snap.State = StateClosed
	}
	return snap, nil
}

// Reset clears all in-memory circuit breaker states (used by Sandbox reset_breaker control).
func (m *MemoryBreaker) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = make(map[string]*memEntry)
}
