package fallback

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
			if errors.Is(err, context.Canceled) {
				prov, fb := lastProvider, lastFallbackCount
				if !attempted {
					prov, fb = "", skippedOpen
				}
				return Result{}, &AttemptError{
					Err:              context.Canceled,
					Provider:         prov,
					FallbackCount:    fb,
					SkippedOpenCount: skippedOpen,
				}
			}
			if attempted {
				return Result{}, &AttemptError{
					Err:              lastErrOr(lastErr, err),
					Provider:         lastProvider,
					FallbackCount:    lastFallbackCount,
					SkippedOpenCount: skippedOpen,
				}
			}
			return Result{}, &AttemptError{
				Err:              err,
				Provider:         "",
				FallbackCount:    skippedOpen,
				SkippedOpenCount: skippedOpen,
			}
		}

		name := p.Name()
		var permit breaker.Permit
		if e.breaker != nil {
			allowCtx, allowCancel := context.WithTimeout(ctx, allowTimeout)
			permit, _ = e.breaker.Allow(allowCtx, name)
			allowCancel()
			if err := ctx.Err(); err != nil {
				prov, fb := lastProvider, lastFallbackCount
				if !attempted {
					prov, fb = "", skippedOpen
				}
				return Result{}, &AttemptError{
					Err:              lastErrOr(lastErr, err),
					Provider:         prov,
					FallbackCount:    fb,
					SkippedOpenCount: skippedOpen,
				}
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

		if errors.Is(ctx.Err(), context.Canceled) || errors.Is(callErr, context.Canceled) {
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

func lastErrOr(lastErr, fallbackErr error) error {
	if lastErr != nil {
		return lastErr
	}
	return fallbackErr
}
