package breaker

import "context"

// State represents the current state of a provider's circuit breaker.
type State string

const (
	StateClosed   State = "closed"
	StateOpen     State = "open"
	StateHalfOpen State = "half-open"
)

// Permit describes the admission decision returned by Allow.
type Permit struct {
	Allowed  bool
	State    State
	Token    string
	IsProbe  bool
	FailOpen bool
}

// Breaker coordinates admission and outcome tracking for upstream providers.
type Breaker interface {
	Allow(ctx context.Context, provider string) (Permit, error)
	RecordSuccess(ctx context.Context, provider string, token string) error
	RecordFailure(ctx context.Context, provider string, token string) error
	ReleaseProbe(ctx context.Context, provider string, token string) error
}
