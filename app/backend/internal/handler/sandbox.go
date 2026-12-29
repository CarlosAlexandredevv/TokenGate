package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/pii"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/redis/go-redis/v9"
)

const (
	defaultSandboxAttemptTimeout   = 5 * time.Second
	defaultSandboxBreakerThreshold = 2
	defaultSandboxBreakerCooldown  = 15 * time.Second
	defaultSandboxBreakerLease     = 10 * time.Second
)

// SandboxConfig configures the public POST /sandbox/chat/completions endpoint.
type SandboxConfig struct {
	Enabled            bool
	IPRPM              int
	GlobalRPM          int
	MaxInjectedLatency time.Duration
	Limiter            SandboxLimiter
	Breaker            *breaker.MemoryBreaker
	Clock              func() time.Time
}

// SandboxLimitDecision describes the outcome of a sandbox rate-limit check.
type SandboxLimitDecision struct {
	Allowed        bool
	Scope          string // "ip" or "global"
	Limit          int
	Remaining      int
	RetryAfterSecs int
	ResetSecs      int
}

// SandboxLimiter enforces per-IP and global RPM caps for POST /sandbox/chat/completions.
type SandboxLimiter interface {
	Allow(ctx context.Context, clientIP string) SandboxLimitDecision
}

var sandboxRateLimitScript = redis.NewScript(`
local ipKey = KEYS[1]
local globalKey = KEYS[2]
local ipLimit = tonumber(ARGV[1])
local globalLimit = tonumber(ARGV[2])
local ttlMs = tonumber(ARGV[3])

local ipCount = tonumber(redis.call("GET", ipKey) or "0")
local globalCount = tonumber(redis.call("GET", globalKey) or "0")

if ipCount >= ipLimit then
  local pttl = redis.call("PTTL", ipKey)
  if pttl < 0 then pttl = ttlMs end
  return {0, "ip", ipLimit, 0, pttl}
end
if globalCount >= globalLimit then
  local pttl = redis.call("PTTL", globalKey)
  if pttl < 0 then pttl = ttlMs end
  return {0, "global", globalLimit, 0, pttl}
end

ipCount = redis.call("INCR", ipKey)
if ipCount == 1 then redis.call("PEXPIRE", ipKey, ttlMs) end
globalCount = redis.call("INCR", globalKey)
if globalCount == 1 then redis.call("PEXPIRE", globalKey, ttlMs) end

local pttl = redis.call("PTTL", ipKey)
if pttl < 0 then pttl = ttlMs end
return {1, "ip", ipLimit, ipLimit - ipCount, pttl}
`)

// DualSandboxLimiter uses Redis when available and falls back to an in-memory fixed-window limiter.
type DualSandboxLimiter struct {
	redisClient redis.Scripter
	ipRPM       int
	globalRPM   int
	clock       func() time.Time

	mu           sync.Mutex
	windowMinute int64
	ipCounts     map[string]int
	globalCount  int
}

// NewSandboxLimiter constructs a SandboxLimiter backed by Redis (if non-nil) with an in-memory fallback.
func NewSandboxLimiter(redisClient redis.Scripter, ipRPM, globalRPM int, clock func() time.Time) *DualSandboxLimiter {
	if ipRPM <= 0 {
		ipRPM = 20
	}
	if globalRPM <= 0 {
		globalRPM = 120
	}
	if clock == nil {
		clock = time.Now
	}
	return &DualSandboxLimiter{
		redisClient: redisClient,
		ipRPM:       ipRPM,
		globalRPM:   globalRPM,
		clock:       clock,
		ipCounts:    make(map[string]int),
	}
}

