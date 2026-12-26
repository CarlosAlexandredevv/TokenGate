package handler

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
)

type muxConfig struct {
	clock func() time.Time
}

// Option customizes NewMux behavior (used for deterministic clocks in tests).
type Option func(*muxConfig)

// WithClock overrides the clock used for expiry checks and key timestamps.
func WithClock(clock func() time.Time) Option {
	return func(cfg *muxConfig) {
		if clock != nil {
			cfg.clock = clock
		}
	}
}

// NewMux wires all gateway HTTP routes with fail-closed virtual API key auth.
func NewMux(exec *fallback.Executor, keys apikey.Store, adminAPIKey string, opts ...Option) *http.ServeMux {
	cfg := muxConfig{clock: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("POST /v1/chat/completions", requireAPIKey(keys, cfg.clock, handleChatCompletions(exec)))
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
