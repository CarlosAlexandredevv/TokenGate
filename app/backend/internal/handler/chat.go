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
	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/CarlosAlexandredevv/TokenGate/internal/pii"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"github.com/CarlosAlexandredevv/TokenGate/internal/ratelimit"
	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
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
	return handleChatCompletionsWithTelemetry(exec, limiter, defaults, enforcer, budgetDefaults, defaultPIIPolicy, telemetry.NoopEmitter{})
}

func handleChatCompletionsWithTelemetry(exec *fallback.Executor, limiter ratelimit.Limiter, defaults ratelimit.Limits, enforcer budget.Enforcer, budgetDefaults budget.Defaults, defaultPIIPolicy string, emitter telemetry.Emitter) http.HandlerFunc {
	return handleChatCompletionsWithObs(exec, limiter, defaults, enforcer, budgetDefaults, defaultPIIPolicy, emitter, observability.Noop())
}

func handleChatCompletionsWithObs(exec *fallback.Executor, limiter ratelimit.Limiter, defaults ratelimit.Limits, enforcer budget.Enforcer, budgetDefaults budget.Defaults, defaultPIIPolicy string, emitter telemetry.Emitter, obs *observability.Provider) http.HandlerFunc {
	if emitter == nil {
		emitter = telemetry.NoopEmitter{}
	}
	if obs == nil {
		obs = observability.Noop()
	}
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
			emitTelemetryWithObs(r.Context(), obs, emitter, reqID, apikey.Record{}, "", "", false, http.StatusUnauthorized, telemetry.OutcomeAuthRejected, "authentication_error", "invalid_api_key", provider.Usage{}, "", 0, time.Since(start), nil, 0, 0, pii.Result{})
			return
		}

		req, err := decodeChatRequest(w, r)
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				lat := time.Since(start)
				writeError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", "request body exceeds 1 MiB limit")
				logChatRequest(reqID, keyRec, "", "", http.StatusRequestEntityTooLarge, lat, provider.Usage{}, 0, 0, "invalid_request_error", "request_too_large")
				emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, "", "", false, http.StatusRequestEntityTooLarge, telemetry.OutcomeInvalidRequest, "invalid_request_error", "request_too_large", provider.Usage{}, "", 0, lat, nil, 0, 0, pii.Result{})
				return
			}
			lat := time.Since(start)
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_json", err.Error())
			logChatRequest(reqID, keyRec, "", "", http.StatusBadRequest, lat, provider.Usage{}, 0, 0, "invalid_request_error", "invalid_json")
			emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, "", "", false, http.StatusBadRequest, telemetry.OutcomeInvalidRequest, "invalid_request_error", "invalid_json", provider.Usage{}, "", 0, lat, nil, 0, 0, pii.Result{})
			return
		}

		if err := validateChatRequest(&req); err != nil {
			lat := time.Since(start)
			writeError(w, http.StatusBadRequest, "invalid_request_error", "invalid_request", err.Error())
			logChatRequest(reqID, keyRec, "", req.Model, http.StatusBadRequest, lat, provider.Usage{}, 0, 0, "invalid_request_error", "invalid_request")
			emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, "", req.Model, req.Stream, http.StatusBadRequest, telemetry.OutcomeInvalidRequest, "invalid_request_error", "invalid_request", provider.Usage{}, "", 0, lat, nil, 0, 0, pii.Result{})
			return
		}

		if !apikey.AllowsModel(keyRec.AllowedModels, req.Model) {
			lat := time.Since(start)
			writeError(w, http.StatusForbidden, "permission_error", "model_not_allowed", "api key is not permitted to use the requested model")
			logChatRequest(reqID, keyRec, "", req.Model, http.StatusForbidden, lat, provider.Usage{}, 0, 0, "permission_error", "model_not_allowed")
			emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, "", req.Model, req.Stream, http.StatusForbidden, telemetry.OutcomeAuthRejected, "permission_error", "model_not_allowed", provider.Usage{}, "", 0, lat, nil, 0, 0, pii.Result{})
			return
		}

		effectivePIIPolicy := pii.EffectivePolicy(keyRec.PIIPolicy, defaultPIIPolicy)
		_, piiSpan := obs.Tracer().Start(r.Context(), "tokengate.pii")
		piiRes := pii.Evaluate(req.Messages, effectivePIIPolicy)
		piiSpan.SetAttributes(
			attribute.String("pii.policy", effectivePIIPolicy),
			attribute.String("pii.action", piiRes.Action),
			attribute.Int("pii.detection_count", piiRes.Count),
		)
		if len(piiRes.Types) > 0 {
			piiSpan.SetAttributes(attribute.StringSlice("pii.types", piiRes.Types))
			obs.Instruments().RecordPIIEvents(r.Context(), piiRes.Action, piiRes.Types)
		}
		setPIIHeaders(w.Header(), piiRes)
		if piiRes.Action == pii.ActionBlocked {
			piiSpan.SetStatus(codes.Error, "pii_detected")
			piiSpan.End()
			writeError(w, http.StatusUnprocessableEntity, "invalid_request_error", "pii_detected", "request blocked by pii guardrail: detected "+strings.Join(piiRes.Types, ", "))
			logPIIRejection(reqID, keyRec, req.Model, piiRes)
			emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, "", req.Model, req.Stream, http.StatusUnprocessableEntity, telemetry.OutcomePIIBlocked, "invalid_request_error", "pii_detected", provider.Usage{}, "", 0, time.Since(start), nil, 0, 0, piiRes)
			return
		}
		piiSpan.SetStatus(codes.Ok, "")
		piiSpan.End()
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
			rlCtx, rlSpan := obs.Tracer().Start(r.Context(), "tokengate.ratelimit")
			rlSpan.SetAttributes(attribute.Int("ratelimit.estimated_tokens", estTokens))
			var rlErr error
			rlDec, rlErr = limiter.Allow(rlCtx, keyRec.ID, limits, estTokens)
			if rlErr != nil {
				logRateLimitError(reqID, keyRec, "allow", rlErr)
				rlDec = ratelimit.Decision{Allowed: true, FailOpen: true}
				rlSpan.SetAttributes(
					attribute.Bool("ratelimit.allowed", true),
					attribute.Bool("ratelimit.fail_open", true),
				)
				rlSpan.SetStatus(codes.Ok, "fail_open")
				rlSpan.End()
			} else if !rlDec.Allowed {
				rlSpan.SetAttributes(
					attribute.Bool("ratelimit.allowed", false),
					attribute.Bool("ratelimit.fail_open", false),
					attribute.String("ratelimit.limited_by", rlDec.LimitedBy),
					attribute.Int("ratelimit.remaining_rpm", rlDec.RemainingRPM),
					attribute.Int("ratelimit.remaining_tpm", rlDec.RemainingTPM),
				)
				rlSpan.SetStatus(codes.Error, "rate_limit_exceeded")
				rlSpan.End()
				obs.Instruments().RecordRateLimitRejection(r.Context(), rlDec.LimitedBy, req.Model)
				setRateLimitHeaders(w.Header(), rlDec, rlDec.RemainingTPM)
				w.Header().Set("Retry-After", strconv.Itoa(max(1, rlDec.ResetSeconds)))
				writeError(w, http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded", "rate limit exceeded for "+rlDec.LimitedBy+" quota")
				logRateLimitRejection(reqID, keyRec, req.Model, rlDec, piiRes)
				emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, "", req.Model, req.Stream, http.StatusTooManyRequests, telemetry.OutcomeRateLimited, "rate_limit_error", "rate_limit_exceeded", provider.Usage{}, "", 0, time.Since(start), nil, 0, 0, piiRes)
				return
			} else {
				rlSpan.SetAttributes(
					attribute.Bool("ratelimit.allowed", true),
					attribute.Bool("ratelimit.fail_open", rlDec.FailOpen),
					attribute.Int("ratelimit.remaining_rpm", rlDec.RemainingRPM),
					attribute.Int("ratelimit.remaining_tpm", rlDec.RemainingTPM),
				)
				rlSpan.SetStatus(codes.Ok, "")
				rlSpan.End()
				if !rlDec.FailOpen {
					setRateLimitHeaders(w.Header(), rlDec, rlDec.RemainingTPM)
				}
			}
		}

		var (
			budgetDec      budget.Decision
			budgetEnforced bool
		)
		if enforcer != nil {
			effectiveBudget := budget.EffectiveBudget(keyRec.MonthlyBudgetMicroUSD, budgetDefaults.MonthlyBudgetMicroUSD)
			if effectiveBudget > 0 {
				budgetCtx, budgetSpan := obs.Tracer().Start(r.Context(), "tokengate.budget")
				price := enforcer.PriceFor(budgetCtx, req.Model)
				estCost := budget.CalculateCostMicroUSD(estTokens, 0, price)
				var bErr error
				budgetDec, bErr = enforcer.Reserve(budgetCtx, keyRec.ID, effectiveBudget, estCost)
				if bErr != nil {
					budgetSpan.SetAttributes(
						attribute.Bool("budget.enforced", true),
						attribute.Bool("budget.allowed", false),
						attribute.String("budget.error_code", "budget_unavailable"),
					)
					budgetSpan.SetStatus(codes.Error, "budget_unavailable")
					budgetSpan.End()
					obs.Instruments().RecordBudgetRejection(r.Context(), "budget_unavailable", req.Model)
					if limiter != nil && !rlDec.FailOpen && rlDec.ReservedTokens > 0 {
						reconcileTPM(r.Context(), w.Header(), limiter, reqID, keyRec, rlDec, -rlDec.ReservedTokens)
					}
					logBudgetError(reqID, keyRec, "reserve", bErr, piiRes)
					writeError(w, http.StatusServiceUnavailable, "server_error", "budget_unavailable", "budget service is unavailable")
					emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, "", req.Model, req.Stream, http.StatusServiceUnavailable, telemetry.OutcomeError, "server_error", "budget_unavailable", provider.Usage{}, "", 0, time.Since(start), nil, 0, 0, piiRes)
					return
				}
				setBudgetHeaders(w.Header(), budgetDec, budgetDec.SpentMicroUSD)
				if !budgetDec.Allowed {
					budgetSpan.SetAttributes(
						attribute.Bool("budget.enforced", true),
						attribute.Bool("budget.allowed", false),
						attribute.String("budget.error_code", "budget_exceeded"),
					)
					budgetSpan.SetStatus(codes.Error, "budget_exceeded")
					budgetSpan.End()
					obs.Instruments().RecordBudgetRejection(r.Context(), "budget_exceeded", req.Model)
					if limiter != nil && !rlDec.FailOpen && rlDec.ReservedTokens > 0 {
						reconcileTPM(r.Context(), w.Header(), limiter, reqID, keyRec, rlDec, -rlDec.ReservedTokens)
					}
					writeError(w, http.StatusPaymentRequired, "insufficient_quota", "budget_exceeded", "monthly budget exceeded")
					logBudgetRejection(reqID, keyRec, req.Model, budgetDec, piiRes)
					emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, "", req.Model, req.Stream, http.StatusPaymentRequired, telemetry.OutcomeBudgetExceeded, "insufficient_quota", "budget_exceeded", provider.Usage{}, "", 0, time.Since(start), nil, 0, 0, piiRes)
					return
				}
				budgetSpan.SetAttributes(
					attribute.Bool("budget.enforced", true),
					attribute.Bool("budget.allowed", true),
					attribute.Int64("budget.reserved_micro_usd", budgetDec.ReservedMicroUSD),
					attribute.Bool("budget.soft_limit_alert", budgetDec.SoftLimitTriggered),
				)
				budgetSpan.SetStatus(codes.Ok, "")
				budgetSpan.End()
				budgetEnforced = true
			}
		}

		if req.Stream {
			handleStreamingChat(w, r, start, reqID, keyRec, req, exec, limiter, rlDec, enforcer, budgetDec, budgetEnforced, estTokens, piiRes, emitter, obs)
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

			lat := time.Since(start)
			if errors.Is(err, fallback.ErrAllProvidersUnavailable) {
				writeError(w, http.StatusServiceUnavailable, "server_error", "all_providers_unavailable", "all upstream providers are unavailable")
				logChatRequest(reqID, keyRec, providerName, req.Model, http.StatusServiceUnavailable, lat, provider.Usage{}, fallbackCount, skippedOpen, "server_error", "all_providers_unavailable", piiRes)
				emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, providerName, req.Model, false, http.StatusServiceUnavailable, telemetry.OutcomeError, "server_error", "all_providers_unavailable", provider.Usage{}, "", 0, lat, nil, fallbackCount, skippedOpen, piiRes)
				return
			}
			if errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled) {
				logChatRequest(reqID, keyRec, providerName, req.Model, 0, lat, provider.Usage{}, fallbackCount, skippedOpen, "client_closed", "request_canceled", piiRes)
				emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, providerName, req.Model, false, 0, telemetry.OutcomeCanceled, "client_closed", "request_canceled", provider.Usage{}, "", 0, lat, nil, fallbackCount, skippedOpen, piiRes)
				return
			}
			if errors.Is(err, context.DeadlineExceeded) {
				writeError(w, http.StatusGatewayTimeout, "timeout_error", "upstream_timeout", "upstream provider timed out")
				logChatRequest(reqID, keyRec, providerName, req.Model, http.StatusGatewayTimeout, lat, provider.Usage{}, fallbackCount, skippedOpen, "timeout_error", "upstream_timeout", piiRes)
				emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, providerName, req.Model, false, http.StatusGatewayTimeout, telemetry.OutcomeError, "timeout_error", "upstream_timeout", provider.Usage{}, "", 0, lat, nil, fallbackCount, skippedOpen, piiRes)
				return
			}
			var provErr *provider.Error
			if errors.As(err, &provErr) {
				writeError(w, provErr.StatusCode, provErr.Type, provErr.Code, provErr.Message)
				logChatRequest(reqID, keyRec, providerName, req.Model, provErr.StatusCode, lat, provider.Usage{}, fallbackCount, skippedOpen, provErr.Type, provErr.Code, piiRes)
				emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, providerName, req.Model, false, provErr.StatusCode, telemetry.OutcomeError, provErr.Type, provErr.Code, provider.Usage{}, "", 0, lat, nil, fallbackCount, skippedOpen, piiRes)
				return
			}
			writeError(w, http.StatusBadGateway, "server_error", "upstream_error", "upstream provider error")
			logChatRequest(reqID, keyRec, providerName, req.Model, http.StatusBadGateway, lat, provider.Usage{}, fallbackCount, skippedOpen, "server_error", "upstream_error", piiRes)
			emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, providerName, req.Model, false, http.StatusBadGateway, telemetry.OutcomeError, "server_error", "upstream_error", provider.Usage{}, "", 0, lat, nil, fallbackCount, skippedOpen, piiRes)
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

		var costMicroUSD int64
		if enforcer != nil {
			u := res.Response.Usage
			if u.PromptTokens >= 0 && u.CompletionTokens >= 0 && (u.PromptTokens > 0 || u.CompletionTokens > 0) {
				model := strings.TrimSpace(res.Response.Model)
				if model == "" {
					model = req.Model
				}
				price := enforcer.PriceFor(r.Context(), model)
				costMicroUSD = budget.CalculateCostMicroUSD(u.PromptTokens, u.CompletionTokens, price)
			} else if budgetEnforced {
				costMicroUSD = budgetDec.ReservedMicroUSD
			}
		}
		if budgetEnforced {
			reconcileBudget(r.Context(), w.Header(), enforcer, reqID, keyRec, budgetDec, costMicroUSD)
		}

		w.Header().Set("X-Gateway-Provider", res.Provider)
		w.Header().Set("X-Gateway-Model", req.Model)
		w.Header().Set("X-Gateway-Fallback-Count", strconv.Itoa(res.FallbackCount))
		writeJSON(w, http.StatusOK, res.Response)
		lat := time.Since(start)
		logChatRequest(reqID, keyRec, res.Provider, req.Model, http.StatusOK, lat, res.Response.Usage, res.FallbackCount, res.SkippedOpenCount, "", "", piiRes)
		syncUsageSource := ""
		if _, hasUsage := resolveActualTokens(res.Response.Usage); hasUsage {
			syncUsageSource = "upstream"
		}
		emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, res.Provider, req.Model, false, http.StatusOK, telemetry.OutcomeSuccess, "", "", res.Response.Usage, syncUsageSource, costMicroUSD, lat, nil, res.FallbackCount, res.SkippedOpenCount, piiRes)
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
	emitter telemetry.Emitter,
	obs *observability.Provider,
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

		lat := time.Since(start)
		if errors.Is(err, fallback.ErrAllProvidersUnavailable) {
			writeError(w, http.StatusServiceUnavailable, "server_error", "all_providers_unavailable", "all upstream providers are unavailable")
			logStreamChatRequest(reqID, keyRec, providerName, req.Model, http.StatusServiceUnavailable, lat, 0, provider.Usage{}, "", fallbackCount, skippedOpen, "server_error", "all_providers_unavailable", piiRes)
			emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, providerName, req.Model, true, http.StatusServiceUnavailable, telemetry.OutcomeError, "server_error", "all_providers_unavailable", provider.Usage{}, "", 0, lat, nil, fallbackCount, skippedOpen, piiRes)
			return
		}
		if errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled) {
			logStreamChatRequest(reqID, keyRec, providerName, req.Model, 0, lat, 0, provider.Usage{}, "", fallbackCount, skippedOpen, "client_closed", "request_canceled", piiRes)
			emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, providerName, req.Model, true, 0, telemetry.OutcomeCanceled, "client_closed", "request_canceled", provider.Usage{}, "", 0, lat, nil, fallbackCount, skippedOpen, piiRes)
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			writeError(w, http.StatusGatewayTimeout, "timeout_error", "upstream_timeout", "upstream provider timed out")
			logStreamChatRequest(reqID, keyRec, providerName, req.Model, http.StatusGatewayTimeout, lat, 0, provider.Usage{}, "", fallbackCount, skippedOpen, "timeout_error", "upstream_timeout", piiRes)
			emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, providerName, req.Model, true, http.StatusGatewayTimeout, telemetry.OutcomeError, "timeout_error", "upstream_timeout", provider.Usage{}, "", 0, lat, nil, fallbackCount, skippedOpen, piiRes)
			return
		}
		var provErr *provider.Error
		if errors.As(err, &provErr) {
			writeError(w, provErr.StatusCode, provErr.Type, provErr.Code, provErr.Message)
			logStreamChatRequest(reqID, keyRec, providerName, req.Model, provErr.StatusCode, lat, 0, provider.Usage{}, "", fallbackCount, skippedOpen, provErr.Type, provErr.Code, piiRes)
			emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, providerName, req.Model, true, provErr.StatusCode, telemetry.OutcomeError, provErr.Type, provErr.Code, provider.Usage{}, "", 0, lat, nil, fallbackCount, skippedOpen, piiRes)
			return
		}
		writeError(w, http.StatusBadGateway, "server_error", "upstream_error", "upstream provider error")
		logStreamChatRequest(reqID, keyRec, providerName, req.Model, http.StatusBadGateway, lat, 0, provider.Usage{}, "", fallbackCount, skippedOpen, "server_error", "upstream_error", piiRes)
		emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, providerName, req.Model, true, http.StatusBadGateway, telemetry.OutcomeError, "server_error", "upstream_error", provider.Usage{}, "", 0, lat, nil, fallbackCount, skippedOpen, piiRes)
		return
	}

	ttft := time.Since(start)
	streamStart := time.Now()
	streamCtx, streamSpan := obs.Tracer().Start(r.Context(), "tokengate.stream")
	streamSpan.SetAttributes(
		attribute.String("provider.name", res.Provider),
		attribute.String("llm.model", req.Model),
		attribute.Int64("stream.ttft_ms", max(int64(0), ttft.Milliseconds())),
	)
	chunkCount := 0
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
		chunkCount++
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
			chunk, nextErr := res.Stream.Next(streamCtx)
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

	var streamCostMicroUSD int64
	if enforcer != nil && (budgetEnforced || finalUsage.PromptTokens > 0 || finalUsage.CompletionTokens > 0) {
		model := resolvedModel
		if model == "" {
			model = req.Model
		}
		priceCtx, priceCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 500*time.Millisecond)
		price := enforcer.PriceFor(priceCtx, model)
		priceCancel()
		streamCostMicroUSD = budget.CalculateCostMicroUSD(finalUsage.PromptTokens, finalUsage.CompletionTokens, price)
	}
	if budgetEnforced {
		reconcileBudget(r.Context(), nil, enforcer, reqID, keyRec, budgetDec, streamCostMicroUSD)
	}

	lat := time.Since(start)
	streamDur := time.Since(streamStart)
	streamOutcomeLabel := "success"
	switch outcome {
	case fallback.StreamOutcomeCanceled:
		streamOutcomeLabel = "canceled"
		streamSpan.SetStatus(codes.Error, "canceled")
	case fallback.StreamOutcomeFailure:
		streamOutcomeLabel = "failure"
		streamSpan.SetStatus(codes.Error, logErrCode)
	default:
		streamSpan.SetStatus(codes.Ok, "")
	}
	streamSpan.SetAttributes(
		attribute.Int("stream.chunk_count", chunkCount),
		attribute.Int64("stream.duration_ms", max(int64(0), streamDur.Milliseconds())),
		attribute.Int("llm.usage.prompt_tokens", finalUsage.PromptTokens),
		attribute.Int("llm.usage.completion_tokens", finalUsage.CompletionTokens),
		attribute.Int("llm.usage.total_tokens", finalUsage.TotalTokens),
		attribute.String("llm.usage.source", usageSource),
		attribute.String("stream.outcome", streamOutcomeLabel),
	)
	streamSpan.End()
	logStreamChatRequest(reqID, keyRec, res.Provider, req.Model, logStatus, lat, ttft, finalUsage, usageSource, res.FallbackCount, res.SkippedOpenCount, logErrType, logErrCode, piiRes)

	telOutcome := telemetry.OutcomeSuccess
	switch outcome {
	case fallback.StreamOutcomeCanceled:
		telOutcome = telemetry.OutcomeCanceled
	case fallback.StreamOutcomeFailure:
		telOutcome = telemetry.OutcomeError
	}
	ttftMS := max(int64(0), ttft.Milliseconds())
	emitTelemetryWithObs(r.Context(), obs, emitter, reqID, keyRec, res.Provider, req.Model, true, logStatus, telOutcome, logErrType, logErrCode, finalUsage, usageSource, streamCostMicroUSD, lat, &ttftMS, res.FallbackCount, res.SkippedOpenCount, piiRes)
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

