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
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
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
	return &Executor{
		cfg:       cfg,
		providers: copied,
		breaker:   br,
	}, nil
}

// Execute attempts each provider in order until one succeeds, a non-retryable error occurs, or the chain is exhausted.
func (e *Executor) Execute(ctx context.Context, req provider.ChatRequest) (Result, error) {
	failuresOrSkips := 0
	skippedOpen := 0
	attempted := false
	lastProvider := ""
	lastFallbackCount := 0
	var lastErr error

	for _, p := range e.providers {
		if err := ctx.Err(); err != nil {
			return Result{}, parentAbortError(err, attempted, lastProvider, lastFallbackCount, skippedOpen, lastErr)
		}

		name := p.Name()
		var permit breaker.Permit
		if e.breaker != nil {
			allowCtx, allowCancel := context.WithTimeout(ctx, allowTimeout)
			permit, _ = e.breaker.Allow(allowCtx, name)
			allowCancel()
			if err := ctx.Err(); err != nil {
				if permit.IsProbe && !permit.FailOpen {
					outCtx, outCancel := outcomeContext(ctx)
					_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
					outCancel()
				}
				return Result{}, parentAbortError(err, attempted, lastProvider, lastFallbackCount, skippedOpen, lastErr)
			}
			if !permit.Allowed {
				skippedOpen++
				failuresOrSkips++
				continue
			}
		}

		// Record the active target before calling upstream so mid-call cancels and 4xx
		// errors report the exact provider and preceding failure/skip count (OBS-01).
		attempted = true
		lastProvider = name
		lastFallbackCount = failuresOrSkips

		attemptCtx, cancel := context.WithTimeout(ctx, e.cfg.AttemptTimeout)
		resp, callErr := p.ChatCompletion(attemptCtx, req)
		cancel()

		if callErr == nil {
			if e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(ctx)
				_ = e.breaker.RecordSuccess(outCtx, name, permit.Token)
				outCancel()
			}
			return Result{
				Response:         resp,
				Provider:         name,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}, nil
		}

		if errors.Is(ctx.Err(), context.Canceled) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(ctx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			return Result{}, &AttemptError{
				Err:              context.Canceled,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(ctx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			return Result{}, &AttemptError{
				Err:              context.DeadlineExceeded,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		if isNonRetryable4xx(callErr) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(ctx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			return Result{}, &AttemptError{
				Err:              callErr,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		if e.breaker != nil && !permit.FailOpen {
			outCtx, outCancel := outcomeContext(ctx)
			_ = e.breaker.RecordFailure(outCtx, name, permit.Token)
			outCancel()
		}
		lastErr = callErr
		failuresOrSkips++
	}

	if !attempted {
		return Result{}, &AttemptError{
			Err:              ErrAllProvidersUnavailable,
			Provider:         "",
			FallbackCount:    skippedOpen,
			SkippedOpenCount: skippedOpen,
		}
	}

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
	failuresOrSkips := 0
	skippedOpen := 0
	attempted := false
	lastProvider := ""
	lastFallbackCount := 0
	var lastErr error

	for _, p := range e.providers {
		if err := ctx.Err(); err != nil {
			return StreamResult{}, parentAbortError(err, attempted, lastProvider, lastFallbackCount, skippedOpen, lastErr)
		}

		name := p.Name()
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
			failuresOrSkips++
			continue
		}

		var permit breaker.Permit
		if e.breaker != nil {
			allowCtx, allowCancel := context.WithTimeout(ctx, allowTimeout)
			permit, _ = e.breaker.Allow(allowCtx, name)
			allowCancel()
			if err := ctx.Err(); err != nil {
				if permit.IsProbe && !permit.FailOpen {
					outCtx, outCancel := outcomeContext(ctx)
					_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
					outCancel()
				}
				return StreamResult{}, parentAbortError(err, attempted, lastProvider, lastFallbackCount, skippedOpen, lastErr)
			}
			if !permit.Allowed {
				skippedOpen++
				failuresOrSkips++
				continue
			}
		}

		attempted = true
		lastProvider = name
		lastFallbackCount = failuresOrSkips

		streamCtx, streamCancel := context.WithCancel(ctx)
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

		if callErr == nil {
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

		if errors.Is(ctx.Err(), context.Canceled) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(ctx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			return StreamResult{}, &AttemptError{
				Err:              context.Canceled,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(ctx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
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

		if isNonRetryable4xx(callErr) {
			if permit.IsProbe && e.breaker != nil && !permit.FailOpen {
				outCtx, outCancel := outcomeContext(ctx)
				_ = e.breaker.ReleaseProbe(outCtx, name, permit.Token)
				outCancel()
			}
			return StreamResult{}, &AttemptError{
				Err:              callErr,
				Provider:         lastProvider,
				FallbackCount:    lastFallbackCount,
				SkippedOpenCount: skippedOpen,
			}
		}

		if e.breaker != nil && !permit.FailOpen {
			outCtx, outCancel := outcomeContext(ctx)
			_ = e.breaker.RecordFailure(outCtx, name, permit.Token)
			outCancel()
		}
		lastErr = callErr
		failuresOrSkips++
	}

	if !attempted {
		return StreamResult{}, &AttemptError{
			Err:              ErrAllProvidersUnavailable,
			Provider:         "",
			FallbackCount:    skippedOpen,
			SkippedOpenCount: skippedOpen,
		}
	}

	return StreamResult{}, &AttemptError{
		Err:              lastErr,
		Provider:         lastProvider,
		FallbackCount:    lastFallbackCount,
		SkippedOpenCount: skippedOpen,
	}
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
