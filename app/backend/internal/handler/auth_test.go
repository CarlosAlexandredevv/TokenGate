package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
)

func TestAUTH03RevokedAndExpiredKeys(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	payload := `{"model":"mock-gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`

	t.Run("AUTH-03 rejects revoked key without calling upstream", func(t *testing.T) {
		revAt := now.Add(-time.Minute)
		rec := defaultSeedKey()
		rec.Status = apikey.StatusRevoked
		rec.RevokedAt = &revAt

		cp := &countingProvider{name: "mock"}
		mux := NewMux(newTestExecutor(t, cp), newMemoryKeyStore(rec), testAdminKey, WithClock(func() time.Time { return now }))
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAuthedChatReq(payload))

		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", rr.Code, rr.Body.String())
		}
		assertErrorEnvelope(t, rr, "authentication_error", "api_key_revoked")
		if cp.callCount() != 0 {
			t.Errorf("upstream calls = %d, want 0", cp.callCount())
		}
	})

	t.Run("AUTH-03 rejects expired key at exact boundary and past without calling upstream", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			expiresAt time.Time
		}{
			{name: "exact boundary", expiresAt: now},
			{name: "in past", expiresAt: now.Add(-time.Second)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				exp := tc.expiresAt
				rec := defaultSeedKey()
				rec.ExpiresAt = &exp

				cp := &countingProvider{name: "mock"}
				mux := NewMux(newTestExecutor(t, cp), newMemoryKeyStore(rec), testAdminKey, WithClock(func() time.Time { return now }))
				rr := httptest.NewRecorder()
				mux.ServeHTTP(rr, newAuthedChatReq(payload))

				if rr.Code != http.StatusUnauthorized {
					t.Fatalf("status = %d, want 401; body=%s", rr.Code, rr.Body.String())
				}
				assertErrorEnvelope(t, rr, "authentication_error", "api_key_expired")
				if cp.callCount() != 0 {
					t.Errorf("upstream calls = %d, want 0", cp.callCount())
				}
			})
		}
	})

	t.Run("AUTH-03 revoked takes precedence over expired", func(t *testing.T) {
		exp := now.Add(-time.Hour)
		rev := now.Add(-time.Minute)
		rec := defaultSeedKey()
		rec.Status = apikey.StatusRevoked
		rec.RevokedAt = &rev
		rec.ExpiresAt = &exp

		cp := &countingProvider{name: "mock"}
		mux := NewMux(newTestExecutor(t, cp), newMemoryKeyStore(rec), testAdminKey, WithClock(func() time.Time { return now }))
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAuthedChatReq(payload))

		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rr.Code)
		}
		assertErrorEnvelope(t, rr, "authentication_error", "api_key_revoked")
		if cp.callCount() != 0 {
			t.Errorf("upstream calls = %d, want 0", cp.callCount())
		}
	})

	t.Run("AUTH-03 allows key expiring strictly in the future", func(t *testing.T) {
		exp := now.Add(time.Second)
		rec := defaultSeedKey()
		rec.ExpiresAt = &exp

		cp := &countingProvider{name: "mock"}
		mux := NewMux(newTestExecutor(t, cp), newMemoryKeyStore(rec), testAdminKey, WithClock(func() time.Time { return now }))
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAuthedChatReq(payload))

		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rr.Code, rr.Body.String())
		}
		if cp.callCount() != 1 {
			t.Errorf("upstream calls = %d, want 1", cp.callCount())
		}
	})
}

func TestAUTH04ModelScopingAndMissingContextGuard(t *testing.T) {
	t.Run("AUTH-04 rejects disallowed model without calling upstream", func(t *testing.T) {
		rec := defaultSeedKey()
		rec.AllowedModels = []string{"gpt-4o-mini"}

		cp := &countingProvider{name: "mock"}
		mux := NewMux(newTestExecutor(t, cp), newMemoryKeyStore(rec), testAdminKey)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAuthedChatReq(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))

		if rr.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403; body=%s", rr.Code, rr.Body.String())
		}
		assertErrorEnvelope(t, rr, "permission_error", "model_not_allowed")
		if cp.callCount() != 0 {
			t.Errorf("upstream calls = %d, want 0", cp.callCount())
		}
	})

	t.Run("AUTH-04 allows exact trimmed model and wildcard", func(t *testing.T) {
		for _, allowed := range [][]string{{"gpt-4o-mini"}, {"*"}, {}} {
			rec := defaultSeedKey()
			rec.AllowedModels = allowed

			cp := &countingProvider{name: "mock"}
			mux := NewMux(newTestExecutor(t, cp), newMemoryKeyStore(rec), testAdminKey)
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, newAuthedChatReq(`{"model":"  gpt-4o-mini  ","messages":[{"role":"user","content":"hi"}]}`))

			if rr.Code != http.StatusOK {
				t.Fatalf("allowed=%v status = %d, want 200; body=%s", allowed, rr.Code, rr.Body.String())
			}
			if cp.callCount() != 1 {
				t.Errorf("allowed=%v upstream calls = %d, want 1", allowed, cp.callCount())
			}
		}
	})

	t.Run("AUTH-04 direct handler call without key context fails closed", func(t *testing.T) {
		cp := &countingProvider{name: "mock"}
		h := handleChatCompletions(newTestExecutor(t, cp))
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
		rr := httptest.NewRecorder()
		h(rr, req)

		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", rr.Code, rr.Body.String())
		}
		assertErrorEnvelope(t, rr, "authentication_error", "invalid_api_key")
		if cp.callCount() != 0 {
			t.Errorf("upstream calls = %d, want 0", cp.callCount())
		}
	})
}

