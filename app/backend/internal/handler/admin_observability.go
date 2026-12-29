package handler

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/analytics"
	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
)

// CircuitBreakerSummary describes the static circuit breaker policy for GET /admin/routes.
type CircuitBreakerSummary struct {
	FailureThreshold  int   `json:"failure_threshold"`
	CooldownMs        int64 `json:"cooldown_ms"`
	HalfOpenMaxProbes int   `json:"half_open_max_probes"`
	ProbeLeaseMs      int64 `json:"probe_lease_ms"`
}

// RouteTarget describes one sanitized provider target in a fallback chain.
// It intentionally contains no provider API key or credential fields.
type RouteTarget struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Model     string `json:"model,omitempty"`
	BaseURL   string `json:"base_url,omitempty"`
	Priority  int    `json:"priority"`
	HasAPIKey bool   `json:"has_api_key"`
}

// RouteCatalog holds sanitized static routing configuration for GET /admin/routes.
type RouteCatalog struct {
	AttemptTimeoutMs     int64
	CircuitBreakerConfig CircuitBreakerSummary
	Targets              []RouteTarget
}

// SanitizeBaseURL strips credentials, query parameters, and fragments from a provider base URL.
func SanitizeBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

type routeTargetWithBreaker struct {
	RouteTarget
	CircuitBreaker breaker.Snapshot `json:"circuit_breaker"`
}

type routeView struct {
	ID            string                   `json:"id"`
	Pattern       string                   `json:"pattern"`
	FallbackChain []string                 `json:"fallback_chain"`
	Targets       []routeTargetWithBreaker `json:"targets"`
}

type adminRoutesResponse struct {
	AttemptTimeoutMs     int64                 `json:"attempt_timeout_ms"`
	CircuitBreakerConfig CircuitBreakerSummary `json:"circuit_breaker_config"`
	Routes               []routeView           `json:"routes"`
}

func handleAdminMetricsOverview(reader analytics.Reader, clock func() time.Time) http.HandlerFunc {
	if clock == nil {
		clock = time.Now
	}
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := w.Header().Get("X-Request-Id")
		if reqID == "" {
			reqID = resolveRequestID(r.Header.Get("X-Request-Id"))
			w.Header().Set("X-Request-Id", reqID)
		}

		q := r.URL.Query()
		overviewQuery, err := analytics.ResolveOverviewQuery(q.Get("window"), q.Get("from"), q.Get("to"), clock().UTC())
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			logAdminEvent(reqID, r.Method, "/admin/metrics/overview", http.StatusBadRequest, "", "", "", "invalid_request_error", "invalid_request")
			return
		}

		if reader == nil {
			writeError(w, http.StatusServiceUnavailable, "server_error", "storage_unavailable", "analytics storage is unavailable")
			logAdminEvent(reqID, r.Method, "/admin/metrics/overview", http.StatusServiceUnavailable, "", "", "", "server_error", "storage_unavailable")
			return
		}

		result, err := reader.Overview(r.Context(), overviewQuery)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "server_error", "internal_error", "failed to query metrics overview")
			logAdminEvent(reqID, r.Method, "/admin/metrics/overview", http.StatusInternalServerError, "", "", "", "server_error", "internal_error")
			return
		}

		writeJSON(w, http.StatusOK, result)
		logAdminEvent(reqID, r.Method, "/admin/metrics/overview", http.StatusOK, "", "", "", "", "")
	}
}

func handleAdminLogs(reader analytics.Reader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := w.Header().Get("X-Request-Id")
		if reqID == "" {
			reqID = resolveRequestID(r.Header.Get("X-Request-Id"))
			w.Header().Set("X-Request-Id", reqID)
		}

		query, err := parseAdminLogsQuery(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			logAdminEvent(reqID, r.Method, "/admin/logs", http.StatusBadRequest, "", "", "", "invalid_request_error", "invalid_request")
			return
		}

		if reader == nil {
			writeError(w, http.StatusServiceUnavailable, "server_error", "storage_unavailable", "analytics storage is unavailable")
			logAdminEvent(reqID, r.Method, "/admin/logs", http.StatusServiceUnavailable, "", "", "", "server_error", "storage_unavailable")
			return
		}

		page, err := reader.ListLogs(r.Context(), query)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "server_error", "internal_error", "failed to query telemetry logs")
			logAdminEvent(reqID, r.Method, "/admin/logs", http.StatusInternalServerError, "", "", "", "server_error", "internal_error")
			return
		}

		writeJSON(w, http.StatusOK, page)
		logAdminEvent(reqID, r.Method, "/admin/logs", http.StatusOK, "", "", "", "", "")
	}
}

