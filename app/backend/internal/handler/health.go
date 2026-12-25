package handler

import (
	"encoding/json"
	"net/http"

	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
)

// NewMux wires all gateway HTTP routes using the standard library ServeMux.
func NewMux(p provider.Provider) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealth)
	mux.HandleFunc("POST /v1/chat/completions", handleChatCompletions(p))
	return mux
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
