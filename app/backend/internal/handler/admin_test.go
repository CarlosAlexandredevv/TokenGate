package handler

import (
	"encoding/json"
	"errors"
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
	t.Run("KEY-01 generates key and stores sha256 hash only", func(t *testing.T) {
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
	})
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

func TestKEY03KEY04ListAPIKeysAndNoSecrets(t *testing.T) {
	t1 := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	revAt := t3.Add(time.Minute)

	plainA := "sk-gw-secret-key-A-0123456789abcdef0123456"
	hashA := apikey.Hash(plainA)
	store := newMemoryKeyStore(
		apikey.Record{ID: "k1", TenantID: "tenant-a", Name: "first", KeyPrefix: plainA[:12], KeyHash: hashA, Status: apikey.StatusActive, CreatedAt: t1},
		apikey.Record{ID: "k2", TenantID: "tenant-b", Name: "second", KeyPrefix: "sk-gw-bbbbbb", KeyHash: apikey.Hash("key-b"), Status: apikey.StatusActive, CreatedAt: t2},
		apikey.Record{ID: "k3", TenantID: "tenant-a", Name: "third", KeyPrefix: "sk-gw-cccccc", KeyHash: apikey.Hash("key-c"), Status: apikey.StatusRevoked, CreatedAt: t3, RevokedAt: &revAt},
	)
	mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey)

	t.Run("KEY-03 lists all keys ordered by created_at DESC without secrets", func(t *testing.T) {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAdminReq(http.MethodGet, "/admin/keys", "", "Bearer "+testAdminKey))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
		}
		raw := rr.Body.String()
		if strings.Contains(raw, plainA) || strings.Contains(raw, hashA) || strings.Contains(raw, "key_hash") || strings.Contains(raw, "api_key") {
			t.Fatalf("list response leaked secret fields: %s", raw)
		}

		var resp apikey.ListResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode list response: %v", err)
		}
		if len(resp.Data) != 3 || resp.Data[0].ID != "k3" || resp.Data[1].ID != "k2" || resp.Data[2].ID != "k1" {
			t.Fatalf("unexpected order or count: %+v", resp.Data)
		}
	})

	t.Run("KEY-03 filters by tenant_id query parameter", func(t *testing.T) {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAdminReq(http.MethodGet, "/admin/keys?tenant_id=tenant-a", "", "Bearer "+testAdminKey))
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
		}
		var resp apikey.ListResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode list response: %v", err)
		}
		if len(resp.Data) != 2 || resp.Data[0].ID != "k3" || resp.Data[1].ID != "k1" {
			t.Fatalf("unexpected filtered data: %+v", resp.Data)
		}
	})

	t.Run("KEY-04 list requires admin key", func(t *testing.T) {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAdminReq(http.MethodGet, "/admin/keys", "", ""))
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rr.Code)
		}
		assertErrorEnvelope(t, rr, "authentication_error", "invalid_admin_key")
	})
}

