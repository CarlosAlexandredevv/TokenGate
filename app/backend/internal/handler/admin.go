package handler

import (
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/budget"
	"github.com/CarlosAlexandredevv/TokenGate/internal/pii"
)

type createAPIKeyRequest struct {
	TenantID              string   `json:"tenant_id"`
	Name                  string   `json:"name"`
	AllowedModels         []string `json:"allowed_models"`
	RPMLimit              *int     `json:"rpm_limit"`
	TPMLimit              *int     `json:"tpm_limit"`
	MonthlyBudgetMicroUSD *int64   `json:"monthly_budget_micro_usd"`
	PIIPolicy             *string  `json:"pii_policy"`
	ExpiresAt             *string  `json:"expires_at"`
}

func requireAdminKey(adminAPIKey, route string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := resolveRequestID(r.Header.Get("X-Request-Id"))
		w.Header().Set("X-Request-Id", reqID)

		token, ok := parseBearerToken(r.Header.Get("Authorization"))
		if !ok || !apikey.ConstantTimeMatch(token, adminAPIKey) {
			writeError(w, http.StatusUnauthorized, "authentication_error", "invalid_admin_key", "missing or invalid admin api key")
			logAdminEvent(reqID, r.Method, route, http.StatusUnauthorized, "", "", "", "authentication_error", "invalid_admin_key")
			return
		}

		next(w, r)
	}
}

func handleCreateAPIKey(keys apikey.Store, clock func() time.Time) http.HandlerFunc {
	if clock == nil {
		clock = time.Now
	}
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := w.Header().Get("X-Request-Id")
		if reqID == "" {
			reqID = resolveRequestID(r.Header.Get("X-Request-Id"))
			w.Header().Set("X-Request-Id", reqID)
		}

		var req createAPIKeyRequest
		if err := decodeStrictJSON(w, r, &req); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", "request body exceeds 1 MiB limit")
				logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusRequestEntityTooLarge, "", "", "", "invalid_request_error", "request_too_large")
				return
			}
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusBadRequest, "", "", "", "invalid_request_error", "invalid_request")
			return
		}

		now := clock().UTC()
		tenantID := strings.TrimSpace(req.TenantID)
		if tenantID == "" || len(tenantID) > apikey.MaxFieldBytes {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "tenant_id is required and must not exceed 128 bytes")
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusBadRequest, "", "", "", "invalid_request_error", "invalid_request")
			return
		}

		name := strings.TrimSpace(req.Name)
		if name == "" || len(name) > apikey.MaxFieldBytes {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "name is required and must not exceed 128 bytes")
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusBadRequest, tenantID, "", "", "invalid_request_error", "invalid_request")
			return
		}

		allowedModels, err := apikey.NormalizeAllowedModels(req.AllowedModels)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusBadRequest, tenantID, "", "", "invalid_request_error", "invalid_request")
			return
		}

		if err := validateOptionalRateLimit("rpm_limit", req.RPMLimit); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusBadRequest, tenantID, "", "", "invalid_request_error", "invalid_request")
			return
		}
		if err := validateOptionalRateLimit("tpm_limit", req.TPMLimit); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusBadRequest, tenantID, "", "", "invalid_request_error", "invalid_request")
			return
		}
		if err := validateOptionalBudget(req.MonthlyBudgetMicroUSD); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusBadRequest, tenantID, "", "", "invalid_request_error", "invalid_request")
			return
		}

		var piiPolicy *string
		if req.PIIPolicy != nil {
			canonical, err := pii.ParsePolicy(*req.PIIPolicy)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
				logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusBadRequest, tenantID, "", "", "invalid_request_error", "invalid_request")
				return
			}
			piiPolicy = &canonical
		}

		var expiresAt *time.Time
		if req.ExpiresAt != nil {
			rawExp := strings.TrimSpace(*req.ExpiresAt)
			if rawExp == "" {
				writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "expires_at must be a valid RFC3339 timestamp")
				logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusBadRequest, tenantID, "", "", "invalid_request_error", "invalid_request")
				return
			}
			parsed, err := time.Parse(time.RFC3339, rawExp)
			if err != nil || !parsed.After(now) {
				writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "expires_at must be a valid RFC3339 timestamp in the future")
				logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusBadRequest, tenantID, "", "", "invalid_request_error", "invalid_request")
				return
			}
			utc := parsed.UTC()
			expiresAt = &utc
		}

		if keys == nil {
			writeError(w, http.StatusServiceUnavailable, "server_error", "storage_unavailable", "api key storage is unavailable")
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusServiceUnavailable, tenantID, "", "", "server_error", "storage_unavailable")
			return
		}

		id, err := apikey.GenerateID()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "server_error", "internal_error", "failed to generate api key id")
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusInternalServerError, tenantID, "", "", "server_error", "internal_error")
			return
		}
		plaintext, prefix, hash, err := apikey.Generate()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "server_error", "internal_error", "failed to generate api key")
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusInternalServerError, tenantID, "", "", "server_error", "internal_error")
			return
		}

		created, err := keys.Create(r.Context(), apikey.Record{
			ID:                    id,
			TenantID:              tenantID,
			Name:                  name,
			KeyPrefix:             prefix,
			KeyHash:               hash,
			AllowedModels:         allowedModels,
			RPMLimit:              req.RPMLimit,
			TPMLimit:              req.TPMLimit,
			MonthlyBudgetMicroUSD: req.MonthlyBudgetMicroUSD,
			PIIPolicy:             piiPolicy,
			Status:                apikey.StatusActive,
			CreatedAt:             now,
			ExpiresAt:             expiresAt,
		})
		if err != nil {
			if errors.Is(err, apikey.ErrAlreadyExists) {
				writeError(w, http.StatusInternalServerError, "server_error", "internal_error", "failed to persist api key")
				logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusInternalServerError, tenantID, "", "", "server_error", "internal_error")
				return
			}
			writeError(w, http.StatusServiceUnavailable, "server_error", "storage_unavailable", "api key storage is unavailable")
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusServiceUnavailable, tenantID, "", "", "server_error", "storage_unavailable")
			return
		}

		writeJSON(w, http.StatusCreated, apikey.CreateResponse{
			Record: created,
			APIKey: plaintext,
		})
		logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusCreated, created.TenantID, created.ID, created.KeyPrefix, "", "")
	}
}

