package ratelimit

// Limits represents effective RPM and TPM quotas for an API key.
type Limits struct {
	RPM int
	TPM int
}

// EffectiveLimits resolves per-key optional overrides against global defaults.
func EffectiveLimits(keyRPM, keyTPM *int, defaults Limits) Limits {
	out := defaults
	if keyRPM != nil {
		out.RPM = *keyRPM
	}
	if keyTPM != nil {
		out.TPM = *keyTPM
	}
	return out
}
