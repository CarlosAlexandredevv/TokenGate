package pii

import "testing"

func TestPII01AndPII05PolicyParsingAndResolution(t *testing.T) {
	t.Run("PII-01 ParsePolicy trims lowercases and rejects blank or unknown values", func(t *testing.T) {
		for _, tc := range []struct {
			in   string
			want string
		}{
			{"off", PolicyOff},
			{" OFF ", PolicyOff},
			{"block", PolicyBlock},
			{"  Block\t", PolicyBlock},
			{"redact", PolicyRedact},
			{" REDACT ", PolicyRedact},
		} {
			got, err := ParsePolicy(tc.in)
			if err != nil {
				t.Fatalf("ParsePolicy(%q) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("ParsePolicy(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}

		for _, bad := range []string{"", "   ", "warn", "mask", "true"} {
			if _, err := ParsePolicy(bad); err == nil {
				t.Errorf("ParsePolicy(%q) expected error, got nil", bad)
			}
		}
	})

	t.Run("PII-05 EffectivePolicy prefers key override over default policy", func(t *testing.T) {
		block := "block"
		off := "off"
		blank := "   "
		if got := EffectivePolicy(&block, PolicyOff); got != PolicyBlock {
			t.Errorf("got %q, want block", got)
		}
		if got := EffectivePolicy(&off, PolicyRedact); got != PolicyOff {
			t.Errorf("got %q, want off", got)
		}
		if got := EffectivePolicy(nil, PolicyRedact); got != PolicyRedact {
			t.Errorf("got %q, want redact", got)
		}
		if got := EffectivePolicy(&blank, PolicyBlock); got != PolicyBlock {
			t.Errorf("got %q, want block", got)
		}
		if got := EffectivePolicy(nil, ""); got != PolicyOff {
			t.Errorf("got %q, want off", got)
		}
	})
}