func TestKEY05KEY06RevokeAPIKey(t *testing.T) {
	t0 := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	now := t0
	plain := "sk-gw-revoke-me-0123456789abcdef0123456789"
	hash := apikey.Hash(plain)
	store := newMemoryKeyStore(apikey.Record{
		ID:        "k-rev",
		TenantID:  "tenant-a",
		Name:      "to revoke",
		KeyPrefix: plain[:12],
		KeyHash:   hash,
		Status:    apikey.StatusActive,
		CreatedAt: t0,
	})
	mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey, WithClock(func() time.Time { return now }))

	t.Run("KEY-05 returns 404 for unknown key id", func(t *testing.T) {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys/missing/revoke", "", "Bearer "+testAdminKey))
		if rr.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", rr.Code, rr.Body.String())
		}
		assertErrorEnvelope(t, rr, "invalid_request_error", "api_key_not_found")
	})

	t.Run("KEY-06 revokes active key and stays idempotent preserving revoked_at", func(t *testing.T) {
		now = t0.Add(5 * time.Minute)
		rr1 := httptest.NewRecorder()
		mux.ServeHTTP(rr1, newAdminReq(http.MethodPost, "/admin/keys/k-rev/revoke", "", "Bearer "+testAdminKey))
		if rr1.Code != http.StatusOK {
			t.Fatalf("first revoke status = %d, want 200; body=%s", rr1.Code, rr1.Body.String())
		}
		raw1 := rr1.Body.String()
		if strings.Contains(raw1, plain) || strings.Contains(raw1, hash) || strings.Contains(raw1, "key_hash") || strings.Contains(raw1, "api_key") {
			t.Fatalf("KEY-04 revoke response leaked secrets: %s", raw1)
		}

		var rec1 apikey.Record
		if err := json.Unmarshal(rr1.Body.Bytes(), &rec1); err != nil {
			t.Fatalf("decode revoke response: %v", err)
		}
		if rec1.Status != apikey.StatusRevoked || rec1.RevokedAt == nil || !rec1.RevokedAt.Equal(now) {
			t.Fatalf("unexpected revoked record: %+v", rec1)
		}

		firstRevokedAt := *rec1.RevokedAt
		now = t0.Add(30 * time.Minute)
		rr2 := httptest.NewRecorder()
		mux.ServeHTTP(rr2, newAdminReq(http.MethodPost, "/admin/keys/k-rev/revoke", "", "Bearer "+testAdminKey))
		if rr2.Code != http.StatusOK {
			t.Fatalf("second revoke status = %d, want 200; body=%s", rr2.Code, rr2.Body.String())
		}
		var rec2 apikey.Record
		if err := json.Unmarshal(rr2.Body.Bytes(), &rec2); err != nil {
			t.Fatalf("decode second revoke response: %v", err)
		}
		if rec2.RevokedAt == nil || !rec2.RevokedAt.Equal(firstRevokedAt) {
			t.Fatalf("revoked_at changed on idempotent revoke: got %v, want %v", rec2.RevokedAt, firstRevokedAt)
		}
	})

	t.Run("KEY-06 revoke requires admin key", func(t *testing.T) {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys/k-rev/revoke", "", "Bearer wrong"))
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rr.Code)
		}
		assertErrorEnvelope(t, rr, "authentication_error", "invalid_admin_key")
	})
}

func TestKEY07StorageUnavailableReturns503(t *testing.T) {
	dbErr := errors.New("postgres down")
	store := newMemoryKeyStore()
	store.saveErr = dbErr
	store.listErr = dbErr
	store.revErr = dbErr
	mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey)

	for _, tc := range []struct {
		name   string
		method string
		target string
		body   string
	}{
		{name: "create", method: http.MethodPost, target: "/admin/keys", body: `{"tenant_id":"t1","name":"k1"}`},
		{name: "list", method: http.MethodGet, target: "/admin/keys"},
		{name: "revoke", method: http.MethodPost, target: "/admin/keys/k1/revoke"},
	} {
		t.Run("KEY-07 "+tc.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, newAdminReq(tc.method, tc.target, tc.body, "Bearer "+testAdminKey))
			if rr.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rr.Code, rr.Body.String())
			}
			assertErrorEnvelope(t, rr, "server_error", "storage_unavailable")
		})
	}
}

