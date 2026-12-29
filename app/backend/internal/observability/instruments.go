package observability

import (
	"context"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Instruments holds all OpenTelemetry metric instruments for TokenGate gateway and worker.
// All recording helpers accept strictly bounded, non-PII, non-secret metadata attributes.
type Instruments struct {
	requestsTotal             metric.Int64Counter
	requestDuration           metric.Float64Histogram
	upstreamDuration          metric.Float64Histogram
	tokensTotal               metric.Int64Counter
	fallbacksTotal            metric.Int64Counter
	rateLimitRejectionsTotal  metric.Int64Counter
	budgetRejectionsTotal     metric.Int64Counter
	piiEventsTotal            metric.Int64Counter
	circuitBreakerTransitions metric.Int64Counter
	circuitBreakerState       metric.Int64Gauge

	workerEventsConsumed  metric.Int64Counter
	workerEventsPersisted metric.Int64Counter
	workerEventsDLQ       metric.Int64Counter
	workerBatchFlushDur   metric.Float64Histogram
	workerDBErrors        metric.Int64Counter
	workerRetries         metric.Int64Counter
}

func newInstruments(meter metric.Meter) (*Instruments, error) {
	requestsTotal, err := meter.Int64Counter(
		"tokengate.requests.total",
		metric.WithDescription("Total number of chat completion requests handled by TokenGate"),
		metric.WithUnit("{request}"),
	)
	if err != nil {
		return nil, err
	}

	requestDuration, err := meter.Float64Histogram(
		"tokengate.request.duration",
		metric.WithDescription("End-to-end gateway latency for chat completion requests"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, err
	}

	upstreamDuration, err := meter.Float64Histogram(
		"tokengate.upstream.duration",
		metric.WithDescription("Upstream provider attempt duration"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, err
	}

	tokensTotal, err := meter.Int64Counter(
		"tokengate.tokens.total",
		metric.WithDescription("Total LLM tokens consumed by provider, model, and token type"),
		metric.WithUnit("{token}"),
	)
	if err != nil {
		return nil, err
	}

	fallbacksTotal, err := meter.Int64Counter(
		"tokengate.fallbacks.total",
		metric.WithDescription("Total provider fallback transitions"),
		metric.WithUnit("{fallback}"),
	)
	if err != nil {
		return nil, err
	}

	rateLimitRejectionsTotal, err := meter.Int64Counter(
		"tokengate.ratelimit.rejections.total",
		metric.WithDescription("Total requests rejected by RPM or TPM rate limits"),
		metric.WithUnit("{rejection}"),
	)
	if err != nil {
		return nil, err
	}

	budgetRejectionsTotal, err := meter.Int64Counter(
		"tokengate.budget.rejections.total",
		metric.WithDescription("Total requests rejected or unavailable due to budget enforcement"),
		metric.WithUnit("{rejection}"),
	)
	if err != nil {
		return nil, err
	}

	piiEventsTotal, err := meter.Int64Counter(
		"tokengate.pii.events.total",
		metric.WithDescription("Total PII guardrail detections by action and category"),
		metric.WithUnit("{event}"),
	)
	if err != nil {
		return nil, err
	}

	circuitBreakerTransitions, err := meter.Int64Counter(
		"tokengate.circuit_breaker.transitions.total",
		metric.WithDescription("Total circuit breaker state transitions by provider"),
		metric.WithUnit("{transition}"),
	)
	if err != nil {
		return nil, err
	}

	circuitBreakerState, err := meter.Int64Gauge(
		"tokengate.circuit_breaker.state",
		metric.WithDescription("Current circuit breaker state per provider (0=closed, 1=half-open, 2=open)"),
		metric.WithUnit("{state}"),
	)
	if err != nil {
		return nil, err
	}

	workerEventsConsumed, err := meter.Int64Counter(
		"tokengate.worker.events.consumed.total",
		metric.WithDescription("Total telemetry events read by the worker"),
		metric.WithUnit("{event}"),
	)
	if err != nil {
		return nil, err
	}

	workerEventsPersisted, err := meter.Int64Counter(
		"tokengate.worker.events.persisted.total",
		metric.WithDescription("Total telemetry events persisted to PostgreSQL by the worker"),
		metric.WithUnit("{event}"),
	)
	if err != nil {
		return nil, err
	}

	workerEventsDLQ, err := meter.Int64Counter(
		"tokengate.worker.events.dlq.total",
		metric.WithDescription("Total telemetry events routed to the dead-letter queue"),
		metric.WithUnit("{event}"),
	)
	if err != nil {
		return nil, err
	}

	workerBatchFlushDur, err := meter.Float64Histogram(
		"tokengate.worker.batch.flush.duration",
		metric.WithDescription("Duration of telemetry worker batch flushes to PostgreSQL"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, err
	}

	workerDBErrors, err := meter.Int64Counter(
		"tokengate.worker.db.errors.total",
		metric.WithDescription("Total telemetry worker PostgreSQL batch insert errors"),
		metric.WithUnit("{error}"),
	)
	if err != nil {
		return nil, err
	}

	workerRetries, err := meter.Int64Counter(
		"tokengate.worker.retries.total",
		metric.WithDescription("Total telemetry worker entry retry attempts"),
		metric.WithUnit("{retry}"),
	)
	if err != nil {
		return nil, err
	}

	return &Instruments{
		requestsTotal:             requestsTotal,
		requestDuration:           requestDuration,
		upstreamDuration:          upstreamDuration,
		tokensTotal:               tokensTotal,
		fallbacksTotal:            fallbacksTotal,
		rateLimitRejectionsTotal:  rateLimitRejectionsTotal,
		budgetRejectionsTotal:     budgetRejectionsTotal,
		piiEventsTotal:            piiEventsTotal,
		circuitBreakerTransitions: circuitBreakerTransitions,
		circuitBreakerState:       circuitBreakerState,
		workerEventsConsumed:      workerEventsConsumed,
		workerEventsPersisted:     workerEventsPersisted,
		workerEventsDLQ:           workerEventsDLQ,
		workerBatchFlushDur:       workerBatchFlushDur,
		workerDBErrors:            workerDBErrors,
		workerRetries:             workerRetries,
	}, nil
}

// StatusClass classifies an HTTP status code into a bounded cardinality label.
func StatusClass(status int) string {
	switch {
	case status >= 200 && status < 300:
		return "2xx"
	case status >= 300 && status < 400:
		return "3xx"
	case status >= 400 && status < 500:
		return "4xx"
	case status >= 500:
		return "5xx"
	default:
		return "canceled"
	}
}

// CircuitStateValue maps a circuit breaker state string to an integer gauge value.
func CircuitStateValue(state string) int64 {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "half-open":
		return 1
	case "open":
		return 2
	default:
		return 0
	}
}

// RecordRequest records gateway request count and end-to-end latency.
func (i *Instruments) RecordRequest(ctx context.Context, providerName, model string, statusCode int, streaming bool, outcome string, duration time.Duration) {
	if i == nil {
		return
	}
	sc := StatusClass(statusCode)
	i.requestsTotal.Add(ctx, 1, metric.WithAttributes(
		attribute.String("provider", providerName),
		attribute.String("model", model),
		attribute.Int("status_code", statusCode),
		attribute.String("status_class", sc),
		attribute.Bool("streaming", streaming),
		attribute.String("outcome", outcome),
	))
	i.requestDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
		attribute.String("provider", providerName),
		attribute.String("model", model),
		attribute.String("status_class", sc),
		attribute.Bool("streaming", streaming),
	))
}

// RecordUpstreamAttempt records the duration of a single upstream provider attempt.
func (i *Instruments) RecordUpstreamAttempt(ctx context.Context, providerName, model string, streaming bool, outcome string, duration time.Duration) {
	if i == nil {
		return
	}
	i.upstreamDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
		attribute.String("provider", providerName),
		attribute.String("model", model),
		attribute.Bool("streaming", streaming),
		attribute.String("outcome", outcome),
	))
}

