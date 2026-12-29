package fallback

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	DefaultAttemptTimeout = 10 * time.Second
	allowTimeout          = 500 * time.Millisecond
	outcomeTimeout        = 2 * time.Second
)

// ErrAllProvidersUnavailable is returned when every target in the chain was skipped as OPEN/leased.
var ErrAllProvidersUnavailable = errors.New("all providers unavailable")

// Config controls fallback execution behavior.
type Config struct {
	AttemptTimeout time.Duration
	Observability  *observability.Provider
}

// Result reports a successful completion and its routing metadata.
type Result struct {
	Response         provider.ChatResponse
	Provider         string
	FallbackCount    int
	SkippedOpenCount int
}

// StreamOutcome classifies the terminal state of an active stream for circuit-breaker reporting.
type StreamOutcome int

const (
	StreamOutcomeSuccess StreamOutcome = iota
	StreamOutcomeFailure
	StreamOutcomeCanceled
)

// StreamResult reports an active stream whose first chunk has already been received.
// Callers must call Finish once streaming concludes to close the upstream stream and report
// the final outcome to the circuit breaker.
type StreamResult struct {
	FirstChunk       provider.StreamChunk
	Stream           provider.Stream
	Provider         string
	FallbackCount    int
	SkippedOpenCount int

	finishOnce *sync.Once
	finishFn   func(StreamOutcome)
}

// Finish closes the underlying stream and reports the outcome to the circuit breaker.
// It is idempotent and safe to call more than once.
func (r *StreamResult) Finish(outcome StreamOutcome) {
	if r == nil || r.finishOnce == nil || r.finishFn == nil {
		return
	}
	r.finishOnce.Do(func() {
		r.finishFn(outcome)
	})
}

// AttemptError wraps a failed execution while preserving routing metadata for headers and logs.
type AttemptError struct {
	Err              error
	Provider         string
	FallbackCount    int
	SkippedOpenCount int
}

func (e *AttemptError) Error() string {
	return fmt.Sprintf("fallback execution failed (provider=%q fallback_count=%d skipped_open=%d): %v",
		e.Provider, e.FallbackCount, e.SkippedOpenCount, e.Err)
}

func (e *AttemptError) Unwrap() error {
	return e.Err
}

// Executor runs chat completion requests across an ordered provider chain.
type Executor struct {
	cfg       Config
	providers []provider.Provider
	breaker   breaker.Breaker
	obs       *observability.Provider
}

// New validates configuration and constructs an Executor.
func New(cfg Config, providers []provider.Provider, br breaker.Breaker) (*Executor, error) {
	if cfg.AttemptTimeout <= 0 {
		return nil, errors.New("attempt timeout must be positive")
	}
	if len(providers) == 0 {
		return nil, errors.New("at least one provider is required")
	}
	copied := make([]provider.Provider, len(providers))
	copy(copied, providers)
	obs := cfg.Observability
	if obs == nil {
		obs = observability.Noop()
	}
	return &Executor{
		cfg:       cfg,
		providers: copied,
		breaker:   br,
		obs:       obs,
	}, nil
}