func emitTelemetryWithObs(
	ctx context.Context,
	obs *observability.Provider,
	emitter telemetry.Emitter,
	reqID string,
	keyRec apikey.Record,
	providerName, model string,
	stream bool,
	status int,
	outcome string,
	errType, errCode string,
	usage provider.Usage,
	usageSource string,
	costMicroUSD int64,
	latency time.Duration,
	ttftMS *int64,
	fallbackCount, skippedOpenCount int,
	piiRes pii.Result,
) {
	totalTokens := usage.TotalTokens
	if totalTokens == 0 && (usage.PromptTokens > 0 || usage.CompletionTokens > 0) {
		totalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	if obs != nil {
		obs.Instruments().RecordRequest(ctx, providerName, model, max(0, status), stream, outcome, latency)
		obs.Instruments().RecordTokens(ctx, providerName, model, max(0, usage.PromptTokens), max(0, usage.CompletionTokens), max(0, totalTokens))
	}
	if emitter == nil {
		return
	}
	var traceParent string
	if obs != nil {
		carrier := propagation.MapCarrier{}
		obs.Propagator().Inject(ctx, carrier)
		traceParent = carrier["traceparent"]
	}
	var piiTypes []string
	if len(piiRes.Types) > 0 {
		piiTypes = make([]string, len(piiRes.Types))
		copy(piiTypes, piiRes.Types)
	}
	emitter.Emit(telemetry.Event{
		EventID:          telemetry.NewEventID(),
		RequestID:        reqID,
		Timestamp:        time.Now().UTC(),
		TenantID:         keyRec.TenantID,
		APIKeyID:         keyRec.ID,
		APIKeyPrefix:     keyRec.KeyPrefix,
		Model:            model,
		Provider:         providerName,
		Stream:           stream,
		StatusCode:       max(0, status),
		Outcome:          outcome,
		ErrorType:        errType,
		ErrorCode:        errCode,
		PromptTokens:     max(0, usage.PromptTokens),
		CompletionTokens: max(0, usage.CompletionTokens),
		TotalTokens:      max(0, totalTokens),
		UsageSource:      usageSource,
		CostMicroUSD:     max(int64(0), costMicroUSD),
		LatencyMS:        max(int64(0), latency.Milliseconds()),
		TTFTMS:           ttftMS,
		FallbackCount:    max(0, fallbackCount),
		SkippedOpenCount: max(0, skippedOpenCount),
		PIIAction:        piiRes.Action,
		PIIEntitiesCount: max(0, piiRes.Count),
		PIITypes:         piiTypes,
		TraceParent:      traceParent,
	})
}