func handleListAPIKeys(keys apikey.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := w.Header().Get("X-Request-Id")
		if reqID == "" {
			reqID = resolveRequestID(r.Header.Get("X-Request-Id"))
			w.Header().Set("X-Request-Id", reqID)
		}

		tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		if keys == nil {
			writeError(w, http.StatusServiceUnavailable, "server_error", "storage_unavailable", "api key storage is unavailable")
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusServiceUnavailable, tenantID, "", "", "server_error", "storage_unavailable")
			return
		}

		records, err := keys.List(r.Context(), tenantID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "server_error", "storage_unavailable", "api key storage is unavailable")
			logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusServiceUnavailable, tenantID, "", "", "server_error", "storage_unavailable")
			return
		}
		if records == nil {
			records = []apikey.Record{}
		}

		writeJSON(w, http.StatusOK, apikey.ListResponse{Data: records})
		logAdminEvent(reqID, r.Method, "/admin/keys", http.StatusOK, tenantID, "", "", "", "")
	}
}

func handleRevokeAPIKey(keys apikey.Store, clock func() time.Time) http.HandlerFunc {
	if clock == nil {
		clock = time.Now
	}
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := w.Header().Get("X-Request-Id")
		if reqID == "" {
			reqID = resolveRequestID(r.Header.Get("X-Request-Id"))
			w.Header().Set("X-Request-Id", reqID)
		}

		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", "api key id is required")
			logAdminEvent(reqID, r.Method, "/admin/keys/{id}/revoke", http.StatusBadRequest, "", "", "", "invalid_request_error", "invalid_request")
			return
		}

		if keys == nil {
			writeError(w, http.StatusServiceUnavailable, "server_error", "storage_unavailable", "api key storage is unavailable")
			logAdminEvent(reqID, r.Method, "/admin/keys/{id}/revoke", http.StatusServiceUnavailable, "", "", "", "server_error", "storage_unavailable")
			return
		}

		rec, err := keys.Revoke(r.Context(), id, clock().UTC())
		if err != nil {
			if errors.Is(err, apikey.ErrNotFound) {
				writeError(w, http.StatusNotFound, "invalid_request_error", "api_key_not_found", "api key not found")
				logAdminEvent(reqID, r.Method, "/admin/keys/{id}/revoke", http.StatusNotFound, "", "", "", "invalid_request_error", "api_key_not_found")
				return
			}
			writeError(w, http.StatusServiceUnavailable, "server_error", "storage_unavailable", "api key storage is unavailable")
			logAdminEvent(reqID, r.Method, "/admin/keys/{id}/revoke", http.StatusServiceUnavailable, "", "", "", "server_error", "storage_unavailable")
			return
		}

		writeJSON(w, http.StatusOK, rec)
		logAdminEvent(reqID, r.Method, "/admin/keys/{id}/revoke", http.StatusOK, rec.TenantID, rec.ID, rec.KeyPrefix, "", "")
	}
}

func validateOptionalRateLimit(field string, v *int) error {
	if v == nil {
		return nil
	}
	if *v <= 0 || *v > math.MaxInt32 {
		return errors.New(field + " must be an integer between 1 and 2147483647")
	}
	return nil
}

func validateOptionalBudget(v *int64) error {
	if v == nil {
		return nil
	}
	if *v <= 0 || *v > budget.MaxBudgetMicroUSD {
		return errors.New("monthly_budget_micro_usd must be an integer between 1 and 9000000000000")
	}
	return nil
}

func logAdminEvent(reqID, method, route string, status int, tenantID, keyID, keyPrefix, errType, errCode string) {
	attrs := []any{
		"request_id", reqID,
		"method", method,
		"route", route,
		"status", status,
	}
	if tenantID != "" {
		attrs = append(attrs, "tenant_id", tenantID)
	}
	if keyID != "" {
		attrs = append(attrs, "key_id", keyID)
	}
	if keyPrefix != "" {
		attrs = append(attrs, "key_prefix", keyPrefix)
	}
	if errType != "" {
		attrs = append(attrs, "error_type", errType, "error_code", errCode)
	}
	if status >= 500 {
		slog.Default().Error("admin key request failed", attrs...)
		return
	}
	slog.Default().Info("admin key request handled", attrs...)
}