// Allow checks and increments per-IP and global sandbox RPM counters.
func (l *DualSandboxLimiter) Allow(ctx context.Context, clientIP string) SandboxLimitDecision {
	now := l.clock().UTC()
	minute := now.Unix() / 60
	resetSecs := int(60 - (now.Unix() % 60))
	if resetSecs <= 0 {
		resetSecs = 60
	}

	if l.redisClient != nil {
		ipKey := fmt.Sprintf("tokengate:sandbox:rl:ip:%s:%d", clientIP, minute)
		globalKey := fmt.Sprintf("tokengate:sandbox:rl:global:%d", minute)
		ttlMs := int64(resetSecs+5) * 1000
		res, err := sandboxRateLimitScript.Run(ctx, l.redisClient, []string{ipKey, globalKey}, l.ipRPM, l.globalRPM, ttlMs).Slice()
		if err == nil && len(res) == 5 {
			allowed := toInt64(res[0]) == 1
			scope, _ := res[1].(string)
			limit := int(toInt64(res[2]))
			remaining := int(toInt64(res[3]))
			if remaining < 0 {
				remaining = 0
			}
			pttlMs := toInt64(res[4])
			retrySecs := int((pttlMs + 999) / 1000)
			if retrySecs < 1 {
				retrySecs = 1
			}
			if retrySecs > resetSecs {
				retrySecs = resetSecs
			}
			return SandboxLimitDecision{
				Allowed:        allowed,
				Scope:          scope,
				Limit:          limit,
				Remaining:      remaining,
				RetryAfterSecs: retrySecs,
				ResetSecs:      retrySecs,
			}
		}
	}

	return l.allowMemory(clientIP, minute, resetSecs)
}

func (l *DualSandboxLimiter) allowMemory(clientIP string, minute int64, resetSecs int) SandboxLimitDecision {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.windowMinute != minute {
		l.windowMinute = minute
		l.ipCounts = make(map[string]int)
		l.globalCount = 0
	}

	if l.ipCounts[clientIP] >= l.ipRPM {
		return SandboxLimitDecision{
			Allowed:        false,
			Scope:          "ip",
			Limit:          l.ipRPM,
			Remaining:      0,
			RetryAfterSecs: resetSecs,
			ResetSecs:      resetSecs,
		}
	}
	if l.globalCount >= l.globalRPM {
		return SandboxLimitDecision{
			Allowed:        false,
			Scope:          "global",
			Limit:          l.globalRPM,
			Remaining:      0,
			RetryAfterSecs: resetSecs,
			ResetSecs:      resetSecs,
		}
	}

	l.ipCounts[clientIP]++
	l.globalCount++
	rem := l.ipRPM - l.ipCounts[clientIP]
	if rem < 0 {
		rem = 0
	}
	return SandboxLimitDecision{
		Allowed:        true,
		Scope:          "ip",
		Limit:          l.ipRPM,
		Remaining:      rem,
		RetryAfterSecs: 0,
		ResetSecs:      resetSecs,
	}
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	default:
		return 0
	}
}

type sandboxChatRequest struct {
	Model    string             `json:"model"`
	Messages []provider.Message `json:"messages"`
	Stream   bool               `json:"stream,omitempty"`
	Sandbox  *sandboxControls   `json:"sandbox,omitempty"`
}

type sandboxControls struct {
	LatencyMs      *int    `json:"latency_ms,omitempty"`
	InjectError    *int    `json:"inject_error,omitempty"`
	EnableFallback *bool   `json:"enable_fallback,omitempty"`
	PIIPolicy      *string `json:"pii_policy,omitempty"`
	ResetBreaker   *bool   `json:"reset_breaker,omitempty"`
}

type resolvedSandboxControls struct {
	Latency        time.Duration
	InjectError    int
	EnableFallback bool
	PIIPolicy      string
	ResetBreaker   bool
}

