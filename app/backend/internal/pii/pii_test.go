package pii

import (
	"reflect"
	"testing"

	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
)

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

func TestPII06CPFAndCNPJValidation(t *testing.T) {
	t.Run("PII-06 detects valid formatted and unformatted CPF and CNPJ", func(t *testing.T) {
		msgs := []provider.Message{{
			Role:    "user",
			Content: "CPF 529.982.247-25 e 11144477735; CNPJ 11.222.333/0001-81 e 11222333000181",
		}}
		res := Evaluate(msgs, PolicyRedact)
		if res.Action != ActionRedacted || res.Count != 4 {
			t.Fatalf("got action=%q count=%d types=%v, want redacted count=4", res.Action, res.Count, res.Types)
		}
		want := "CPF [CPF_1] e [CPF_2]; CNPJ [CNPJ_1] e [CNPJ_1]"
		if res.Messages[0].Content != want {
			t.Errorf("content = %q, want %q", res.Messages[0].Content, want)
		}
	})

	t.Run("PII-06 ignores invalid check digits, repeated digits, and oversized numeric tokens", func(t *testing.T) {
		msgs := []provider.Message{{
			Role:    "user",
			Content: "bad cpf 529.982.247-26; 111.111.111-11; 00000000000; bad cnpj 11.222.333/0001-82; 11111111111111; 112223330001810",
		}}
		res := Evaluate(msgs, PolicyBlock)
		if res.Action != ActionNone || res.Count != 0 {
			t.Fatalf("expected no matches, got action=%q count=%d types=%v", res.Action, res.Count, res.Types)
		}
	})
}

func TestPII07CreditCardEmailAndPhone(t *testing.T) {
	t.Run("PII-07 detects Luhn credit cards including spaced, hyphenated, trailing CVV/expiry, and +-prefixed 16-digit cards", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			in   string
			want string
		}{
			{"spaced 16", "card 4532 0151 1283 0366 ok", "card [CREDIT_CARD_1] ok"},
			{"hyphen 15", "amex 3782-822463-10005 ok", "amex [CREDIT_CARD_1] ok"},
			{"trailing cvv", "4532 0151 1283 0366 123", "[CREDIT_CARD_1] 123"},
			{"trailing expiry year", "4532 0151 1283 0366 2028", "[CREDIT_CARD_1] 2028"},
			{"plus prefixed 16-digit", "+4532 0151 1283 0366", "+[CREDIT_CARD_1]"},
			{"group over 8 (12+4)", "card 411111111111-1111", "card [CREDIT_CARD_1]"},
			{"group over 8 (4+12)", "card 4111 111111111111", "card [CREDIT_CARD_1]"},
			{"group over 8 (6+10)", "card 411111-1111111111", "card [CREDIT_CARD_1]"},
			{"group over 8 (4+9+3)", "card 4111-111111111-111", "card [CREDIT_CARD_1]"},
			{"year prefix before valid cpf", "2026-52998224725", "2026-[CPF_1]"},
			{"invalid luhn and repeated", "4532 0151 1283 0367 4444444444444444", "4532 0151 1283 0367 4444444444444444"},
			{"blob over 19 digits", "45320151128303661234", "45320151128303661234"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res := Evaluate([]provider.Message{{Role: "user", Content: tc.in}}, PolicyRedact)
				if res.Messages[0].Content != tc.want {
					t.Errorf("got %q (action=%s types=%v), want %q", res.Messages[0].Content, res.Action, res.Types, tc.want)
				}
			})
		}
	})

	t.Run("PII-07 detects emails and BR/E.164 phones while ignoring bare numeric IDs", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			in   string
			want string
		}{
			{"email case dedup", "Ana@Example.com and ana@example.com.", "[EMAIL_1] and [EMAIL_1]."},
			{"br mobile parens", "tel (11) 98765-4321 ok", "tel [PHONE_1] ok"},
			{"br mobile hyphen only", "tel 1198765-4321 ok", "tel [PHONE_1] ok"},
			{"br landline hyphen only", "tel 113456-7890 ok", "tel [PHONE_1] ok"},
			{"br +55 parens", "tel +55 (11) 98765-4321 ok", "tel [PHONE_1] ok"},
			{"e164 trailing digits", "call +1 415 555 0199 12345", "call [PHONE_1] 12345"},
			{"bare 11-digit order id", "pedido 12345678901 ok", "pedido 12345678901 ok"},
			{"bare 10-digit order id", "pedido 1134567890 ok", "pedido 1134567890 ok"},
			{"adjacent phones", "(11) 98765-4321, (21) 3456-7890", "[PHONE_1], [PHONE_2]"},
			{"repeated br hyphen", "ref 5555-5555-5555-5555", "ref 5555-5555-5555-5555"},
			{"repeated br parens", "(55) 5555-5555 (22) 2222-2222 (33) 3333-3333 (44) 4444-4444", "(55) 5555-5555 (22) 2222-2222 (33) 3333-3333 (44) 4444-4444"},
			{"repeated e164", "+5555555555555 +111111111111", "+5555555555555 +111111111111"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res := Evaluate([]provider.Message{{Role: "user", Content: tc.in}}, PolicyRedact)
				if res.Messages[0].Content != tc.want {
					t.Errorf("got %q (action=%s types=%v), want %q", res.Messages[0].Content, res.Action, res.Types, tc.want)
				}
			})
		}
	})
}

func TestPII08OverlapResolution(t *testing.T) {
	t.Run("PII-08 resolves overlapping matches once by specificity priority", func(t *testing.T) {
		msgs := []provider.Message{{
			Role:    "user",
			Content: "card 4532015112830366 cnpj 11222333000181 cpf 52998224725",
		}}
		res := Evaluate(msgs, PolicyRedact)
		wantTypes := []string{TypeCNPJ, TypeCPF, TypeCreditCard}
		if res.Action != ActionRedacted || res.Count != 3 || !reflect.DeepEqual(res.Types, wantTypes) {
			t.Fatalf("got action=%q count=%d types=%v, want redacted count=3 types=%v", res.Action, res.Count, res.Types, wantTypes)
		}
		want := "card [CREDIT_CARD_1] cnpj [CNPJ_1] cpf [CPF_1]"
		if res.Messages[0].Content != want {
			t.Errorf("content = %q, want %q", res.Messages[0].Content, want)
		}

		// Adjacent 11-digit valid CPF separated from another CPF by comma is counted twice, never sliced.
		adj := Evaluate([]provider.Message{{Role: "user", Content: "52998224725,11144477735"}}, PolicyRedact)
		if adj.Count != 2 || adj.Messages[0].Content != "[CPF_1],[CPF_2]" {
			t.Errorf("adjacent CPFs = %q (count=%d), want [CPF_1],[CPF_2] (count=2)", adj.Messages[0].Content, adj.Count)
		}

		// Unknown non-empty policy fails closed as block.
		unknown := Evaluate(msgs, "TYPO")
		if unknown.Action != ActionBlocked || unknown.Count != 3 {
			t.Errorf("unknown policy got action=%q count=%d, want blocked count=3", unknown.Action, unknown.Count)
		}
	})
}
