package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
)

type apiKeyContextKey struct{}

func withAPIKey(ctx context.Context, rec apikey.Record) context.Context {
	return context.WithValue(ctx, apiKeyContextKey{}, rec)
}

func apiKeyFromContext(ctx context.Context) (apikey.Record, bool) {
	rec, ok := ctx.Value(apiKeyContextKey{}).(apikey.Record)
	return rec, ok
}

func parseBearerToken(header string) (string, bool) {
	parts := strings.Fields(header)
	if len(parts) != 2 {
		return "", false
	}
	if !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

func requireAPIKey(keys apikey.Store, clock func() time.Time, next http.HandlerFunc) http.HandlerFunc {
	if clock == nil {
		clock = time.Now
	}
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := resolveRequestID(r.Header.Get("X-Request-Id"))
		w.Header().Set("X-Request-Id", reqID)

		token, ok := parseBearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeError(w, http.StatusUnauthorized, "authentication_error", "invalid_api_key", "missing or malformed bearer token")
			logAuthRejection(reqID, http.StatusUnauthorized, "authentication_error", "invalid_api_key", apikey.Record{})
			return
		}

		if keys == nil {
			writeError(w, http.StatusServiceUnavailable, "server_error", "auth_unavailable", "authentication service is unavailable")
			logAuthRejection(reqID, http.StatusServiceUnavailable, "server_error", "auth_unavailable", apikey.Record{})
			return
		}

		rec, err := keys.GetByHash(r.Context(), apikey.Hash(token))
		if err != nil {
			if errors.Is(err, apikey.ErrNotFound) {
				writeError(w, http.StatusUnauthorized, "authentication_error", "invalid_api_key", "invalid api key")
				logAuthRejection(reqID, http.StatusUnauthorized, "authentication_error", "invalid_api_key", apikey.Record{})
				return
			}
			writeError(w, http.StatusServiceUnavailable, "server_error", "auth_unavailable", "authentication service is unavailable")
			logAuthRejection(reqID, http.StatusServiceUnavailable, "server_error", "auth_unavailable", apikey.Record{})
			return
		}

		if rec.Status == apikey.StatusRevoked {
			writeError(w, http.StatusUnauthorized, "authentication_error", "api_key_revoked", "api key has been revoked")
			logAuthRejection(reqID, http.StatusUnauthorized, "authentication_error", "api_key_revoked", rec)
			return
		}
		if rec.ExpiresAt != nil && !clock().Before(*rec.ExpiresAt) {
			writeError(w, http.StatusUnauthorized, "authentication_error", "api_key_expired", "api key has expired")
			logAuthRejection(reqID, http.StatusUnauthorized, "authentication_error", "api_key_expired", rec)
			return
		}

		next(w, r.WithContext(withAPIKey(r.Context(), rec)))
	}
}

func logAuthRejection(reqID string, status int, errType, errCode string, rec apikey.Record) {
	attrs := []any{
		"request_id", reqID,
		"status", status,
		"error_type", errType,
		"error_code", errCode,
		"latency_ms", time.Duration(0).Milliseconds(),
	}
	if rec.ID != "" {
		attrs = append(attrs, "tenant_id", rec.TenantID, "key_id", rec.ID, "key_prefix", rec.KeyPrefix)
	}
	if status >= 500 {
		slog.Default().Error("chat authentication failed", attrs...)
		return
	}
	slog.Default().Warn("chat authentication rejected", attrs...)
}
