package pii

import (
	"fmt"
	"strings"
)

const (
	PolicyOff    = "off"
	PolicyBlock  = "block"
	PolicyRedact = "redact"

	TypeCNPJ       = "cnpj"
	TypeCPF        = "cpf"
	TypeCreditCard = "credit_card"
	TypeEmail      = "email"
	TypePhone      = "phone"

	ActionOff      = "off"
	ActionNone     = "none"
	ActionBlocked  = "blocked"
	ActionRedacted = "redacted"
)

// ParsePolicy trims and lowercases raw, accepting only off, block, or redact.
func ParsePolicy(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PolicyOff:
		return PolicyOff, nil
	case PolicyBlock:
		return PolicyBlock, nil
	case PolicyRedact:
		return PolicyRedact, nil
	default:
		return "", fmt.Errorf("invalid pii_policy %q: must be one of off, block, redact", raw)
	}
}

// EffectivePolicy returns the key override when non-nil and non-blank,
// otherwise defaultPolicy (falling back to off if blank).
func EffectivePolicy(keyPolicy *string, defaultPolicy string) string {
	if keyPolicy != nil {
		if trimmed := strings.ToLower(strings.TrimSpace(*keyPolicy)); trimmed != "" {
			return trimmed
		}
	}
	if trimmed := strings.ToLower(strings.TrimSpace(defaultPolicy)); trimmed != "" {
		return trimmed
	}
	return PolicyOff
}