func TestRL03AndRL04AdminRateLimitFields(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	t.Run("RL-03 persists and returns rpm_limit and tpm_limit across create, list, and revoke", func(t *testing.T) {
		store := newMemoryKeyStore()
		mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey, WithClock(func() time.Time { return now }))

		// Custom positive overrides
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys", `{"tenant_id":"t1","name":"custom","rpm_limit":15,"tpm_limit":5000}`, "Bearer "+testAdminKey))
		if rr.Code != http.StatusCreated {
			t.Fatalf("create custom status = %d, want 201; body=%s", rr.Code, rr.Body.String())
		}
		var created apikey.CreateResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode custom create: %v", err)
		}
		if created.RPMLimit == nil || *created.RPMLimit != 15 || created.TPMLimit == nil || *created.TPMLimit != 5000 {
			t.Fatalf("create returned rpm=%v tpm=%v, want 15/5000", created.RPMLimit, created.TPMLimit)
		}

		// Omitted / explicit null values
		rrNull := httptest.NewRecorder()
		mux.ServeHTTP(rrNull, newAdminReq(http.MethodPost, "/admin/keys", `{"tenant_id":"t1","name":"defaults","tpm_limit":null}`, "Bearer "+testAdminKey))
		if rrNull.Code != http.StatusCreated {
			t.Fatalf("create null status = %d, want 201; body=%s", rrNull.Code, rrNull.Body.String())
		}
		var createdNull map[string]any
		if err := json.Unmarshal(rrNull.Body.Bytes(), &createdNull); err != nil {
			t.Fatalf("decode null create: %v", err)
		}
		if v, ok := createdNull["rpm_limit"]; !ok || v != nil {
			t.Errorf("expected explicit rpm_limit:null in create response, got ok=%v v=%v", ok, v)
		}
		if v, ok := createdNull["tpm_limit"]; !ok || v != nil {
			t.Errorf("expected explicit tpm_limit:null in create response, got ok=%v v=%v", ok, v)
		}

		// List preserves overrides and nulls
		rrList := httptest.NewRecorder()
		mux.ServeHTTP(rrList, newAdminReq(http.MethodGet, "/admin/keys?tenant_id=t1", "", "Bearer "+testAdminKey))
		if rrList.Code != http.StatusOK {
			t.Fatalf("list status = %d, want 200; body=%s", rrList.Code, rrList.Body.String())
		}
		var listResp apikey.ListResponse
		if err := json.Unmarshal(rrList.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		var foundCustom, foundDefault bool
		for _, rec := range listResp.Data {
			if rec.ID == created.ID && rec.RPMLimit != nil && *rec.RPMLimit == 15 && rec.TPMLimit != nil && *rec.TPMLimit == 5000 {
				foundCustom = true
			}
			if rec.Name == "defaults" && rec.RPMLimit == nil && rec.TPMLimit == nil {
				foundDefault = true
			}
		}
		if !foundCustom || !foundDefault {
			t.Fatalf("list missing expected rate limit fields: %+v", listResp.Data)
		}

		// Revoke returns persisted overrides
		rrRev := httptest.NewRecorder()
		mux.ServeHTTP(rrRev, newAdminReq(http.MethodPost, "/admin/keys/"+created.ID+"/revoke", "", "Bearer "+testAdminKey))
		if rrRev.Code != http.StatusOK {
			t.Fatalf("revoke status = %d, want 200; body=%s", rrRev.Code, rrRev.Body.String())
		}
		var revoked apikey.Record
		if err := json.Unmarshal(rrRev.Body.Bytes(), &revoked); err != nil {
			t.Fatalf("decode revoke: %v", err)
		}
		if revoked.RPMLimit == nil || *revoked.RPMLimit != 15 || revoked.TPMLimit == nil || *revoked.TPMLimit != 5000 {
			t.Errorf("revoke returned rpm=%v tpm=%v, want 15/5000", revoked.RPMLimit, revoked.TPMLimit)
		}
	})

	t.Run("RL-04 rejects non-null rpm_limit or tpm_limit <= 0 or > 2147483647 with 400", func(t *testing.T) {
		store := newMemoryKeyStore()
		mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey, WithClock(func() time.Time { return now }))

		for _, tc := range []struct {
			name string
			body string
		}{
			{name: "rpm zero", body: `{"tenant_id":"t1","name":"k","rpm_limit":0}`},
			{name: "rpm negative", body: `{"tenant_id":"t1","name":"k","rpm_limit":-1}`},
			{name: "rpm over int32", body: `{"tenant_id":"t1","name":"k","rpm_limit":2147483648}`},
			{name: "tpm zero", body: `{"tenant_id":"t1","name":"k","tpm_limit":0}`},
			{name: "tpm negative", body: `{"tenant_id":"t1","name":"k","tpm_limit":-10}`},
			{name: "tpm over int32", body: `{"tenant_id":"t1","name":"k","tpm_limit":2147483648}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys", tc.body, "Bearer "+testAdminKey))
				if rr.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body=%s", rr.Code, rr.Body.String())
				}
				assertErrorEnvelope(t, rr, "invalid_request_error", "invalid_request")
			})
		}
		if len(store.records) != 0 {
			t.Errorf("expected 0 stored keys after invalid requests, got %d", len(store.records))
		}
	})
}

func TestBUD03BUD04AdminKeyBudget(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	t.Run("BUD-03 persists and returns monthly_budget_micro_usd on create, list, and revoke", func(t *testing.T) {
		store := newMemoryKeyStore()
		mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey, WithClock(func() time.Time { return now }))

		rrCreate := httptest.NewRecorder()
		mux.ServeHTTP(rrCreate, newAdminReq(http.MethodPost, "/admin/keys", `{"tenant_id":"t1","name":"capped","monthly_budget_micro_usd":5000000}`, "Bearer "+testAdminKey))
		if rrCreate.Code != http.StatusCreated {
			t.Fatalf("create status = %d, want 201; body=%s", rrCreate.Code, rrCreate.Body.String())
		}
		var created apikey.CreateResponse
		if err := json.Unmarshal(rrCreate.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode create: %v", err)
		}
		if created.MonthlyBudgetMicroUSD == nil || *created.MonthlyBudgetMicroUSD != 5_000_000 {
			t.Fatalf("created budget = %v, want 5000000", created.MonthlyBudgetMicroUSD)
		}

		rrNull := httptest.NewRecorder()
		mux.ServeHTTP(rrNull, newAdminReq(http.MethodPost, "/admin/keys", `{"tenant_id":"t1","name":"unlimited","monthly_budget_micro_usd":null}`, "Bearer "+testAdminKey))
		if rrNull.Code != http.StatusCreated {
			t.Fatalf("create null status = %d, want 201; body=%s", rrNull.Code, rrNull.Body.String())
		}

		rrList := httptest.NewRecorder()
		mux.ServeHTTP(rrList, newAdminReq(http.MethodGet, "/admin/keys", "", "Bearer "+testAdminKey))
		if rrList.Code != http.StatusOK {
			t.Fatalf("list status = %d, want 200", rrList.Code)
		}
		var listResp apikey.ListResponse
		if err := json.Unmarshal(rrList.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		var foundCapped, foundUnlimited bool
		for _, rec := range listResp.Data {
			if rec.ID == created.ID && rec.MonthlyBudgetMicroUSD != nil && *rec.MonthlyBudgetMicroUSD == 5_000_000 {
				foundCapped = true
			}
			if rec.Name == "unlimited" && rec.MonthlyBudgetMicroUSD == nil {
				foundUnlimited = true
			}
		}
		if !foundCapped || !foundUnlimited {
			t.Fatalf("list missing expected budget fields: %+v", listResp.Data)
		}

		rrRev := httptest.NewRecorder()
		mux.ServeHTTP(rrRev, newAdminReq(http.MethodPost, "/admin/keys/"+created.ID+"/revoke", "", "Bearer "+testAdminKey))
		if rrRev.Code != http.StatusOK {
			t.Fatalf("revoke status = %d, want 200; body=%s", rrRev.Code, rrRev.Body.String())
		}
		var revoked apikey.Record
		if err := json.Unmarshal(rrRev.Body.Bytes(), &revoked); err != nil {
			t.Fatalf("decode revoke: %v", err)
		}
		if revoked.MonthlyBudgetMicroUSD == nil || *revoked.MonthlyBudgetMicroUSD != 5_000_000 {
			t.Errorf("revoke budget = %v, want 5000000", revoked.MonthlyBudgetMicroUSD)
		}
	})

	t.Run("BUD-04 rejects non-null monthly_budget_micro_usd <= 0 or > 9000000000000 with 400", func(t *testing.T) {
		store := newMemoryKeyStore()
		mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey, WithClock(func() time.Time { return now }))

		for _, tc := range []struct {
			name string
			body string
		}{
			{name: "zero", body: `{"tenant_id":"t1","name":"k","monthly_budget_micro_usd":0}`},
			{name: "negative", body: `{"tenant_id":"t1","name":"k","monthly_budget_micro_usd":-1}`},
			{name: "over max", body: `{"tenant_id":"t1","name":"k","monthly_budget_micro_usd":9000000000001}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys", tc.body, "Bearer "+testAdminKey))
				if rr.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body=%s", rr.Code, rr.Body.String())
				}
				assertErrorEnvelope(t, rr, "invalid_request_error", "invalid_request")
			})
		}
		if len(store.records) != 0 {
			t.Errorf("expected 0 stored keys after invalid budgets, got %d", len(store.records))
		}
	})
}

