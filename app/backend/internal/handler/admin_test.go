package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
)

func newAdminReq(method, target, body, bearer string) *http.Request {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	if bearer != "" {
		req.Header.Set("Authorization", bearer)
	}
	return req
}

func TestADM01AndADM02AdminProtection(t *testing.T) {
	store := newMemoryKeyStore()
	mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey)

	t.Run("ADM-01 rejects missing malformed or wrong admin bearer token", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			header string
		}{
			{name: "missing header", header: ""},
			{name: "basic scheme", header: "Basic dXNlcjpwYXNz"},
			{name: "wrong secret", header: "Bearer wrong-admin-secret"},
			{name: "empty bearer", header: "Bearer   "},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys", `{"tenant_id":"t1","name":"k1"}`, tc.header))
				if rr.Code != http.StatusUnauthorized {
					t.Fatalf("status = %d, want 401; body=%s", rr.Code, rr.Body.String())
				}
				assertErrorEnvelope(t, rr, "authentication_error", "invalid_admin_key")
			})
		}
	})

	t.Run("ADM-02 unauthenticated caller cannot create any key", func(t *testing.T) {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys", `{"tenant_id":"t1","name":"k1"}`, ""))
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rr.Code)
		}
		if len(store.records) != 0 {
			t.Errorf("expected 0 stored keys, got %d", len(store.records))
		}
	})
}

func TestKEY01CreateAPIKeyStoresHashOnly(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	exp := now.Add(24 * time.Hour).Format(time.RFC3339)
	store := newMemoryKeyStore()
	mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey, WithClock(func() time.Time { return now }))

	body := `{"tenant_id":" tenant-a ","name":" prod key ","allowed_models":["gpt-4o","gpt-4o"],"expires_at":"` + exp + `"}`
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys", body, "Bearer "+testAdminKey))

	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "key_hash") {
		t.Fatalf("response leaked key_hash: %s", rr.Body.String())
	}

	var resp apikey.CreateResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !strings.HasPrefix(resp.APIKey, "sk-gw-") || len(resp.APIKey) != 49 {
		t.Errorf("unexpected api_key format: %q", resp.APIKey)
	}
	if resp.TenantID != "tenant-a" || resp.Name != "prod key" || resp.Status != apikey.StatusActive {
		t.Errorf("unexpected metadata: %+v", resp.Record)
	}
	if resp.KeyPrefix != resp.APIKey[:12] {
		t.Errorf("key_prefix = %q, want %q", resp.KeyPrefix, resp.APIKey[:12])
	}
	if len(resp.AllowedModels) != 1 || resp.AllowedModels[0] != "gpt-4o" {
		t.Errorf("allowed_models = %v, want [gpt-4o]", resp.AllowedModels)
	}
	if resp.ExpiresAt == nil || resp.ExpiresAt.Format(time.RFC3339) != exp {
		t.Errorf("expires_at = %v, want %s", resp.ExpiresAt, exp)
	}

	stored, ok := store.records[resp.ID]
	if !ok {
		t.Fatalf("created key %q not found in store", resp.ID)
	}
	if stored.KeyHash != apikey.Hash(resp.APIKey) {
		t.Errorf("stored key_hash mismatch")
	}
	if stored.KeyHash == resp.APIKey || strings.Contains(stored.KeyHash, "sk-gw-") {
		t.Errorf("store persisted plaintext key")
	}
}

func TestKEY02AndKEY08CreateValidationAndBodyLimit(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	store := newMemoryKeyStore()
	mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey, WithClock(func() time.Time { return now }))

	tooManyModels, _ := json.Marshal(make([]string, apikey.MaxAllowedModels+1))
	longField := strings.Repeat("x", apikey.MaxFieldBytes+1)

	tests := []struct {
		name string
		body string
	}{
		{name: "invalid json", body: `{bad`},
		{name: "trailing json", body: `{"tenant_id":"t","name":"n"}{"extra":1}`},
		{name: "missing tenant_id", body: `{"name":"n"}`},
		{name: "blank name", body: `{"tenant_id":"t","name":"   "}`},
		{name: "tenant_id too long", body: `{"tenant_id":"` + longField + `","name":"n"}`},
		{name: "name too long", body: `{"tenant_id":"t","name":"` + longField + `"}`},
		{name: "blank allowed_models entry", body: `{"tenant_id":"t","name":"n","allowed_models":["  "]}`},
		{name: "allowed_models entry too long", body: `{"tenant_id":"t","name":"n","allowed_models":["` + longField + `"]}`},
		{name: "too many allowed_models", body: `{"tenant_id":"t","name":"n","allowed_models":` + string(tooManyModels) + `}`},
		{name: "empty expires_at", body: `{"tenant_id":"t","name":"n","expires_at":""}`},
		{name: "invalid expires_at format", body: `{"tenant_id":"t","name":"n","expires_at":"2026-99-99"}`},
		{name: "expires_at in past", body: `{"tenant_id":"t","name":"n","expires_at":"` + now.Add(-time.Second).Format(time.RFC3339) + `"}`},
		{name: "expires_at equal to now", body: `{"tenant_id":"t","name":"n","expires_at":"` + now.Format(time.RFC3339) + `"}`},
	}

	for _, tc := range tests {
		t.Run("KEY-02 "+tc.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys", tc.body, "Bearer "+testAdminKey))
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rr.Code, rr.Body.String())
			}
			assertErrorEnvelope(t, rr, "invalid_request_error", "invalid_request")
		})
	}

	t.Run("KEY-08 rejects admin body over 1 MiB with 413", func(t *testing.T) {
		oversized := `{"tenant_id":"t","name":"` + strings.Repeat("a", maxRequestBodyBytes) + `"}`
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys", oversized, "Bearer "+testAdminKey))
		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413; body=%s", rr.Code, rr.Body.String())
		}
		assertErrorEnvelope(t, rr, "invalid_request_error", "request_too_large")
	})
}
