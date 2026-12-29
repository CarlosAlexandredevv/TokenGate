package handler

import (
	"net/http"
	"strings"
)

const (
	corsAllowMethods  = "GET, POST, PUT, PATCH, DELETE, OPTIONS"
	corsAllowHeaders  = "Authorization, Content-Type, X-Admin-Key, X-Request-Id, X-Sandbox-Latency-Ms, X-Sandbox-Inject-Error, X-Sandbox-Enable-Fallback, X-Sandbox-PII-Policy, X-Sandbox-Reset-Breaker"
	corsExposeHeaders = "X-Request-Id, X-Gateway-Mode, X-Gateway-Provider, X-Gateway-Fallback-Count, X-Gateway-Skipped-Open, X-Gateway-Circuit-State, X-Gateway-PII-Action, X-Gateway-PII-Count, X-RateLimit-Limit-Requests, X-RateLimit-Remaining-Requests, X-RateLimit-Reset-Requests, X-RateLimit-Limit-Tokens, X-RateLimit-Remaining-Tokens, X-RateLimit-Reset-Tokens, Retry-After"
	corsMaxAge        = "600"
)

// WithCORS wraps next with configurable CORS handling.
// When allowedOrigins is empty, next is returned unchanged so no permissive
// cross-origin headers are emitted by default.
func WithCORS(allowedOrigins []string, next http.Handler) http.Handler {
	if len(allowedOrigins) == 0 {
		return next
	}

	allowAll := false
	allowedSet := make(map[string]struct{}, len(allowedOrigins))
	for _, raw := range allowedOrigins {
		o := strings.TrimSpace(raw)
		if o == "" {
			continue
		}
		if o == "*" {
			allowAll = true
		}
		allowedSet[o] = struct{}{}
	}
	if !allowAll && len(allowedSet) == 0 {
		return next
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		isPreflight := r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""

		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}

		matched := allowAll
		if !matched {
			_, matched = allowedSet[origin]
		}

		if !matched {
			if isPreflight {
				w.Header().Add("Vary", "Access-Control-Request-Method")
				w.Header().Add("Vary", "Access-Control-Request-Headers")
				writeError(w, http.StatusForbidden, "invalid_request_error", "cors_origin_denied", "origin is not allowed by CORS policy")
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		if allowAll {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		} else {
			w.Header().Set("Access-Control-Allow-Origin", origin)
		}
		w.Header().Set("Access-Control-Expose-Headers", corsExposeHeaders)

		if isPreflight {
			w.Header().Add("Vary", "Access-Control-Request-Method")
			w.Header().Add("Vary", "Access-Control-Request-Headers")
			w.Header().Set("Access-Control-Allow-Methods", corsAllowMethods)
			w.Header().Set("Access-Control-Allow-Headers", corsAllowHeaders)
			w.Header().Set("Access-Control-Max-Age", corsMaxAge)
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}
