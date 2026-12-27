package apikey

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAPIKeyGenerationAndHashing(t *testing.T) {
	plain, prefix, hash, err := Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if !strings.HasPrefix(plain, "sk-gw-") {
		t.Errorf("plaintext = %q, want prefix sk-gw-", plain)
	}
	if len(plain) != 49 {
		t.Errorf("len(plaintext) = %d, want 49", len(plain))
	}
	if prefix != plain[:12] {
		t.Errorf("prefix = %q, want %q", prefix, plain[:12])
	}
	if hash != Hash(plain) || len(hash) != 64 || hash != strings.ToLower(hash) {
		t.Errorf("hash = %q, want 64-char lowercase hex SHA-256", hash)
	}

	plain2, _, hash2, err := Generate()
	if err != nil {
		t.Fatalf("second Generate: %v", err)
	}
	if plain2 == plain || hash2 == hash {
		t.Errorf("expected unique keys per Generate call")
	}

	rawJSON, err := json.Marshal(Record{ID: "id1", KeyPrefix: prefix, KeyHash: hash, Status: StatusActive})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(rawJSON), hash) || strings.Contains(string(rawJSON), "key_hash") {
		t.Errorf("Record JSON leaked key_hash: %s", rawJSON)
	}
}

func TestNormalizeAndAllowsModel(t *testing.T) {
	got, err := NormalizeAllowedModels([]string{" gpt-4o ", "gpt-4o", "claude-3-5-sonnet"})
	if err != nil {
		t.Fatalf("NormalizeAllowedModels: %v", err)
	}
	if len(got) != 2 || got[0] != "gpt-4o" || got[1] != "claude-3-5-sonnet" {
		t.Errorf("got = %v, want [gpt-4o claude-3-5-sonnet]", got)
	}

	if _, err := NormalizeAllowedModels([]string{"  "}); err == nil {
		t.Error("expected error for blank model entry")
	}
	if _, err := NormalizeAllowedModels([]string{strings.Repeat("a", MaxFieldBytes+1)}); err == nil {
		t.Error("expected error for model exceeding MaxFieldBytes")
	}
	tooMany := make([]string, MaxAllowedModels+1)
	for i := range tooMany {
		tooMany[i] = "m"
	}
	if _, err := NormalizeAllowedModels(tooMany); err == nil {
		t.Error("expected error for too many models")
	}

	if !AllowsModel(nil, "anything") || !AllowsModel([]string{}, "anything") || !AllowsModel([]string{"*"}, "anything") {
		t.Error("empty or wildcard allowed_models should allow any model")
	}
	if !AllowsModel([]string{"gpt-4o"}, " gpt-4o ") {
		t.Error("expected exact trimmed match to be allowed")
	}
	if AllowsModel([]string{"gpt-4o"}, "GPT-4o") || AllowsModel([]string{"gpt-4o"}, "gpt-4o-mini") {
		t.Error("expected case-sensitive mismatch and unlisted model to be rejected")
	}
}

func TestConstantTimeMatch(t *testing.T) {
	if !ConstantTimeMatch("admin-secret", "admin-secret") {
		t.Error("expected matching secrets to return true")
	}
	if ConstantTimeMatch("admin-secre", "admin-secret") {
		t.Error("expected mismatched secrets to return false")
	}
	if ConstantTimeMatch("", "") || ConstantTimeMatch("", "secret") {
		t.Error("expected empty secrets to return false")
	}
}

func TestRL03RecordRateLimitJSON(t *testing.T) {
	raw, err := json.Marshal(Record{ID: "k1", Status: StatusActive})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if v, ok := m["rpm_limit"]; !ok || v != nil {
		t.Errorf("expected explicit rpm_limit:null, got ok=%v v=%v", ok, v)
	}
	if v, ok := m["tpm_limit"]; !ok || v != nil {
		t.Errorf("expected explicit tpm_limit:null, got ok=%v v=%v", ok, v)
	}
}

func TestBUD03RecordBudgetJSON(t *testing.T) {
	raw, err := json.Marshal(Record{ID: "k1", Status: StatusActive})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if v, ok := m["monthly_budget_micro_usd"]; !ok || v != nil {
		t.Errorf("expected explicit monthly_budget_micro_usd:null, got ok=%v v=%v", ok, v)
	}
}

func TestPII03RecordPIIPolicyJSON(t *testing.T) {
	raw, err := json.Marshal(Record{ID: "k1", Status: StatusActive})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if v, ok := m["pii_policy"]; !ok || v != nil {
		t.Errorf("expected explicit pii_policy:null, got ok=%v v=%v", ok, v)
	}
}
