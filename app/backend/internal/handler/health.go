package handler

import (
	"encoding/json"
	"net/http"

	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
)

// NewMux wires all gateway HTTP routes using a single provider with no circuit breaker.
func NewMux(p provider.Provider) *http.ServeMux {
	exec, err := fallback.New(fallback.Config{AttemptTimeout: fallback.DefaultAttemptTimeout}, []provider.Provider{p}, nil)
	if err != nil {
		panic(err)
	}
	return NewMuxWithExecutor(exec)
}

// NewMuxWithExecutor wires all gateway HTTP routes using the provided fallback executor.
func NewMuxWithExecutor(exec *fallback.Executor) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("POST /v1/chat/completions", handleChatCompletions(exec))
	return mux
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
