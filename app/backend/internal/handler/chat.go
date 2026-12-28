package handler

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/budget"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/pii"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit"
)

const (
	maxRequestBodyBytes = 1 << 20 // 1 MiB
	maxRequestIDLen     = 128
)

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`
}

func handleChatCompletions(exec *fallback.Executor) http.HandlerFunc {
	return handleChatCompletionsWithAllGovernance(exec, nil, ratelimit.Limits{}, nil, budget.Defaults{}, pii.PolicyOff)
}

func handleChatCompletionsWithRateLimiter(exec *fallback.Executor, limiter ratelimit.Limiter, defaults ratelimit.Limits) http.HandlerFunc {
	return handleChatCompletionsWithAllGovernance(exec, limiter, defaults, nil, budget.Defaults{}, pii.PolicyOff)
}

func handleChatCompletionsWithGovernance(exec *fallback.Executor, limiter ratelimit.Limiter, defaults ratelimit.Limits, enforcer budget.Enforcer, budgetDefaults budget.Defaults) http.HandlerFunc {
	return handleChatCompletionsWithAllGovernance(exec, limiter, defaults, enforcer, budgetDefaults, pii.PolicyOff)
}

func handleChatCompletionsWithAllGovernance(exec *fallback.Executor, limiter ratelimit.Limiter, defaults ratelimit.Limits, enforcer budget.Enforcer, budgetDefaults budget.Defaults, defaultPIIPolicy string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := w.Header().Get("X-Request-Id")
		if reqID == "" {
			reqID = resolveRequestID(r.Header.Get("X-Request-Id"))
			w.Header().Set("X-Request-Id", reqID)
		}

		keyRec, ok := apiKeyFromContext(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "authentication_error", "invalid_api_key", "missing api key context")
			logAuthRejection(reqID, http.StatusUnauthorized, "authentication_error", "invalid_api_key", apikey.Record{})
			return
		}

		req, err := decodeChatRequest(w, r)
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", "request body exceeds 1 MiB limit")
				logChatRequest(reqID, keyRec, "", "", http.StatusRequestEntityTooLarge, time.Since(start), provider.Usage{}, 0, 0, "invalid_request_error", "request_too_large")
				return
			}
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
			logChatRequest(reqID, keyRec, "", "", http.StatusBadRequest, time.Since(start), provider.Usage{}, 0, 0, "invalid_request_error", "invalid_json")
			return
		}

		if err := validateChatRequest(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			logChatRequest(reqID, keyRec, "", req.Model, http.StatusBadRequest, time.Since(start), provider.Usage{}, 0, 0, "invalid_request_error", "invalid_request")
			return
		}

		if !apikey.AllowsModel(keyRec.AllowedModels, req.Model) {
			writeError(w, http.StatusForbidden, "permission_error", "model_not_allowed", "api key is not permitted to use the requested model")
			logChatRequest(reqID, keyRec, "", req.Model, http.StatusForbidden, time.Since(start), provider.Usage{}, 0, 0, "permission_error", "model_not_allowed")
			return
		}

		piiRes := pii.Evaluate(req.Messages, pii.EffectivePolicy(keyRec.PIIPolicy, defaultPIIPolicy))
		setPIIHeaders(w.Header(), piiRes)
		if piiRes.Action == pii.ActionBlocked {
			writeError(w, http.StatusUnprocessableEntity, "invalid_request_error", "pii_detected", "request blocked by pii guardrail: detected "+strings.Join(piiRes.Types, ", "))
			logPIIRejection(reqID, keyRec, req.Model, piiRes)
			return
		}
		if piiRes.Action == pii.ActionRedacted {
			req.Messages = piiRes.Messages
		}

		var (
			rlDec     ratelimit.Decision
			estTokens int
		)
		if limiter != nil || enforcer != nil || req.Stream {
			estTokens = ratelimit.EstimatePromptTokens(req.Messages)
		}
		if limiter != nil {
			limits := ratelimit.EffectiveLimits(keyRec.RPMLimit, keyRec.TPMLimit, defaults)
			var rlErr error
			rlDec, rlErr = limiter.Allow(r.Context(), keyRec.ID, limits, estTokens)
			if rlErr != nil {
				logRateLimitError(reqID, keyRec, "allow", rlErr)
				rlDec = ratelimit.Decision{Allowed: true, FailOpen: true}
			} else if !rlDec.Allowed {
				setRateLimitHeaders(w.Header(), rlDec, rlDec.RemainingTPM)
				w.Header().Set("Retry-After", strconv.Itoa(max(1, rlDec.ResetSeconds)))
				writeError(w, http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded", "rate limit exceeded for "+rlDec.LimitedBy+" quota")
				logRateLimitRejection(reqID, keyRec, req.Model, rlDec, piiRes)
				return
			} else if !rlDec.FailOpen {
				setRateLimitHeaders(w.Header(), rlDec, rlDec.RemainingTPM)
			}
		}

		var (
			budgetDec      budget.Decision
			budgetEnforced bool
		)
		if enforcer != nil {
			effectiveBudget := budget.EffectiveBudget(keyRec.MonthlyBudgetMicroUSD, budgetDefaults.MonthlyBudgetMicroUSD)
			if effectiveBudget > 0 {
				price := enforcer.PriceFor(r.Context(), req.Model)
				estCost := budget.CalculateCostMicroUSD(estTokens, 0, price)
				var bErr error
				budgetDec, bErr = enforcer.Reserve(r.Context(), keyRec.ID, effectiveBudget, estCost)
				if bErr != nil {
					if limiter != nil && !rlDec.FailOpen && rlDec.ReservedTokens > 0 {
						reconcileTPM(r.Context(), w.Header(), limiter, reqID, keyRec, rlDec, -rlDec.ReservedTokens)
					}
					logBudgetError(reqID, keyRec, "reserve", bErr, piiRes)
					writeError(w, http.StatusServiceUnavailable, "server_error", "budget_unavailable", "budget service is unavailable")
					return
				}
				setBudgetHeaders(w.Header(), budgetDec, budgetDec.SpentMicroUSD)
				if !budgetDec.Allowed {
					if limiter != nil && !rlDec.FailOpen && rlDec.ReservedTokens > 0 {
						reconcileTPM(r.Context(), w.Header(), limiter, reqID, keyRec, rlDec, -rlDec.ReservedTokens)
					}
					writeError(w, http.StatusPaymentRequired, "insufficient_quota", "budget_exceeded", "monthly budget exceeded")
					logBudgetRejection(reqID, keyRec, req.Model, budgetDec, piiRes)
					return
				}
				budgetEnforced = true
			}
		}

		if req.Stream {
			handleStreamingChat(w, r, start, reqID, keyRec, req, exec, limiter, rlDec, enforcer, budgetDec, budgetEnforced, estTokens, piiRes)
			return
		}

		res, err := exec.Execute(r.Context(), req)
		if err != nil {
			if limiter != nil && !rlDec.FailOpen && rlDec.ReservedTokens > 0 {
				reconcileTPM(r.Context(), w.Header(), limiter, reqID, keyRec, rlDec, -rlDec.ReservedTokens)
			}
			if budgetEnforced {
				refundBudget(r.Context(), enforcer, reqID, keyRec, budgetDec)
			}
			providerName := ""
			fallbackCount := 0
			skippedOpen := 0
			var attemptErr *fallback.AttemptError
			if errors.As(err, &attemptErr) {
				providerName = attemptErr.Provider
				fallbackCount = attemptErr.FallbackCount
				skippedOpen = attemptErr.SkippedOpenCount
			}
			w.Header().Set("X-Gateway-Provider", providerName)
			w.Header().Set("X-Gateway-Model", req.Model)
			w.Header().Set("X-Gateway-Fallback-Count", strconv.Itoa(fallbackCount))

			if errors.Is(err, fallback.ErrAllProvidersUnavailable) {
				writeError(w, http.StatusServiceUnavailable, "server_error", "all_providers_unavailable", "all upstream providers are unavailable")
				logChatRequest(reqID, keyRec, providerName, req.Model, http.StatusServiceUnavailable, time.Since(start), provider.Usage{}, fallbackCount, skippedOpen, "server_error", "all_providers_unavailable", piiRes)
				return
			}
			if errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled) {
				logChatRequest(reqID, keyRec, providerName, req.Model, 0, time.Since(start), provider.Usage{}, fallbackCount, skippedOpen, "client_closed", "request_canceled", piiRes)
				return
			}
			if errors.Is(err, context.DeadlineExceeded) {
				writeError(w, http.StatusGatewayTimeout, "timeout_error", "upstream_timeout", "upstream provider timed out")
				logChatRequest(reqID, keyRec, providerName, req.Model, http.StatusGatewayTimeout, time.Since(start), provider.Usage{}, fallbackCount, skippedOpen, "timeout_error", "upstream_timeout", piiRes)
				return
			}
			var provErr *provider.Error
			if errors.As(err, &provErr) {
				writeError(w, provErr.StatusCode, provErr.Type, provErr.Code, provErr.Message)
				logChatRequest(reqID, keyRec, providerName, req.Model, provErr.StatusCode, time.Since(start), provider.Usage{}, fallbackCount, skippedOpen, provErr.Type, provErr.Code, piiRes)
				return
			}
			writeError(w, http.StatusBadGateway, "server_error", "upstream_error", "upstream provider error")
			logChatRequest(reqID, keyRec, providerName, req.Model, http.StatusBadGateway, time.Since(start), provider.Usage{}, fallbackCount, skippedOpen, "server_error", "upstream_error", piiRes)
			return
		}

		if limiter != nil && !rlDec.FailOpen {
			if actual, hasUsage := resolveActualTokens(res.Response.Usage); hasUsage {
				delta := actual - rlDec.ReservedTokens
				if delta != 0 {
					reconcileTPM(r.Context(), w.Header(), limiter, reqID, keyRec, rlDec, delta)
				}
			}
		}

		if budgetEnforced {
			actualCost := budgetDec.ReservedMicroUSD
			u := res.Response.Usage
			if u.PromptTokens >= 0 && u.CompletionTokens >= 0 && (u.PromptTokens > 0 || u.CompletionTokens > 0) {
				model := strings.TrimSpace(res.Response.Model)
				if model == "" {
					model = req.Model
				}
				price := enforcer.PriceFor(r.Context(), model)
				actualCost = budget.CalculateCostMicroUSD(u.PromptTokens, u.CompletionTokens, price)
			}
			reconcileBudget(r.Context(), w.Header(), enforcer, reqID, keyRec, budgetDec, actualCost)
		}

		w.Header().Set("X-Gateway-Provider", res.Provider)
		w.Header().Set("X-Gateway-Model", req.Model)
		w.Header().Set("X-Gateway-Fallback-Count", strconv.Itoa(res.FallbackCount))
		writeJSON(w, http.StatusOK, res.Response)
		logChatRequest(reqID, keyRec, res.Provider, req.Model, http.StatusOK, time.Since(start), res.Response.Usage, res.FallbackCount, res.SkippedOpenCount, "", "", piiRes)
	}
}

func decodeChatRequest(w http.ResponseWriter, r *http.Request) (provider.ChatRequest, error) {
	var req provider.ChatRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		return provider.ChatRequest{}, err
	}
	return req, nil
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)

	if err := dec.Decode(dst); err != nil {
		return err
	}

	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err != nil {
			return err
		}
		return errors.New("request body must contain a single JSON object")
	}

	return nil
}

func validateChatRequest(req *provider.ChatRequest) error {
	req.Model = strings.TrimSpace(req.Model)
	if req.Model == "" {
		return errors.New("model is required")
	}
	if !req.Stream && req.StreamOptions != nil {
		return errors.New("stream_options is only allowed when stream is true")
	}
	if len(req.Messages) == 0 {
		return errors.New("messages must contain at least one item")
	}

	for _, msg := range req.Messages {
		switch msg.Role {
		case "system", "user", "assistant":
		default:
			return errors.New("message role must be one of system, user, assistant")
		}
		if strings.TrimSpace(msg.Content) == "" {
			return errors.New("message content must not be empty")
		}
	}

	return nil
}

func resolveRequestID(raw string) string {
	candidate := strings.TrimSpace(raw)
	if len(candidate) > 0 && len(candidate) <= maxRequestIDLen && isSafeRequestID(candidate) {
		return candidate
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func isSafeRequestID(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, errType, code, message string) {
	writeJSON(w, status, errorEnvelope{
		Error: errorBody{
			Message: message,
			Type:    errType,
			Code:    code,
		},
	})
}

func setRateLimitHeaders(h http.Header, dec ratelimit.Decision, remainingTPM int) {
	reset := strconv.Itoa(max(1, dec.ResetSeconds)) + "s"
	h.Set("X-RateLimit-Limit-Requests", strconv.Itoa(dec.LimitRPM))
	h.Set("X-RateLimit-Remaining-Requests", strconv.Itoa(max(0, dec.RemainingRPM)))
	h.Set("X-RateLimit-Reset-Requests", reset)
	h.Set("X-RateLimit-Limit-Tokens", strconv.Itoa(dec.LimitTPM))
	h.Set("X-RateLimit-Remaining-Tokens", strconv.Itoa(max(0, remainingTPM)))
	h.Set("X-RateLimit-Reset-Tokens", reset)
}

func setBudgetHeaders(h http.Header, dec budget.Decision, spentMicroUSD int64) {
	rem := max(int64(0), dec.LimitMicroUSD-spentMicroUSD)
	h.Set("X-Budget-Limit-Micro-USD", strconv.FormatInt(dec.LimitMicroUSD, 10))
	h.Set("X-Budget-Remaining-Micro-USD", strconv.FormatInt(rem, 10))
	h.Set("X-Budget-Billing-Month", dec.BillingMonth)
}

func setPIIHeaders(h http.Header, res pii.Result) {
	h.Set("X-Gateway-PII-Action", res.Action)
	h.Set("X-Gateway-PII-Count", strconv.Itoa(res.Count))
}

func appendPIIAttrs(attrs []any, res pii.Result) []any {
	if !res.Evaluated {
		return attrs
	}
	attrs = append(attrs, "pii_action", res.Action, "pii_count", res.Count)
	if res.Count > 0 && len(res.Types) > 0 {
		attrs = append(attrs, "pii_types", res.Types)
	}
	return attrs
}

func logPIIRejection(reqID string, keyRec apikey.Record, model string, res pii.Result) {
	attrs := []any{
		"request_id", reqID,
		"tenant_id", keyRec.TenantID,
		"key_id", keyRec.ID,
		"key_prefix", keyRec.KeyPrefix,
		"model", model,
		"status", http.StatusUnprocessableEntity,
		"error_type", "invalid_request_error",
		"error_code", "pii_detected",
	}
	attrs = appendPIIAttrs(attrs, res)
	slog.Default().Warn("chat request pii blocked", attrs...)
}

func logBudgetRejection(reqID string, keyRec apikey.Record, model string, dec budget.Decision, piiRes ...pii.Result) {
	attrs := []any{
		"request_id", reqID,
		"tenant_id", keyRec.TenantID,
		"key_id", keyRec.ID,
		"key_prefix", keyRec.KeyPrefix,
		"model", model,
		"billing_month", dec.BillingMonth,
		"spent_micro_usd", dec.SpentMicroUSD,
		"budget_micro_usd", dec.LimitMicroUSD,
	}
	if len(piiRes) > 0 {
		attrs = appendPIIAttrs(attrs, piiRes[0])
	}
	slog.Default().Warn("chat request budget exceeded", attrs...)
}

func logBudgetError(reqID string, keyRec apikey.Record, op string, err error, piiRes ...pii.Result) {
	attrs := []any{
		"request_id", reqID,
		"tenant_id", keyRec.TenantID,
		"key_id", keyRec.ID,
		"key_prefix", keyRec.KeyPrefix,
		"op", op,
		"error", err,
	}
	if len(piiRes) > 0 {
		attrs = appendPIIAttrs(attrs, piiRes[0])
	}
	slog.Default().Error("budget enforcer error", attrs...)
}

func refundBudget(reqCtx context.Context, enforcer budget.Enforcer, reqID string, keyRec apikey.Record, dec budget.Decision) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), 500*time.Millisecond)
	defer cancel()

	if _, err := enforcer.Refund(rctx, keyRec.ID, dec); err != nil {
		logBudgetError(reqID, keyRec, "refund", err)
	}
}

func reconcileBudget(reqCtx context.Context, h http.Header, enforcer budget.Enforcer, reqID string, keyRec apikey.Record, dec budget.Decision, actualCost int64) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), 2*time.Second)
	defer cancel()

	rec, err := enforcer.Reconcile(rctx, keyRec.ID, dec, actualCost)
	if rec.OK && h != nil {
		rem := max(int64(0), dec.LimitMicroUSD-rec.SpentMicroUSD)
		h.Set("X-Budget-Remaining-Micro-USD", strconv.FormatInt(rem, 10))
	}
	if rec.SoftLimitTriggered {
		spent := rec.SpentMicroUSD
		if !rec.OK {
			spent = dec.SpentMicroUSD
		}
		if h != nil {
			h.Set("X-Budget-Warning", "soft_limit_reached")
		}
		slog.Default().Warn("budget_soft_limit_reached",
			"request_id", reqID,
			"tenant_id", keyRec.TenantID,
			"key_id", keyRec.ID,
			"key_prefix", keyRec.KeyPrefix,
			"billing_month", dec.BillingMonth,
			"spent_micro_usd", spent,
			"budget_micro_usd", dec.LimitMicroUSD,
		)
	}
	if err != nil {
		logBudgetError(reqID, keyRec, "reconcile", err)
	}
}

func logRateLimitRejection(reqID string, keyRec apikey.Record, model string, dec ratelimit.Decision, piiRes ...pii.Result) {
	attrs := []any{
		"request_id", reqID,
		"tenant_id", keyRec.TenantID,
		"key_id", keyRec.ID,
		"key_prefix", keyRec.KeyPrefix,
		"model", model,
		"limit_dimension", dec.LimitedBy,
		"retry_after_sec", max(1, dec.ResetSeconds),
	}
	if len(piiRes) > 0 {
		attrs = appendPIIAttrs(attrs, piiRes[0])
	}
	slog.Default().Warn("chat request rate limited", attrs...)
}

func logRateLimitError(reqID string, keyRec apikey.Record, op string, err error) {
	slog.Default().Error("rate limiter redis error; continuing fail-open",
		"request_id", reqID,
		"tenant_id", keyRec.TenantID,
		"key_id", keyRec.ID,
		"key_prefix", keyRec.KeyPrefix,
		"op", op,
		"error", err,
	)
}

func resolveActualTokens(usage provider.Usage) (int, bool) {
	if usage.TotalTokens > 0 {
		return usage.TotalTokens, true
	}
	if sum := usage.PromptTokens + usage.CompletionTokens; sum > 0 {
		return sum, true
	}
	return 0, false
}

func reconcileTPM(reqCtx context.Context, h http.Header, limiter ratelimit.Limiter, reqID string, keyRec apikey.Record, dec ratelimit.Decision, delta int) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), 500*time.Millisecond)
	defer cancel()

	rem, ok, err := limiter.Reconcile(rctx, keyRec.ID, dec.WindowID, delta, dec.LimitTPM)
	if err != nil {
		logRateLimitError(reqID, keyRec, "reconcile", err)
		return
	}
	if ok && h != nil {
		h.Set("X-RateLimit-Remaining-Tokens", strconv.Itoa(max(0, rem)))
	}
}

func logChatRequest(reqID string, keyRec apikey.Record, providerName, model string, status int, latency time.Duration, usage provider.Usage, fallbackCount, skippedOpenCount int, errType, errCode string, piiRes ...pii.Result) {
	attrs := []any{
		"request_id", reqID,
		"provider", providerName,
		"model", model,
		"status", status,
		"latency_ms", latency.Milliseconds(),
		"prompt_tokens", usage.PromptTokens,
		"completion_tokens", usage.CompletionTokens,
		"fallback_count", fallbackCount,
		"skipped_open_count", skippedOpenCount,
	}
	if keyRec.ID != "" {
		attrs = append(attrs, "tenant_id", keyRec.TenantID, "key_id", keyRec.ID, "key_prefix", keyRec.KeyPrefix)
	}
	if len(piiRes) > 0 {
		attrs = appendPIIAttrs(attrs, piiRes[0])
	}
	if errType != "" {
		attrs = append(attrs, "error_type", errType, "error_code", errCode)
	}
	if status >= 500 {
		slog.Default().Error("chat completion failed", attrs...)
		return
	}
	slog.Default().Info("chat completion handled", attrs...)
}

func handleStreamingChat(
	w http.ResponseWriter,
	r *http.Request,
	start time.Time,
	reqID string,
	keyRec apikey.Record,
	req provider.ChatRequest,
	exec *fallback.Executor,
	limiter ratelimit.Limiter,
	rlDec ratelimit.Decision,
	enforcer budget.Enforcer,
	budgetDec budget.Decision,
	budgetEnforced bool,
	estTokens int,
	piiRes pii.Result,
) {
	res, err := exec.ExecuteStream(r.Context(), req)
	if err != nil {
		if limiter != nil && !rlDec.FailOpen && rlDec.ReservedTokens > 0 {
			reconcileTPM(r.Context(), w.Header(), limiter, reqID, keyRec, rlDec, -rlDec.ReservedTokens)
		}
		if budgetEnforced {
			refundBudget(r.Context(), enforcer, reqID, keyRec, budgetDec)
		}
		providerName := ""
		fallbackCount := 0
		skippedOpen := 0
		var attemptErr *fallback.AttemptError
		if errors.As(err, &attemptErr) {
			providerName = attemptErr.Provider
			fallbackCount = attemptErr.FallbackCount
			skippedOpen = attemptErr.SkippedOpenCount
		}
		w.Header().Set("X-Gateway-Provider", providerName)
		w.Header().Set("X-Gateway-Model", req.Model)
		w.Header().Set("X-Gateway-Fallback-Count", strconv.Itoa(fallbackCount))

		if errors.Is(err, fallback.ErrAllProvidersUnavailable) {
			writeError(w, http.StatusServiceUnavailable, "server_error", "all_providers_unavailable", "all upstream providers are unavailable")
			logStreamChatRequest(reqID, keyRec, providerName, req.Model, http.StatusServiceUnavailable, time.Since(start), 0, provider.Usage{}, "", fallbackCount, skippedOpen, "server_error", "all_providers_unavailable", piiRes)
			return
		}
		if errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled) {
			logStreamChatRequest(reqID, keyRec, providerName, req.Model, 0, time.Since(start), 0, provider.Usage{}, "", fallbackCount, skippedOpen, "client_closed", "request_canceled", piiRes)
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			writeError(w, http.StatusGatewayTimeout, "timeout_error", "upstream_timeout", "upstream provider timed out")
			logStreamChatRequest(reqID, keyRec, providerName, req.Model, http.StatusGatewayTimeout, time.Since(start), 0, provider.Usage{}, "", fallbackCount, skippedOpen, "timeout_error", "upstream_timeout", piiRes)
			return
		}
		var provErr *provider.Error
		if errors.As(err, &provErr) {
			writeError(w, provErr.StatusCode, provErr.Type, provErr.Code, provErr.Message)
			logStreamChatRequest(reqID, keyRec, providerName, req.Model, provErr.StatusCode, time.Since(start), 0, provider.Usage{}, "", fallbackCount, skippedOpen, provErr.Type, provErr.Code, piiRes)
			return
		}
		writeError(w, http.StatusBadGateway, "server_error", "upstream_error", "upstream provider error")
		logStreamChatRequest(reqID, keyRec, providerName, req.Model, http.StatusBadGateway, time.Since(start), 0, provider.Usage{}, "", fallbackCount, skippedOpen, "server_error", "upstream_error", piiRes)
		return
	}

	ttft := time.Since(start)
	defer res.Finish(fallback.StreamOutcomeCanceled)

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Gateway-Provider", res.Provider)
	w.Header().Set("X-Gateway-Model", req.Model)
	w.Header().Set("X-Gateway-Fallback-Count", strconv.Itoa(res.FallbackCount))
	w.WriteHeader(http.StatusOK)

	clientWantsUsage := req.StreamOptions != nil && req.StreamOptions.IncludeUsage
	var (
		completionBuf strings.Builder
		upstreamUsage *provider.Usage
		resolvedModel string
		outcome       = fallback.StreamOutcomeSuccess
		logStatus     = http.StatusOK
		logErrType    string
		logErrCode    string
	)

	writeChunk := func(chunk provider.StreamChunk) error {
		if m := strings.TrimSpace(chunk.Model); m != "" {
			resolvedModel = m
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.Content != "" {
				completionBuf.WriteString(ch.Delta.Content)
			}
		}
		if chunk.Usage != nil {
			u := *chunk.Usage
			upstreamUsage = &u
		}

		out := chunk
		if !clientWantsUsage {
			if len(out.Choices) == 0 && out.Usage != nil {
				return nil
			}
			if out.Usage != nil {
				out.Usage = nil
			}
		}

		payload, mErr := json.Marshal(out)
		if mErr != nil {
			return mErr
		}
		if _, wErr := w.Write([]byte("data: ")); wErr != nil {
			return wErr
		}
		if _, wErr := w.Write(payload); wErr != nil {
			return wErr
		}
		if _, wErr := w.Write([]byte("\n\n")); wErr != nil {
			return wErr
		}
		_ = rc.Flush()
		return nil
	}

	if wErr := writeChunk(res.FirstChunk); wErr != nil {
		outcome = fallback.StreamOutcomeCanceled
		logStatus = 0
		logErrType = "client_closed"
		logErrCode = "request_canceled"
	} else {
		for {
			chunk, nextErr := res.Stream.Next(r.Context())
			if nextErr == nil {
				if wErr := writeChunk(chunk); wErr != nil {
					outcome = fallback.StreamOutcomeCanceled
					logStatus = 0
					logErrType = "client_closed"
					logErrCode = "request_canceled"
					break
				}
				continue
			}

			if errors.Is(nextErr, io.EOF) {
				if _, wErr := w.Write([]byte("data: [DONE]\n\n")); wErr != nil {
					outcome = fallback.StreamOutcomeCanceled
					logStatus = 0
					logErrType = "client_closed"
					logErrCode = "request_canceled"
					break
				}
				_ = rc.Flush()
				outcome = fallback.StreamOutcomeSuccess
				break
			}

			if errors.Is(r.Context().Err(), context.Canceled) || errors.Is(nextErr, context.Canceled) {
				outcome = fallback.StreamOutcomeCanceled
				logStatus = 0
				logErrType = "client_closed"
				logErrCode = "request_canceled"
				break
			}

			outcome = fallback.StreamOutcomeFailure
			logErrType = "server_error"
			logErrCode = "stream_error"
			errMsg := "upstream stream failed"
			var provErr *provider.Error
			if errors.As(nextErr, &provErr) {
				if provErr.Type != "" {
					logErrType = provErr.Type
				}
				if provErr.Code != "" {
					logErrCode = provErr.Code
				}
				if provErr.Message != "" {
					errMsg = provErr.Message
				}
			}
			writeSSEError(w, rc, logErrType, logErrCode, errMsg)
			break
		}
	}

	res.Finish(outcome)

	finalUsage, usageSource := resolveStreamUsage(upstreamUsage, estTokens, completionBuf.String())

	if limiter != nil && !rlDec.FailOpen {
		delta := finalUsage.TotalTokens - rlDec.ReservedTokens
		if delta != 0 {
			reconcileTPM(r.Context(), nil, limiter, reqID, keyRec, rlDec, delta)
		}
	}

	if budgetEnforced {
		model := resolvedModel
		if model == "" {
			model = req.Model
		}
		priceCtx, priceCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 500*time.Millisecond)
		price := enforcer.PriceFor(priceCtx, model)
		priceCancel()
		actualCost := budget.CalculateCostMicroUSD(finalUsage.PromptTokens, finalUsage.CompletionTokens, price)
		reconcileBudget(r.Context(), nil, enforcer, reqID, keyRec, budgetDec, actualCost)
	}

	logStreamChatRequest(reqID, keyRec, res.Provider, req.Model, logStatus, time.Since(start), ttft, finalUsage, usageSource, res.FallbackCount, res.SkippedOpenCount, logErrType, logErrCode, piiRes)
}

func writeSSEError(w http.ResponseWriter, rc *http.ResponseController, errType, code, message string) {
	payload, err := json.Marshal(errorEnvelope{
		Error: errorBody{
			Message: message,
			Type:    errType,
			Code:    code,
		},
	})
	if err != nil {
		return
	}
	_, _ = w.Write([]byte("event: error\ndata: "))
	_, _ = w.Write(payload)
	_, _ = w.Write([]byte("\n\n"))
	_ = rc.Flush()
}

func resolveStreamUsage(upstream *provider.Usage, estPromptTokens int, completionText string) (provider.Usage, string) {
	if upstream != nil {
		pt := max(0, upstream.PromptTokens)
		ct := max(0, upstream.CompletionTokens)
		tt := max(0, upstream.TotalTokens)
		if pt > 0 || ct > 0 || tt > 0 {
			if tt == 0 {
				tt = pt + ct
			}
			return provider.Usage{
				PromptTokens:     pt,
				CompletionTokens: ct,
				TotalTokens:      tt,
			}, "upstream"
		}
	}

	pt := max(0, estPromptTokens)
	ct := estimateCompletionTokens(completionText)
	return provider.Usage{
		PromptTokens:     pt,
		CompletionTokens: ct,
		TotalTokens:      pt + ct,
	}, "estimated"
}

func estimateCompletionTokens(text string) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	return (len(trimmed) + 3) / 4
}

func logStreamChatRequest(
	reqID string,
	keyRec apikey.Record,
	providerName, model string,
	status int,
	latency, ttft time.Duration,
	usage provider.Usage,
	usageSource string,
	fallbackCount, skippedOpenCount int,
	errType, errCode string,
	piiRes pii.Result,
) {
	attrs := []any{
		"request_id", reqID,
		"stream", true,
		"provider", providerName,
		"model", model,
		"status", status,
		"latency_ms", latency.Milliseconds(),
		"ttft_ms", ttft.Milliseconds(),
		"prompt_tokens", usage.PromptTokens,
		"completion_tokens", usage.CompletionTokens,
		"fallback_count", fallbackCount,
		"skipped_open_count", skippedOpenCount,
	}
	if usageSource != "" {
		attrs = append(attrs, "usage_source", usageSource)
	}
	if keyRec.ID != "" {
		attrs = append(attrs, "tenant_id", keyRec.TenantID, "key_id", keyRec.ID, "key_prefix", keyRec.KeyPrefix)
	}
	attrs = appendPIIAttrs(attrs, piiRes)
	if errType != "" {
		attrs = append(attrs, "error_type", errType, "error_code", errCode)
	}
	if status >= 500 || (errType == "server_error" && errCode != "") {
		slog.Default().Error("chat completion stream failed", attrs...)
		return
	}
	slog.Default().Info("chat completion stream handled", attrs...)
}