// RecordTokens records prompt, completion, and total token counts when positive.
func (i *Instruments) RecordTokens(ctx context.Context, providerName, model string, promptTokens, completionTokens, totalTokens int) {
	if i == nil {
		return
	}
	if promptTokens > 0 {
		i.tokensTotal.Add(ctx, int64(promptTokens), metric.WithAttributes(
			attribute.String("provider", providerName),
			attribute.String("model", model),
			attribute.String("token_type", "prompt"),
		))
	}
	if completionTokens > 0 {
		i.tokensTotal.Add(ctx, int64(completionTokens), metric.WithAttributes(
			attribute.String("provider", providerName),
			attribute.String("model", model),
			attribute.String("token_type", "completion"),
		))
	}
	if totalTokens > 0 {
		i.tokensTotal.Add(ctx, int64(totalTokens), metric.WithAttributes(
			attribute.String("provider", providerName),
			attribute.String("model", model),
			attribute.String("token_type", "total"),
		))
	}
}

// RecordFallback records a provider fallback transition.
func (i *Instruments) RecordFallback(ctx context.Context, fromProvider, toProvider, reason string) {
	if i == nil {
		return
	}
	i.fallbacksTotal.Add(ctx, 1, metric.WithAttributes(
		attribute.String("from_provider", fromProvider),
		attribute.String("to_provider", toProvider),
		attribute.String("reason", reason),
	))
}