// Execute attempts each provider in order until one succeeds, a non-retryable error occurs, or the chain is exhausted.
func (e *Executor) Execute(ctx context.Context, req provider.ChatRequest) (Result, error) {
	execCtx, execSpan := e.obs.Tracer().Start(ctx, "tokengate.fallback.execute",
		trace.WithAttributes(
			attribute.String("llm.model", req.Model),
			attribute.Bool("llm.streaming", false),
			attribute.Int("fallback.chain_size", len(e.providers)),
		),
	)
	defer execSpan.End()

	failuresOrSkips := 0
	skippedOpen := 0
	attempted := false
	lastProvider := ""
	lastFallbackCount := 0
	var lastErr error

	for idx, p := range e.providers {
		if err := execCtx.Err(); err != nil {
			execSpan.SetAttributes(
				attribute.Int("fallback.count", lastFallbackCount),
				attribute.Int("fallback.skipped_open_count", skippedOpen),
			)
			execSpan.SetStatus(codes.Error, err.Error())
			return Result{}, parentAbortError(err, attempted, lastProvider, lastFallbackCount, skippedOpen, lastErr)
		}

		name := p.Name()
		attemptSpanCtx, attemptSpan := e.obs.Tracer().Start(execCtx, "tokengate.provider.attempt",
			trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(
				attribute.Int("attempt.index", idx+1),
				attribute.String("provider.name", name),
				attribute.String("llm.model", req.Model),
				attribute.Bool("llm.streaming", false),
			),
		)

		var permit breaker.Permit
		if e.breaker != nil {
			allowCtx, allowCancel := context.WithTimeout(attemptSpanCtx, allowTimeout)
			permit, _ = e.breaker.Allow(allowCtx, name)
			allowCancel()
			attemptSpan.SetAttributes(
				attribute.String("circuit_breaker.state", string(permit.State)),
				attribute.Bool("circuit_breaker.allowed", permit.Allowed),
				attribute.Bool("circuit_breaker.is_probe", permit.IsProbe),
				attribute.Bool("circuit_breaker.fail_open", permit.FailOpen),
			)
			if err := execCtx.Err(); err != nil {
				if permit.IsProbe && !permit.FailOpen {
					outCtx, outCancel := outcomeContext(execCtx)
					_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
					outCancel()
				}
				attemptSpan.SetStatus(codes.Error, err.Error())
				attemptSpan.End()
				execSpan.SetStatus(codes.Error, err.Error())
				return Result{}, parentAbortError(err, attempted, lastProvider, lastFallbackCount, skippedOpen, lastErr)
			}
			if !permit.Allowed {
				skippedOpen++
				failuresOrSkips++
				attemptSpan.SetAttributes(attribute.String("fallback.reason", "circuit_open"))
				attemptSpan.SetStatus(codes.Error, "circuit_open")
				attemptSpan.End()
				if idx+1 < len(e.providers) {
					e.obs.Instruments().RecordFallback(execCtx, name, e.providers[idx+1].Name(), "circuit_open")
				}
				continue
			}
		}

		// Record the active target before calling upstream so mid-call cancels and 4xx
		// errors report the exact provider and preceding failure/skip count (OBS-01).
		attempted = true
		lastProvider = name
		lastFallbackCount = failuresOrSkips

		attemptStart := time.Now()
		attemptCtx, cancel := context.WithTimeout(attemptSpanCtx, e.cfg.AttemptTimeout)
		resp, callErr := p.ChatCompletion(attemptCtx, req)
		cancel()
		attemptDur := time.Since(attemptStart)
		attemptSpan.SetAttributes(attribute.Int64("upstream.duration_ms", attemptDur.Milliseconds()))

		if callErr == nil {
			if e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(execCtx)
				_ = e.breaker.RecordSuccess(outCtx, name, permit.Token)
				outCancel()
			}
			e.obs.Instruments().RecordUpstreamAttempt(attemptSpanCtx, name, req.Model, false, "success", attemptDur)
			attemptSpan.SetStatus(codes.Ok, "")
			attemptSpan.End()

			execSpan.SetAttributes(
				attribute.String("provider.selected", name),
				attribute.Int("fallback.count", lastFallbackCount),
				attribute.Int("fallback.skipped_open_count", skippedOpen),
			)
			execSpan.SetStatus(codes.Ok, "")
			return Result{
				Response:         resp,
				Provider:         name,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}, nil
		}

		if errors.Is(execCtx.Err(), context.Canceled) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(execCtx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			e.obs.Instruments().RecordUpstreamAttempt(attemptSpanCtx, name, req.Model, false, "canceled", attemptDur)
			attemptSpan.SetAttributes(attribute.String("fallback.reason", "canceled"))
			attemptSpan.SetStatus(codes.Error, "canceled")
			attemptSpan.End()
			execSpan.SetStatus(codes.Error, "canceled")
			return Result{}, &AttemptError{
				Err:              context.Canceled,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(execCtx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			e.obs.Instruments().RecordUpstreamAttempt(attemptSpanCtx, name, req.Model, false, "timeout", attemptDur)
			attemptSpan.SetAttributes(attribute.String("fallback.reason", "timeout"))
			attemptSpan.SetStatus(codes.Error, "timeout")
			attemptSpan.End()
			execSpan.SetStatus(codes.Error, "timeout")
			return Result{}, &AttemptError{
				Err:              context.DeadlineExceeded,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		reason := classifyFailureReason(callErr)
		upstreamOutcome := "error"
		if reason == "timeout" {
			upstreamOutcome = "timeout"
		}
		e.obs.Instruments().RecordUpstreamAttempt(attemptSpanCtx, name, req.Model, false, upstreamOutcome, attemptDur)
		attemptSpan.SetAttributes(attribute.String("fallback.reason", reason))
		attemptSpan.SetStatus(codes.Error, reason)

		if isNonRetryable4xx(callErr) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(execCtx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			attemptSpan.End()
			execSpan.SetAttributes(
				attribute.String("provider.selected", lastProvider),
				attribute.Int("fallback.count", lastFallbackCount),
				attribute.Int("fallback.skipped_open_count", skippedOpen),
			)
			execSpan.SetStatus(codes.Error, reason)
			return Result{}, &AttemptError{
				Err:              callErr,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		attemptSpan.End()
		if e.breaker != nil && !permit.FailOpen {
			outCtx, outCancel := outcomeContext(execCtx)
			_ = e.breaker.RecordFailure(outCtx, name, permit.Token)
			outCancel()
		}
		if idx+1 < len(e.providers) {
			e.obs.Instruments().RecordFallback(execCtx, name, e.providers[idx+1].Name(), reason)
		}
		lastErr = callErr
		failuresOrSkips++
	}

	if !attempted {
		execSpan.SetAttributes(
			attribute.Int("fallback.count", skippedOpen),
			attribute.Int("fallback.skipped_open_count", skippedOpen),
		)
		execSpan.SetStatus(codes.Error, ErrAllProvidersUnavailable.Error())
		return Result{}, &AttemptError{
			Err:              ErrAllProvidersUnavailable,
			Provider:         "",
			FallbackCount:    skippedOpen,
			SkippedOpenCount: skippedOpen,
		}
	}

	execSpan.SetAttributes(
		attribute.String("provider.selected", lastProvider),
		attribute.Int("fallback.count", lastFallbackCount),
		attribute.Int("fallback.skipped_open_count", skippedOpen),
	)
	execSpan.SetStatus(codes.Error, classifyFailureReason(lastErr))
	return Result{}, &AttemptError{
		Err:              lastErr,
		Provider:         lastProvider,
		FallbackCount:    lastFallbackCount,
		SkippedOpenCount: skippedOpen,
	}
}

// ExecuteStream attempts each provider in order until one yields its first valid SSE chunk,
// a non-retryable 4xx error occurs, or the chain is exhausted.
// AttemptTimeout governs connection + time-to-first-chunk (TTFT); once the first chunk arrives,
// the stream remains open until completion, upstream error, or parent ctx cancellation.
func (e *Executor) ExecuteStream(ctx context.Context, req provider.ChatRequest) (StreamResult, error) {
	execCtx, execSpan := e.obs.Tracer().Start(ctx, "tokengate.fallback.execute",
		trace.WithAttributes(
			attribute.String("llm.model", req.Model),
			attribute.Bool("llm.streaming", true),
			attribute.Int("fallback.chain_size", len(e.providers)),
		),
	)
	defer execSpan.End()

	failuresOrSkips := 0
	skippedOpen := 0
	attempted := false
	lastProvider := ""
	lastFallbackCount := 0
	var lastErr error

	for idx, p := range e.providers {
		if err := execCtx.Err(); err != nil {
			execSpan.SetStatus(codes.Error, err.Error())
			return StreamResult{}, parentAbortError(err, attempted, lastProvider, lastFallbackCount, skippedOpen, lastErr)
		}

		name := p.Name()
		attemptSpanCtx, attemptSpan := e.obs.Tracer().Start(execCtx, "tokengate.provider.attempt",
			trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(
				attribute.Int("attempt.index", idx+1),
				attribute.String("provider.name", name),
				attribute.String("llm.model", req.Model),
				attribute.Bool("llm.streaming", true),
			),
		)

		sp, ok := p.(provider.StreamProvider)
		if !ok {
			attempted = true
			lastProvider = name
			lastFallbackCount = failuresOrSkips
			lastErr = &provider.Error{
				StatusCode: http.StatusNotImplemented,
				Type:       "invalid_request_error",
				Code:       "streaming_not_supported",
				Message:    "provider does not support streaming",
			}
			attemptSpan.SetAttributes(attribute.String("fallback.reason", "unsupported"))
			attemptSpan.SetStatus(codes.Error, "streaming_not_supported")
			attemptSpan.End()
			if idx+1 < len(e.providers) {
				e.obs.Instruments().RecordFallback(execCtx, name, e.providers[idx+1].Name(), "unsupported")
			}
			failuresOrSkips++
			continue
		}

		var permit breaker.Permit
		if e.breaker != nil {
			allowCtx, allowCancel := context.WithTimeout(attemptSpanCtx, allowTimeout)
			permit, _ = e.breaker.Allow(allowCtx, name)
			allowCancel()
			attemptSpan.SetAttributes(
				attribute.String("circuit_breaker.state", string(permit.State)),
				attribute.Bool("circuit_breaker.allowed", permit.Allowed),
				attribute.Bool("circuit_breaker.is_probe", permit.IsProbe),
				attribute.Bool("circuit_breaker.fail_open", permit.FailOpen),
			)
			if err := execCtx.Err(); err != nil {
				if permit.IsProbe && !permit.FailOpen {
					outCtx, outCancel := outcomeContext(execCtx)
					_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
					outCancel()
				}
				attemptSpan.SetStatus(codes.Error, err.Error())
				attemptSpan.End()
				execSpan.SetStatus(codes.Error, err.Error())
				return StreamResult{}, parentAbortError(err, attempted, lastProvider, lastFallbackCount, skippedOpen, lastErr)
			}
			if !permit.Allowed {
				skippedOpen++
				failuresOrSkips++
				attemptSpan.SetAttributes(attribute.String("fallback.reason", "circuit_open"))
				attemptSpan.SetStatus(codes.Error, "circuit_open")
				attemptSpan.End()
				if idx+1 < len(e.providers) {
					e.obs.Instruments().RecordFallback(execCtx, name, e.providers[idx+1].Name(), "circuit_open")
				}
				continue
			}
		}

		attempted = true
		lastProvider = name
		lastFallbackCount = failuresOrSkips

		attemptStart := time.Now()
		streamCtx, streamCancel := context.WithCancel(attemptSpanCtx)
		var firstChunkDone atomic.Bool
		var ttftTimedOut atomic.Bool
		timer := time.AfterFunc(e.cfg.AttemptTimeout, func() {
			if firstChunkDone.CompareAndSwap(false, true) {
				ttftTimedOut.Store(true)
				streamCancel()
			}
		})

		stream, callErr := sp.ChatCompletionStream(streamCtx, req)
		var firstChunk provider.StreamChunk
		if callErr == nil {
			firstChunk, callErr = stream.Next(streamCtx)
			if errors.Is(callErr, io.EOF) {
				callErr = &provider.Error{
					StatusCode: http.StatusBadGateway,
					Type:       "server_error",
					Code:       "invalid_upstream_response",
					Message:    "upstream closed stream without sending any chunks",
				}
			}
		}

		if firstChunkDone.CompareAndSwap(false, true) {
			timer.Stop()
		} else if callErr == nil && ttftTimedOut.Load() {
			callErr = context.DeadlineExceeded
		}

		attemptDur := time.Since(attemptStart)
		attemptSpan.SetAttributes(attribute.Int64("upstream.duration_ms", attemptDur.Milliseconds()))

		if callErr == nil {
			e.obs.Instruments().RecordUpstreamAttempt(attemptSpanCtx, name, req.Model, true, "success", attemptDur)
			attemptSpan.SetStatus(codes.Ok, "")
			attemptSpan.End()
			execSpan.SetAttributes(
				attribute.String("provider.selected", name),
				attribute.Int("fallback.count", lastFallbackCount),
				attribute.Int("fallback.skipped_open_count", skippedOpen),
			)
			execSpan.SetStatus(codes.Ok, "")

			activeStream := stream
			activeName := name
			activePermit := permit
			return StreamResult{
				FirstChunk:       firstChunk,
				Stream:           activeStream,
				Provider:         activeName,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
				finishOnce:       &sync.Once{},
				finishFn: func(outcome StreamOutcome) {
					_ = activeStream.Close()
					streamCancel()
					if e.breaker == nil || activePermit.FailOpen {
						return
					}
					outCtx, outCancel := outcomeContext(ctx)
					defer outCancel()
					switch outcome {
					case StreamOutcomeSuccess:
						_ = e.breaker.RecordSuccess(outCtx, activeName, activePermit.Token)
					case StreamOutcomeFailure:
						_ = e.breaker.RecordFailure(outCtx, activeName, activePermit.Token)
					case StreamOutcomeCanceled:
						if activePermit.IsProbe {
							_ = e.breaker.ReleaseProbe(outCtx, activeName, activePermit.Token)
						}
					}
				},
			}, nil
		}

		if stream != nil {
			_ = stream.Close()
		}
		streamCancel()

		if errors.Is(execCtx.Err(), context.Canceled) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(execCtx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			e.obs.Instruments().RecordUpstreamAttempt(attemptSpanCtx, name, req.Model, true, "canceled", attemptDur)
			attemptSpan.SetAttributes(attribute.String("fallback.reason", "canceled"))
			attemptSpan.SetStatus(codes.Error, "canceled")
			attemptSpan.End()
			execSpan.SetStatus(codes.Error, "canceled")
			return StreamResult{}, &AttemptError{
				Err:              context.Canceled,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(execCtx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			e.obs.Instruments().RecordUpstreamAttempt(attemptSpanCtx, name, req.Model, true, "timeout", attemptDur)
			attemptSpan.SetAttributes(attribute.String("fallback.reason", "timeout"))
			attemptSpan.SetStatus(codes.Error, "timeout")
			attemptSpan.End()
			execSpan.SetStatus(codes.Error, "timeout")
			return StreamResult{}, &AttemptError{
				Err:              context.DeadlineExceeded,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		if ttftTimedOut.Load() {
			callErr = context.DeadlineExceeded
		}

		reason := classifyFailureReason(callErr)
		upstreamOutcome := "error"
		if reason == "timeout" {
			upstreamOutcome = "timeout"
		}
		e.obs.Instruments().RecordUpstreamAttempt(attemptSpanCtx, name, req.Model, true, upstreamOutcome, attemptDur)
		attemptSpan.SetAttributes(attribute.String("fallback.reason", reason))
		attemptSpan.SetStatus(codes.Error, reason)

		if isNonRetryable4xx(callErr) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(execCtx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			attemptSpan.End()
			execSpan.SetStatus(codes.Error, reason)
			return StreamResult{}, &AttemptError{
				Err:              callErr,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		attemptSpan.End()
		if e.breaker != nil && !permit.FailOpen {
			outCtx, outCancel := outcomeContext(execCtx)
			_ = e.breaker.RecordFailure(outCtx, name, permit.Token)
			outCancel()
		}
		if idx+1 < len(e.providers) {
			e.obs.Instruments().RecordFallback(execCtx, name, e.providers[idx+1].Name(), reason)
		}
		lastErr = callErr
		failuresOrSkips++
	}

	if !attempted {
		execSpan.SetAttributes(
			attribute.Int("fallback.count", skippedOpen),
			attribute.Int("fallback.skipped_open_count", skippedOpen),
		)
		execSpan.SetStatus(codes.Error, ErrAllProvidersUnavailable.Error())
		return StreamResult{}, &AttemptError{
			Err:              ErrAllProvidersUnavailable,
			Provider:         "",
			FallbackCount:    skippedOpen,
			SkippedOpenCount: skippedOpen,
		}
	}

	execSpan.SetStatus(codes.Error, classifyFailureReason(lastErr))
	return StreamResult{}, &AttemptError{
		Err:              lastErr,
		Provider:         lastProvider,
		FallbackCount:    lastFallbackCount,
		SkippedOpenCount: skippedOpen,
	}
}

func classifyFailureReason(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var provErr *provider.Error
	if errors.As(err, &provErr) {
		switch {
		case provErr.StatusCode == http.StatusTooManyRequests:
			return "rate_limit"
		case provErr.StatusCode >= 500:
			return "upstream_5xx"
		case provErr.StatusCode >= 400 && provErr.StatusCode < 500:
			return "client_4xx"
		}
	}
	return "upstream_error"
}

func isNonRetryable4xx(err error) bool {
	var provErr *provider.Error
	if !errors.As(err, &provErr) {
		return false
	}
	return provErr.StatusCode >= 400 && provErr.StatusCode < 500 && provErr.StatusCode != http.StatusTooManyRequests
}

func outcomeContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(parent), outcomeTimeout)
}

func parentAbortError(ctxErr error, attempted bool, lastProvider string, lastFallbackCount, skippedOpen int, lastErr error) *AttemptError {
	prov, fb := lastProvider, lastFallbackCount
	if !attempted {
		prov, fb = "", skippedOpen
	}
	if errors.Is(ctxErr, context.Canceled) {
		return &AttemptError{
			Err:              context.Canceled,
			Provider:         prov,
			FallbackCount:    fb,
			SkippedOpenCount: skippedOpen,
		}
	}
	if attempted && lastErr != nil {
		ctxErr = lastErr
	}
	return &AttemptError{
		Err:              ctxErr,
		Provider:         prov,
		FallbackCount:    fb,
		SkippedOpenCount: skippedOpen,
	}
}
