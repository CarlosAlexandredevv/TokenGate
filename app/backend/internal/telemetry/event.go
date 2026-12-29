package telemetry

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	OutcomeSuccess        = "success"
	OutcomeError          = "error"
	OutcomeCanceled       = "canceled"
	OutcomeRateLimited    = "rate_limited"
	OutcomeBudgetExceeded = "budget_exceeded"
	OutcomePIIBlocked     = "pii_blocked"
	OutcomeAuthRejected   = "auth_rejected"
	OutcomeInvalidRequest = "invalid_request"
)

// Event represents one privacy-safe gateway request telemetry record.
// It intentionally excludes raw prompts, response content, raw PII values,
// and API key secrets.
type Event struct {
	EventID          string    `json:"event_id"`
	RequestID        string    `json:"request_id"`
	Timestamp        time.Time `json:"timestamp"`
	TenantID         string    `json:"tenant_id"`
	APIKeyID         string    `json:"api_key_id"`
	APIKeyPrefix     string    `json:"api_key_prefix,omitempty"`
	Model            string    `json:"model"`
	Provider         string    `json:"provider"`
	Stream           bool      `json:"stream"`
	StatusCode       int       `json:"status_code"`
	Outcome          string    `json:"outcome"`
	ErrorType        string    `json:"error_type,omitempty"`
	ErrorCode        string    `json:"error_code,omitempty"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	TotalTokens      int       `json:"total_tokens"`
	UsageSource      string    `json:"usage_source,omitempty"`
	CostMicroUSD     int64     `json:"cost_micro_usd"`
	LatencyMS        int64     `json:"latency_ms"`
	TTFTMS           *int64    `json:"ttft_ms,omitempty"`
	FallbackCount    int       `json:"fallback_count"`
	SkippedOpenCount int       `json:"skipped_open_count"`
	PIIAction        string    `json:"pii_action,omitempty"`
	PIIEntitiesCount int       `json:"pii_entities_count"`
	PIITypes         []string  `json:"pii_types,omitempty"`
	TraceParent      string    `json:"traceparent,omitempty"`
}

// NewEventID generates a collision-resistant identifier used for idempotent persistence.
func NewEventID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("evt_%d", time.Now().UTC().UnixNano())
	}
	return "evt_" + hex.EncodeToString(b[:])
}

// Validate checks required identifiers and non-negative numeric invariants.
func (e Event) Validate() error {
	if strings.TrimSpace(e.EventID) == "" {
		return errors.New("telemetry event missing event_id")
	}
	if strings.TrimSpace(e.RequestID) == "" {
		return errors.New("telemetry event missing request_id")
	}
	if e.Timestamp.IsZero() {
		return errors.New("telemetry event missing timestamp")
	}
	if strings.TrimSpace(e.Outcome) == "" {
		return errors.New("telemetry event missing outcome")
	}
	if e.StatusCode < 0 {
		return errors.New("telemetry event has negative status_code")
	}
	if e.PromptTokens < 0 || e.CompletionTokens < 0 || e.TotalTokens < 0 {
		return errors.New("telemetry event has negative token count")
	}
	if e.CostMicroUSD < 0 {
		return errors.New("telemetry event has negative cost_micro_usd")
	}
	if e.LatencyMS < 0 {
		return errors.New("telemetry event has negative latency_ms")
	}
	if e.TTFTMS != nil && *e.TTFTMS < 0 {
		return errors.New("telemetry event has negative ttft_ms")
	}
	if e.FallbackCount < 0 || e.SkippedOpenCount < 0 || e.PIIEntitiesCount < 0 {
		return errors.New("telemetry event has negative counter")
	}
	return nil
}

// Emitter enqueues telemetry events off the HTTP request hot path.
// Implementations must never block the caller on network or storage I/O.
type Emitter interface {
	Emit(ev Event) bool
}

// NoopEmitter discards all events without allocating or blocking.
type NoopEmitter struct{}

// Emit accepts and discards the event.
func (NoopEmitter) Emit(Event) bool { return true }
