package ratelimit

import "testing"

func TestRL05EffectiveLimits(t *testing.T) {
	intPtr := func(v int) *int { return &v }
	defaults := Limits{RPM: 60, TPM: 100000}

	cases := []struct {
		name   string
		keyRPM *int
		keyTPM *int
		want   Limits
	}{
		{name: "both nil fall back to defaults", keyRPM: nil, keyTPM: nil, want: Limits{RPM: 60, TPM: 100000}},
		{name: "rpm override only", keyRPM: intPtr(10), keyTPM: nil, want: Limits{RPM: 10, TPM: 100000}},
		{name: "tpm override only", keyRPM: nil, keyTPM: intPtr(2500), want: Limits{RPM: 60, TPM: 2500}},
		{name: "both overridden", keyRPM: intPtr(5), keyTPM: intPtr(500), want: Limits{RPM: 5, TPM: 500}},
	}

	for _, tc := range cases {
		t.Run("RL-05 "+tc.name, func(t *testing.T) {
			got := EffectiveLimits(tc.keyRPM, tc.keyTPM, defaults)
			if got != tc.want {
				t.Errorf("EffectiveLimits() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