func TestAUTH05FailClosedOnStoreError(t *testing.T) {
	payload := `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`

	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "connection error", err: errors.New("connection refused")},
		{name: "deadline exceeded", err: context.DeadlineExceeded},
	} {
		t.Run("AUTH-05 "+tc.name, func(t *testing.T) {
			store := newMemoryKeyStore(defaultSeedKey())
			store.getErr = tc.err

			cp := &countingProvider{name: "mock"}
			mux := NewMux(newTestExecutor(t, cp), store, testAdminKey)
			rr := httptest.NewRecorder()
			mux.ServeHTTP(rr, newAuthedChatReq(payload))

			if rr.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body=%s", rr.Code, rr.Body.String())
			}
			assertErrorEnvelope(t, rr, "server_error", "auth_unavailable")
			if cp.callCount() != 0 {
				t.Errorf("upstream calls = %d, want 0", cp.callCount())
			}
		})
	}
}

func TestOBS01LogsIdentityWithoutSecrets(t *testing.T) {
	t.Run("OBS-01 logs tenant and key identity without secrets", func(t *testing.T) {
		var logBuf bytes.Buffer
		prevLogger := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		t.Cleanup(func() { slog.SetDefault(prevLogger) })

		seed := defaultSeedKey()
		store := newMemoryKeyStore(seed)
		cp := &countingProvider{name: "mock"}
		mux := NewMux(newTestExecutor(t, cp), store, testAdminKey)

		// 1. Authenticated chat success
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, newAuthedChatReq(`{"model":"mock-gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
		if rr.Code != http.StatusOK {
			t.Fatalf("chat status = %d, want 200", rr.Code)
		}

		// 2. Invalid API key
		badKey := "sk-gw-invalid-secret-never-log-000000000000"
		reqBad := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"mock","messages":[{"role":"user","content":"hi"}]}`))
		reqBad.Header.Set("Authorization", "Bearer "+badKey)
		mux.ServeHTTP(httptest.NewRecorder(), reqBad)

		// 3. Admin auth failure
		badAdmin := "wrong-admin-secret-never-log"
		mux.ServeHTTP(httptest.NewRecorder(), newAdminReq(http.MethodGet, "/admin/keys", "", "Bearer "+badAdmin))

		// 4. Admin create success
		rrCreate := httptest.NewRecorder()
		mux.ServeHTTP(rrCreate, newAdminReq(http.MethodPost, "/admin/keys", `{"tenant_id":"t-obs","name":"obs key"}`, "Bearer "+testAdminKey))
		if rrCreate.Code != http.StatusCreated {
			t.Fatalf("create status = %d, want 201", rrCreate.Code)
		}
		var created apikey.CreateResponse
		if err := json.Unmarshal(rrCreate.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode created response: %v", err)
		}

		// 5. Revoke path containing a secret key or admin token (unauth 401 and auth 404)
		pathSecret := "sk-gw-SUPERSECRETKEYVALUE1234567890"
		mux.ServeHTTP(httptest.NewRecorder(), newAdminReq(http.MethodPost, "/admin/keys/"+pathSecret+"/revoke", "", ""))
		mux.ServeHTTP(httptest.NewRecorder(), newAdminReq(http.MethodPost, "/admin/keys/"+pathSecret+"/revoke", "", "Bearer "+testAdminKey))
		mux.ServeHTTP(httptest.NewRecorder(), newAdminReq(http.MethodPost, "/admin/keys/"+testAdminKey+"/revoke", "", ""))

		logs := logBuf.String()
		for _, want := range []string{`"tenant_id":"tenant-1"`, `"key_id":"key-test-1"`, `"key_prefix":"` + testKeyPrefix + `"`} {
			if !strings.Contains(logs, want) {
				t.Errorf("OBS-01 log missing %s: %s", want, logs)
			}
		}

		for _, secret := range []string{testAPIKey, seed.KeyHash, badKey, apikey.Hash(badKey), testAdminKey, badAdmin, created.APIKey, pathSecret} {
			if strings.Contains(logs, secret) {
				t.Errorf("OBS-01 log leaked secret %q: %s", secret, logs)
			}
		}
		for _, rec := range store.records {
			if strings.Contains(logs, rec.KeyHash) {
				t.Errorf("OBS-01 log leaked stored key_hash %q", rec.KeyHash)
			}
		}
	})
}