func parseAdminLogsQuery(r *http.Request) (analytics.LogsQuery, error) {
	v := r.URL.Query()
	out := analytics.LogsQuery{
		Limit:  analytics.DefaultLogsLimit,
		Offset: 0,
	}

	if raw := strings.TrimSpace(v.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > analytics.MaxLogsLimit {
			return analytics.LogsQuery{}, errInvalidParam("limit must be an integer between 1 and 200")
		}
		out.Limit = n
	}

	if raw := strings.TrimSpace(v.Get("offset")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > analytics.MaxLogsOffset {
			return analytics.LogsQuery{}, errInvalidParam("offset must be an integer between 0 and 100000")
		}
		out.Offset = n
	}

	checkLen := func(field, val string) (string, error) {
		trimmed := strings.TrimSpace(val)
		if len(trimmed) > analytics.MaxFilterFieldBytes {
			return "", errInvalidParam(field + " must not exceed 128 bytes")
		}
		return trimmed, nil
	}

	var err error
	if out.APIKeyID, err = checkLen("api_key_id", v.Get("api_key_id")); err != nil {
		return analytics.LogsQuery{}, err
	}
	if out.Provider, err = checkLen("provider", v.Get("provider")); err != nil {
		return analytics.LogsQuery{}, err
	}
	if out.Model, err = checkLen("model", v.Get("model")); err != nil {
		return analytics.LogsQuery{}, err
	}
	if out.RequestID, err = checkLen("request_id", v.Get("request_id")); err != nil {
		return analytics.LogsQuery{}, err
	}

	statusCode, statusClass, err := analytics.ParseStatusFilter(v.Get("status"))
	if err != nil {
		return analytics.LogsQuery{}, err
	}
	out.StatusCode = statusCode
	out.StatusClass = statusClass

	piiAction, err := analytics.ParsePIIActionFilter(v.Get("pii_action"))
	if err != nil {
		return analytics.LogsQuery{}, err
	}
	out.PIIAction = piiAction

	if raw := strings.TrimSpace(v.Get("from")); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return analytics.LogsQuery{}, errInvalidParam("from must be a valid RFC3339 timestamp")
		}
		utc := t.UTC()
		out.From = &utc
	}
	if raw := strings.TrimSpace(v.Get("to")); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return analytics.LogsQuery{}, errInvalidParam("to must be a valid RFC3339 timestamp")
		}
		utc := t.UTC()
		out.To = &utc
	}
	if out.From != nil && out.To != nil && out.To.Before(*out.From) {
		return analytics.LogsQuery{}, errInvalidParam("to must be greater than or equal to from")
	}

	return out, nil
}

type invalidParamError string

func (e invalidParamError) Error() string { return string(e) }

func errInvalidParam(msg string) error { return invalidParamError(msg) }

func handleAdminRoutes(catalog *RouteCatalog, inspector breaker.Inspector) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := w.Header().Get("X-Request-Id")
		if reqID == "" {
			reqID = resolveRequestID(r.Header.Get("X-Request-Id"))
			w.Header().Set("X-Request-Id", reqID)
		}

		cat := catalog
		if cat == nil {
			cat = &RouteCatalog{}
		}

		chain := make([]string, 0, len(cat.Targets))
		targets := make([]routeTargetWithBreaker, 0, len(cat.Targets))
		for i, t := range cat.Targets {
			sanitized := RouteTarget{
				Name:      t.Name,
				Type:      t.Type,
				Model:     t.Model,
				BaseURL:   SanitizeBaseURL(t.BaseURL),
				Priority:  t.Priority,
				HasAPIKey: t.HasAPIKey,
			}
			if sanitized.Priority <= 0 {
				sanitized.Priority = i + 1
			}
			chain = append(chain, sanitized.Name)

			snap := breaker.Snapshot{
				Provider:         sanitized.Name,
				State:            breaker.StateClosed,
				FailureThreshold: cat.CircuitBreakerConfig.FailureThreshold,
				CooldownMs:       cat.CircuitBreakerConfig.CooldownMs,
			}
			if inspector != nil {
				if live, err := inspector.Inspect(r.Context(), sanitized.Name); err == nil {
					snap = live
				} else {
					snap = live
					snap.Unavailable = true
				}
			}

			targets = append(targets, routeTargetWithBreaker{
				RouteTarget:    sanitized,
				CircuitBreaker: snap,
			})
		}

		resp := adminRoutesResponse{
			AttemptTimeoutMs:     cat.AttemptTimeoutMs,
			CircuitBreakerConfig: cat.CircuitBreakerConfig,
			Routes: []routeView{
				{
					ID:            "default",
					Pattern:       "*",
					FallbackChain: chain,
					Targets:       targets,
				},
			},
		}

		writeJSON(w, http.StatusOK, resp)
		logAdminEvent(reqID, r.Method, "/admin/routes", http.StatusOK, "", "", "", "", "")
	}
}
