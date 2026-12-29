package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/budget"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/CarlosAlexandredevv/TokenGate/internal/pii"
	"github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit"
	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
)

type muxConfig struct {
	clock            func() time.Time
	rateLimiter      ratelimit.Limiter
	defaultLimits    ratelimit.Limits
	budgetEnforcer   budget.Enforcer
	budgetDefaults   budget.Defaults
	defaultPIIPolicy string
	telemetry        telemetry.Emitter
	obs              *observability.Provider
}

// Option customizes NewMux behavior (used for deterministic clocks, governance, and telemetry).
type Option func(*muxConfig)

// WithClock overrides the clock used for expiry checks and key timestamps.
func WithClock(clock func() time.Time) Option {
	return func(cfg *muxConfig) {
		if clock != nil {
			cfg.clock = clock
		}
	}
}

// WithRateLimiter enables per-API-key RPM/TPM rate limiting on POST /v1/chat/completions.
func WithRateLimiter(limiter ratelimit.Limiter, defaults ratelimit.Limits) Option {
	return func(cfg *muxConfig) {
		cfg.rateLimiter = limiter
		cfg.defaultLimits = defaults
	}
}

// WithBudgetEnforcer enables per-API-key monthly USD budget enforcement on POST /v1/chat/completions.
func WithBudgetEnforcer(enforcer budget.Enforcer, defaults budget.Defaults) Option {
	return func(cfg *muxConfig) {
		cfg.budgetEnforcer = enforcer
		cfg.budgetDefaults = defaults
	}
}

// WithDefaultPIIPolicy sets the fallback PII policy when a key has no pii_policy override.
func WithDefaultPIIPolicy(policy string) Option {
	return func(cfg *muxConfig) {
		normalized := strings.ToLower(strings.TrimSpace(policy))
		if normalized == "" {
			normalized = pii.PolicyOff
		}
		cfg.defaultPIIPolicy = normalized
	}
}

// WithTelemetry attaches an asynchronous telemetry emitter to POST /v1/chat/completions.
func WithTelemetry(emitter telemetry.Emitter) Option {
	return func(cfg *muxConfig) {
		if emitter != nil {
			cfg.telemetry = emitter
		}
	}
}

// WithObservability attaches an OpenTelemetry provider for traces and metrics.
func WithObservability(obs *observability.Provider) Option {
	return func(cfg *muxConfig) {
		if obs != nil {
			cfg.obs = obs
		}
	}
}

// NewMux wires all gateway HTTP routes with fail-closed virtual API key auth.
func NewMux(exec *fallback.Executor, keys apikey.Store, adminAPIKey string, opts ...Option) *http.ServeMux {
	cfg := muxConfig{
		clock:            time.Now,
		defaultPIIPolicy: pii.PolicyOff,
		telemetry:        telemetry.NoopEmitter{},
		obs:              observability.Noop(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("POST /v1/chat/completions", withHTTPTracing(cfg.obs, "/v1/chat/completions", requireAPIKeyWithObs(cfg.obs, keys, cfg.clock, handleChatCompletionsWithObs(exec, cfg.rateLimiter, cfg.defaultLimits, cfg.budgetEnforcer, cfg.budgetDefaults, cfg.defaultPIIPolicy, cfg.telemetry, cfg.obs))))
	mux.HandleFunc("POST /admin/keys", requireAdminKey(adminAPIKey, "/admin/keys", handleCreateAPIKey(keys, cfg.clock)))
	mux.HandleFunc("GET /admin/keys", requireAdminKey(adminAPIKey, "/admin/keys", handleListAPIKeys(keys)))
	mux.HandleFunc("POST /admin/keys/{id}/revoke", requireAdminKey(adminAPIKey, "/admin/keys/{id}/revoke", handleRevokeAPIKey(keys, cfg.clock)))
	return mux
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