func resolveSandboxControls(r *http.Request, body *sandboxControls, maxLatency time.Duration) (resolvedSandboxControls, error) {
	out := resolvedSandboxControls{
		EnableFallback: true,
		PIIPolicy:      pii.PolicyOff,
	}

	// 1. Parse X-Sandbox-* headers first
	if raw := strings.TrimSpace(r.Header.Get("X-Sandbox-Latency-Ms")); raw != "" {
		ms, err := strconv.Atoi(raw)
		if err != nil || ms < 0 || time.Duration(ms)*time.Millisecond > maxLatency {
			return resolvedSandboxControls{}, fmt.Errorf("X-Sandbox-Latency-Ms must be an integer between 0 and %d", maxLatency.Milliseconds())
		}
		out.Latency = time.Duration(ms) * time.Millisecond
	}
	if raw := strings.TrimSpace(r.Header.Get("X-Sandbox-Inject-Error")); raw != "" {
		code, err := strconv.Atoi(raw)
		if err != nil || (code != 0 && code != http.StatusTooManyRequests && code != http.StatusInternalServerError) {
			return resolvedSandboxControls{}, errors.New("X-Sandbox-Inject-Error must be one of 0, 429, 500")
		}
		out.InjectError = code
	}
	if raw := strings.TrimSpace(r.Header.Get("X-Sandbox-Enable-Fallback")); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return resolvedSandboxControls{}, errors.New("X-Sandbox-Enable-Fallback must be a boolean")
		}
		out.EnableFallback = b
	}
	if raw := strings.TrimSpace(r.Header.Get("X-Sandbox-PII-Policy")); raw != "" {
		pol, err := pii.ParsePolicy(raw)
		if err != nil {
			return resolvedSandboxControls{}, err
		}
		out.PIIPolicy = pol
	}
	if raw := strings.TrimSpace(r.Header.Get("X-Sandbox-Reset-Breaker")); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return resolvedSandboxControls{}, errors.New("X-Sandbox-Reset-Breaker must be a boolean")
		}
		out.ResetBreaker = b
	}

	// 2. Body overrides headers when explicitly supplied
	if body != nil {
		if body.LatencyMs != nil {
			ms := *body.LatencyMs
			if ms < 0 || time.Duration(ms)*time.Millisecond > maxLatency {
				return resolvedSandboxControls{}, fmt.Errorf("sandbox.latency_ms must be between 0 and %d", maxLatency.Milliseconds())
			}
			out.Latency = time.Duration(ms) * time.Millisecond
		}
		if body.InjectError != nil {
			code := *body.InjectError
			if code != 0 && code != http.StatusTooManyRequests && code != http.StatusInternalServerError {
				return resolvedSandboxControls{}, errors.New("sandbox.inject_error must be one of 0, 429, 500")
			}
			out.InjectError = code
		}
		if body.EnableFallback != nil {
			out.EnableFallback = *body.EnableFallback
		}
		if body.PIIPolicy != nil {
			pol, err := pii.ParsePolicy(*body.PIIPolicy)
			if err != nil {
				return resolvedSandboxControls{}, err
			}
			out.PIIPolicy = pol
		}
		if body.ResetBreaker != nil {
			out.ResetBreaker = *body.ResetBreaker
		}
	}

	return out, nil
}

func extractClientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if first != "" {
			return first
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "unknown"
}

