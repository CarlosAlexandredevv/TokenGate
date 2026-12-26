package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/apikey"
	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/config"
	"github.com/CarlosAlexandredevv/TokenGate/internal/fallback"
	"github.com/CarlosAlexandredevv/TokenGate/internal/handler"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
)

type recordingBreaker struct {
	failures  []string
	successes []string
}

func (b *recordingBreaker) Allow(context.Context, string) (breaker.Permit, error) {
	return breaker.Permit{Allowed: true}, nil
}

func (b *recordingBreaker) RecordSuccess(_ context.Context, name, _ string) error {
	b.successes = append(b.successes, name)
	return nil
}

func (b *recordingBreaker) RecordFailure(_ context.Context, name, _ string) error {
	b.failures = append(b.failures, name)
	return nil
}

func (b *recordingBreaker) ReleaseProbe(context.Context, string, string) error {
	return nil
}

type staticKeyStore struct{ rec apikey.Record }

func (s staticKeyStore) Create(context.Context, apikey.Record) (apikey.Record, error) {
	return apikey.Record{}, nil
}
func (s staticKeyStore) List(context.Context, string) ([]apikey.Record, error) { return nil, nil }
func (s staticKeyStore) Revoke(context.Context, string, time.Time) (apikey.Record, error) {
	return apikey.Record{}, nil
}
func (s staticKeyStore) GetByHash(context.Context, string) (apikey.Record, error) {
	return s.rec, nil
}

func TestBuildProvidersAndMixedChain(t *testing.T) {
	const upstreamSecret = "sk-provider-secret-do-not-log"

	t.Run("WIRE-01 preserves chain order and falls back on upstream 401 while keeping client 400 non-retryable", func(t *testing.T) {
		status := http.StatusUnauthorized
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream error ` + upstreamSecret + `"}}`))
		}))
		defer srv.Close()

		cfg := config.Config{
			FallbackChain: []string{"openai-primary", "mock-fallback"},
			Targets: map[string]config.TargetConfig{
				"openai-primary": {
					Type:    "openai",
					BaseURL: srv.URL,
					APIKey:  upstreamSecret,
					Model:   "gpt-4o-mini",
				},
				"mock-fallback": {
					Type:         "mock",
					ResponseText: "fallback answer",
				},
			},
		}

		providers, err := buildProviders(cfg)
		if err != nil {
			t.Fatalf("buildProviders: %v", err)
		}
		if len(providers) != 2 || providers[0].Name() != "openai-primary" || providers[1].Name() != "mock-fallback" {
			t.Fatalf("unexpected providers: %+v", providers)
		}

		br := &recordingBreaker{}
		exec, err := fallback.New(fallback.Config{AttemptTimeout: 2 * time.Second}, providers, br)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}

		res, err := exec.Execute(context.Background(), provider.ChatRequest{
			Model:    "gpt-4o-mini",
			Messages: []provider.Message{{Role: "user", Content: "hello"}},
		})
		if err != nil {
			t.Fatalf("Execute(401->mock): %v", err)
		}
		if res.Provider != "mock-fallback" || res.FallbackCount != 1 {
			t.Errorf("got provider=%q fallback_count=%d, want mock-fallback/1", res.Provider, res.FallbackCount)
		}
		if len(br.failures) != 1 || br.failures[0] != "openai-primary" {
			t.Errorf("breaker failures = %v, want [openai-primary]", br.failures)
		}

		status = http.StatusBadRequest
		br.failures = nil
		_, err = exec.Execute(context.Background(), provider.ChatRequest{
			Model:    "gpt-4o-mini",
			Messages: []provider.Message{{Role: "user", Content: "hello"}},
		})
		var pe *provider.Error
		if !errors.As(err, &pe) || pe.StatusCode != http.StatusBadRequest {
			t.Fatalf("Execute(400): got err=%v, want 400 *provider.Error", err)
		}
		if len(br.failures) != 0 {
			t.Errorf("client 400 must not record breaker failure, got %v", br.failures)
		}
	})

	t.Run("OBS-01 omits provider secret, prompt, completion, and raw upstream body from gateway logs", func(t *testing.T) {
		const (
			promptPII   = "CPF 123.456.789-00"
			replyPII    = "SECRET_REPLY_CONTENT"
			rawBodyText = "RAW_UPSTREAM_BODY_TEXT"
		)

		var logBuf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
		defer slog.SetDefault(prev)

		status := http.StatusOK
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			if status == http.StatusOK {
				_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","created":1,"model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"` + replyPII + `"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
				return
			}
			_, _ = w.Write([]byte(rawBodyText + " " + upstreamSecret))
		}))
		defer srv.Close()

		providers, err := buildProviders(config.Config{
			FallbackChain: []string{"openai-primary"},
			Targets: map[string]config.TargetConfig{
				"openai-primary": {Type: "openai", BaseURL: srv.URL, APIKey: upstreamSecret},
			},
		})
		if err != nil {
			t.Fatalf("buildProviders: %v", err)
		}
		exec, err := fallback.New(fallback.Config{AttemptTimeout: 2 * time.Second}, providers, nil)
		if err != nil {
			t.Fatalf("fallback.New: %v", err)
		}

		mux := handler.NewMux(exec, staticKeyStore{rec: apikey.Record{
			ID: "k1", TenantID: "t1", KeyPrefix: "sk-gw-123456", Status: apikey.StatusActive,
		}}, "admin-secret")

		body := `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"` + promptPII + `"}]}`
		for _, code := range []int{http.StatusOK, http.StatusInternalServerError} {
			status = code
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer sk-gw-client-token")
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != code {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, code, rec.Body.String())
			}
		}

		logs := logBuf.String()
		for _, forbidden := range []string{upstreamSecret, promptPII, replyPII, rawBodyText} {
			if strings.Contains(logs, forbidden) {
				t.Errorf("gateway logs leaked %q: %s", forbidden, logs)
			}
		}
	})
}