// RecordRateLimitRejection records an RPM or TPM rate limit rejection.
func (i *Instruments) RecordRateLimitRejection(ctx context.Context, limitedBy, model string) {
	if i == nil {
		return
	}
	i.rateLimitRejectionsTotal.Add(ctx, 1, metric.WithAttributes(
		attribute.String("limited_by", limitedBy),
		attribute.String("model", model),
	))
}

// RecordBudgetRejection records a budget rejection or unavailability event.
func (i *Instruments) RecordBudgetRejection(ctx context.Context, reason, model string) {
	if i == nil {
		return
	}
	i.budgetRejectionsTotal.Add(ctx, 1, metric.WithAttributes(
		attribute.String("reason", reason),
		attribute.String("model", model),
	))
}

// RecordPIIEvents records PII guardrail events by action and entity category (never raw text).
func (i *Instruments) RecordPIIEvents(ctx context.Context, action string, piiTypes []string) {
	if i == nil || len(piiTypes) == 0 {
		return
	}
	for _, t := range piiTypes {
		i.piiEventsTotal.Add(ctx, 1, metric.WithAttributes(
			attribute.String("action", action),
			attribute.String("pii_type", t),
		))
	}
}

// RecordCircuitBreakerTransition records a state transition and updates the state gauge.
func (i *Instruments) RecordCircuitBreakerTransition(ctx context.Context, providerName, fromState, toState string) {
	if i == nil {
		return
	}
	i.circuitBreakerTransitions.Add(ctx, 1, metric.WithAttributes(
		attribute.String("provider", providerName),
		attribute.String("from_state", fromState),
		attribute.String("to_state", toState),
	))
	i.RecordCircuitBreakerState(ctx, providerName, toState)
}

// RecordCircuitBreakerState updates the current state gauge for a provider.
func (i *Instruments) RecordCircuitBreakerState(ctx context.Context, providerName, state string) {
	if i == nil {
		return
	}
	i.circuitBreakerState.Record(ctx, CircuitStateValue(state), metric.WithAttributes(
		attribute.String("provider", providerName),
		attribute.String("state", state),
	))
}

// RecordWorkerConsumed increments the worker consumed events counter.
func (i *Instruments) RecordWorkerConsumed(ctx context.Context, source string, count int64) {
	if i == nil || count <= 0 {
		return
	}
	i.workerEventsConsumed.Add(ctx, count, metric.WithAttributes(
		attribute.String("source", source),
	))
}

// RecordWorkerBatchFlush records batch flush duration, persisted count, and DB error count.
func (i *Instruments) RecordWorkerBatchFlush(ctx context.Context, persisted int64, duration time.Duration, err error) {
	if i == nil {
		return
	}
	outcome := "success"
	if err != nil {
		outcome = "error"
		i.workerDBErrors.Add(ctx, 1)
	} else if persisted > 0 {
		i.workerEventsPersisted.Add(ctx, persisted)
	}
	i.workerBatchFlushDur.Record(ctx, duration.Seconds(), metric.WithAttributes(
		attribute.String("outcome", outcome),
	))
}

// RecordWorkerDLQ increments the DLQ counter for a bounded reason label.
func (i *Instruments) RecordWorkerDLQ(ctx context.Context, reason string, count int64) {
	if i == nil || count <= 0 {
		return
	}
	i.workerEventsDLQ.Add(ctx, count, metric.WithAttributes(
		attribute.String("reason", reason),
	))
}

// RecordWorkerRetry increments the retry counter for failed telemetry entries.
func (i *Instruments) RecordWorkerRetry(ctx context.Context, count int64) {
	if i == nil || count <= 0 {
		return
	}
	i.workerRetries.Add(ctx, count)
}