func handleSandboxChatCompletions(cfg SandboxConfig) http.HandlerFunc {
	maxLatency := cfg.MaxInjectedLatency
	if maxLatency <= 0 {
		maxLatency = 2 * time.Second
	}
	limiter := cfg.Limiter
	if limiter == nil && cfg.Enabled {
		limiter = NewSandboxLimiter(nil, cfg.IPRPM, cfg.GlobalRPM, cfg.Clock)
	}
	sbBreaker := cfg.Breaker
	if sbBreaker == nil {
		sbBreaker, _ = breaker.NewMemoryBreaker(breaker.Config{
			FailureThreshold:  defaultSandboxBreakerThreshold,
			Cooldown:          defaultSandboxBreakerCooldown,
			HalfOpenMaxProbes: 1,
			ProbeLease:        defaultSandboxBreakerLease,
			Clock:             cfg.Clock,
		})
	}

	return func(w http.ResponseWriter, r *http.Request) {
		reqID := resolveRequestID(r.Header.Get("X-Request-Id"))
		w.Header().Set("X-Request-Id", reqID)
		w.Header().Set("X-Gateway-Mode", "sandbox")

		if !cfg.Enabled {
			writeError(w, http.StatusNotFound, "invalid_request_error", "sandbox_disabled", "sandbox mode is disabled")
			return
		}

		// Dedicated per-IP + global rate limit
		decision := limiter.Allow(r.Context(), extractClientIP(r))
		w.Header().Set("X-RateLimit-Limit-Requests", strconv.Itoa(decision.Limit))
		w.Header().Set("X-RateLimit-Remaining-Requests", strconv.Itoa(decision.Remaining))
		w.Header().Set("X-RateLimit-Reset-Requests", strconv.Itoa(decision.ResetSecs)+"s")
		if !decision.Allowed {
			w.Header().Set("Retry-After", strconv.Itoa(decision.RetryAfterSecs))
			writeError(w, http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded", fmt.Sprintf("sandbox %s rate limit exceeded", decision.Scope))
			return
		}

		var body sandboxChatRequest
		if err := decodeStrictJSON(w, r, &body); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", "request body exceeds 1 MiB limit")
				return
			}
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			return
		}

		if strings.TrimSpace(body.Model) == "" {
			body.Model = "sandbox-mock"
		}
		if len(body.Messages) == 0 {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "messages must be a non-empty array")
			return
		}
		for _, m := range body.Messages {
			if strings.TrimSpace(m.Role) == "" || strings.TrimSpace(m.Content) == "" {
				writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "each message must include non-empty role and content")
				return
			}
		}

		ctrl, err := resolveSandboxControls(r, body.Sandbox, maxLatency)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			return
		}

		if ctrl.ResetBreaker {
			sbBreaker.Reset()
		}

		chatReq := provider.ChatRequest{
			Model:    strings.TrimSpace(body.Model),
			Messages: body.Messages,
			Stream:   body.Stream,
		}

		// Apply real pre-flight PII guardrail (never leaking raw PII in errors/headers)
		piiRes := pii.Evaluate(chatReq.Messages, ctrl.PIIPolicy)
		if piiRes.Action != "" {
			w.Header().Set("X-Gateway-PII-Action", piiRes.Action)
		} else {
			w.Header().Set("X-Gateway-PII-Action", pii.ActionNone)
		}
		w.Header().Set("X-Gateway-PII-Count", strconv.Itoa(piiRes.Count))
		if piiRes.Action == pii.ActionBlocked {
			writeError(w, http.StatusUnprocessableEntity, "invalid_request_error", "pii_detected", "request blocked by PII guardrail policy")
			return
		}
		if len(piiRes.Messages) > 0 {
			chatReq.Messages = piiRes.Messages
		}

		// Strictly Mock-Provider-only chain (NEVER invokes real paid providers)
		primary := provider.NewMock(provider.MockConfig{
			Name:        "sandbox-primary",
			Latency:     ctrl.Latency,
			ErrorStatus: ctrl.InjectError,
		})
		providers := []provider.Provider{primary}
		if ctrl.EnableFallback {
			secondary := provider.NewMock(provider.MockConfig{
				Name:         "sandbox-fallback",
				ResponseText: "Sandbox fallback response (sandbox-primary was bypassed or returned an injected fault).",
			})
			providers = append(providers, secondary)
		}

		attemptTimeout := defaultSandboxAttemptTimeout
		if ctrl.Latency+2*time.Second > attemptTimeout {
			attemptTimeout = ctrl.Latency + 2*time.Second
		}
		exec, err := fallback.New(fallback.Config{AttemptTimeout: attemptTimeout}, providers, sbBreaker)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "server_error", "internal_error", "sandbox executor initialization failed")
			return
		}

		if chatReq.Stream {
			handleSandboxStream(w, r, exec, sbBreaker, chatReq)
			return
		}

		res, err := exec.Execute(r.Context(), chatReq)
		primarySnap, _ := sbBreaker.Inspect(r.Context(), "sandbox-primary")
		w.Header().Set("X-Gateway-Circuit-State", string(primarySnap.State))

		if err != nil {
			writeSandboxUpstreamError(w, err)
			return
		}

		w.Header().Set("X-Gateway-Provider", res.Provider)
		w.Header().Set("X-Gateway-Fallback-Count", strconv.Itoa(res.FallbackCount))
		w.Header().Set("X-Gateway-Skipped-Open", strconv.Itoa(res.SkippedOpenCount))
		writeJSON(w, http.StatusOK, res.Response)
	}
}