func TestPII03PII04AdminKeyPIIPolicy(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	t.Run("PII-03 persists canonical pii_policy and returns it on create, list, and revoke", func(t *testing.T) {
		store := newMemoryKeyStore()
		mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey, WithClock(func() time.Time { return now }))

		rrCreate := httptest.NewRecorder()
		mux.ServeHTTP(rrCreate, newAdminReq(http.MethodPost, "/admin/keys", `{"tenant_id":"t1","name":"redacted","pii_policy":" Redact "}`, "Bearer "+testAdminKey))
		if rrCreate.Code != http.StatusCreated {
			t.Fatalf("create status = %d, want 201; body=%s", rrCreate.Code, rrCreate.Body.String())
		}
		var created apikey.CreateResponse
		if err := json.Unmarshal(rrCreate.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode create: %v", err)
		}
		if created.PIIPolicy == nil || *created.PIIPolicy != "redact" {
			t.Fatalf("created pii_policy = %v, want redact", created.PIIPolicy)
		}

		rrNull := httptest.NewRecorder()
		mux.ServeHTTP(rrNull, newAdminReq(http.MethodPost, "/admin/keys", `{"tenant_id":"t1","name":"inherit-null","pii_policy":null}`, "Bearer "+testAdminKey))
		if rrNull.Code != http.StatusCreated {
			t.Fatalf("create null status = %d, want 201; body=%s", rrNull.Code, rrNull.Body.String())
		}

		rrOmit := httptest.NewRecorder()
		mux.ServeHTTP(rrOmit, newAdminReq(http.MethodPost, "/admin/keys", `{"tenant_id":"t1","name":"inherit-omit"}`, "Bearer "+testAdminKey))
		if rrOmit.Code != http.StatusCreated {
			t.Fatalf("create omit status = %d, want 201; body=%s", rrOmit.Code, rrOmit.Body.String())
		}

		rrList := httptest.NewRecorder()
		mux.ServeHTTP(rrList, newAdminReq(http.MethodGet, "/admin/keys", "", "Bearer "+testAdminKey))
		if rrList.Code != http.StatusOK {
			t.Fatalf("list status = %d, want 200", rrList.Code)
		}
		var listResp apikey.ListResponse
		if err := json.Unmarshal(rrList.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		var foundRedact, foundNull, foundOmit bool
		for _, rec := range listResp.Data {
			if rec.ID == created.ID && rec.PIIPolicy != nil && *rec.PIIPolicy == "redact" {
				foundRedact = true
			}
			if rec.Name == "inherit-null" && rec.PIIPolicy == nil {
				foundNull = true
			}
			if rec.Name == "inherit-omit" && rec.PIIPolicy == nil {
				foundOmit = true
			}
		}
		if !foundRedact || !foundNull || !foundOmit {
			t.Fatalf("list missing expected pii_policy fields: %+v", listResp.Data)
		}

		rrRev := httptest.NewRecorder()
		mux.ServeHTTP(rrRev, newAdminReq(http.MethodPost, "/admin/keys/"+created.ID+"/revoke", "", "Bearer "+testAdminKey))
		if rrRev.Code != http.StatusOK {
			t.Fatalf("revoke status = %d, want 200; body=%s", rrRev.Code, rrRev.Body.String())
		}
		var revoked apikey.Record
		if err := json.Unmarshal(rrRev.Body.Bytes(), &revoked); err != nil {
			t.Fatalf("decode revoke: %v", err)
		}
		if revoked.PIIPolicy == nil || *revoked.PIIPolicy != "redact" {
			t.Errorf("revoke pii_policy = %v, want redact", revoked.PIIPolicy)
		}
	})

	t.Run("PII-04 rejects blank or unknown non-null pii_policy with 400", func(t *testing.T) {
		store := newMemoryKeyStore()
		mux := NewMux(newTestExecutor(t, provider.NewMock(provider.MockConfig{})), store, testAdminKey, WithClock(func() time.Time { return now }))

		for _, tc := range []struct {
			name string
			body string
		}{
			{name: "empty", body: `{"tenant_id":"t1","name":"k","pii_policy":""}`},
			{name: "whitespace", body: `{"tenant_id":"t1","name":"k","pii_policy":"   "}`},
			{name: "unknown", body: `{"tenant_id":"t1","name":"k","pii_policy":"warn"}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, newAdminReq(http.MethodPost, "/admin/keys", tc.body, "Bearer "+testAdminKey))
				if rr.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400; body=%s", rr.Code, rr.Body.String())
				}
				assertErrorEnvelope(t, rr, "invalid_request_error", "invalid_request")
			})
		}
		if len(store.records) != 0 {
			t.Errorf("expected 0 stored keys after invalid pii_policy, got %d", len(store.records))
		}
	})
}