func handleSandboxStream(w http.ResponseWriter, r *http.Request, exec *fallback.Executor, sbBreaker *breaker.MemoryBreaker, chatReq provider.ChatRequest) {
	streamRes, err := exec.ExecuteStream(r.Context(), chatReq)
	primarySnap, _ := sbBreaker.Inspect(r.Context(), "sandbox-primary")
	w.Header().Set("X-Gateway-Circuit-State", string(primarySnap.State))

	if err != nil {
		writeSandboxUpstreamError(w, err)
		return
	}
	defer func() {
		_ = streamRes.Stream.Close()
		streamRes.Finish(fallback.StreamOutcomeCanceled)
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Gateway-Provider", streamRes.Provider)
	w.Header().Set("X-Gateway-Fallback-Count", strconv.Itoa(streamRes.FallbackCount))
	w.Header().Set("X-Gateway-Skipped-Open", strconv.Itoa(streamRes.SkippedOpenCount))
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	_ = rc.Flush()

	for {
		chunk, err := streamRes.Stream.Next(r.Context())
		if errors.Is(err, io.EOF) {
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			_ = rc.Flush()
			streamRes.Finish(fallback.StreamOutcomeSuccess)
			return
		}
		if err != nil {
			streamRes.Finish(fallback.StreamOutcomeFailure)
			writeSSEError(w, rc, "server_error", "upstream_stream_error", "sandbox stream interrupted")
			return
		}
		payload, err := json.Marshal(chunk)
		if err != nil {
			streamRes.Finish(fallback.StreamOutcomeFailure)
			writeSSEError(w, rc, "server_error", "internal_error", "failed to encode sandbox stream chunk")
			return
		}
		if _, err := w.Write([]byte("data: ")); err != nil {
			return
		}
		if _, err := w.Write(payload); err != nil {
			return
		}
		if _, err := w.Write([]byte("\n\n")); err != nil {
			return
		}
		_ = rc.Flush()
	}
}

func writeSandboxUpstreamError(w http.ResponseWriter, err error) {
	var ae *fallback.AttemptError
	if errors.As(err, &ae) {
		if ae.Provider != "" {
			w.Header().Set("X-Gateway-Provider", ae.Provider)
		}
		w.Header().Set("X-Gateway-Fallback-Count", strconv.Itoa(ae.FallbackCount))
		w.Header().Set("X-Gateway-Skipped-Open", strconv.Itoa(ae.SkippedOpenCount))
	}
	var pe *provider.Error
	if errors.As(err, &pe) {
		switch pe.StatusCode {
		case http.StatusTooManyRequests:
			writeError(w, http.StatusTooManyRequests, "rate_limit_error", "upstream_rate_limited", "sandbox primary provider returned injected 429")
			return
		case http.StatusInternalServerError:
			writeError(w, http.StatusBadGateway, "upstream_error", "upstream_error", "sandbox primary provider returned injected 500")
			return
		}
	}
	if errors.Is(err, fallback.ErrAllProvidersUnavailable) {
		writeError(w, http.StatusServiceUnavailable, "upstream_error", "circuit_open", "sandbox primary circuit breaker is open")
		return
	}
	writeError(w, http.StatusBadGateway, "upstream_error", "upstream_error", "sandbox provider execution failed")
}
