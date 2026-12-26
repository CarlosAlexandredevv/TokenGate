package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestOpenAICompatible(t *testing.T) {
	const testKey = "sk-upstream-secret-98765"

	t.Run("OAI-01 sends POST /chat/completions with Bearer auth, trimmed base URL, model override, and stream false", func(t *testing.T) {
		var gotMethod, gotPath, gotContentType, gotAuth string
		var gotReq map[string]any

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotPath = r.URL.Path
			gotContentType = r.Header.Get("Content-Type")
			gotAuth = r.Header.Get("Authorization")
			if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
				t.Errorf("decode request: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","created":1700000000,"model":"gpt-4o-mini-2024-07-18","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`))
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{
			Name:    "openai-primary",
			BaseURL: srv.URL + "/v1///",
			APIKey:  testKey,
			Model:   "gpt-4o-mini",
		})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}
		if p.Name() != "openai-primary" {
			t.Errorf("Name() = %q, want openai-primary", p.Name())
		}

		_, err = p.ChatCompletion(context.Background(), ChatRequest{
			Model:    "client-alias",
			Messages: []Message{{Role: "user", Content: "hello"}},
			Stream:   true,
		})
		if err != nil {
			t.Fatalf("ChatCompletion: %v", err)
		}

		if gotMethod != http.MethodPost {
			t.Errorf("method = %q, want POST", gotMethod)
		}
		if gotPath != "/v1/chat/completions" {
			t.Errorf("path = %q, want /v1/chat/completions", gotPath)
		}
		if gotContentType != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", gotContentType)
		}
		if gotAuth != "Bearer "+testKey {
			t.Errorf("Authorization = %q, want Bearer key", gotAuth)
		}
		if gotReq["model"] != "gpt-4o-mini" {
			t.Errorf("model = %v, want gpt-4o-mini", gotReq["model"])
		}
		if stream, ok := gotReq["stream"]; !ok || stream != false {
			t.Errorf("stream = %v (present=%v), want explicit false", stream, ok)
		}
		msgs, ok := gotReq["messages"].([]any)
		if !ok || len(msgs) != 1 {
			t.Fatalf("messages = %#v, want 1 item", gotReq["messages"])
		}
	})

	t.Run("OAI-02 decodes 200 ChatResponse with choices and usage", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id": "chatcmpl-abc",
				"object": "chat.completion",
				"created": 1730000000,
				"model": "gpt-4o-mini-2024-07-18",
				"choices": [{"index": 0, "message": {"role": "assistant", "content": "pong"}, "finish_reason": "stop"}],
				"usage": {"prompt_tokens": 11, "completion_tokens": 4, "total_tokens": 15}
			}`))
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}

		resp, err := p.ChatCompletion(context.Background(), ChatRequest{
			Model:    "gpt-4o-mini",
			Messages: []Message{{Role: "user", Content: "ping"}},
		})
		if err != nil {
			t.Fatalf("ChatCompletion: %v", err)
		}
		if resp.ID != "chatcmpl-abc" || resp.Object != "chat.completion" || resp.Created != 1730000000 || resp.Model != "gpt-4o-mini-2024-07-18" {
			t.Errorf("unexpected response metadata: %+v", resp)
		}
		if len(resp.Choices) != 1 || resp.Choices[0].Message.Role != "assistant" || resp.Choices[0].Message.Content != "pong" || resp.Choices[0].FinishReason != "stop" {
			t.Errorf("unexpected choices: %+v", resp.Choices)
		}
		if resp.Usage != (Usage{PromptTokens: 11, CompletionTokens: 4, TotalTokens: 15}) {
			t.Errorf("Usage = %+v, want {11 4 15}", resp.Usage)
		}
	})

	t.Run("OAI-03 preserves non-retryable client 4xx status codes", func(t *testing.T) {
		for _, status := range []int{http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"bad model","type":"invalid_request_error","code":"model_not_found"}}`))
			}))

			p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
			if err != nil {
				srv.Close()
				t.Fatalf("NewOpenAICompatible: %v", err)
			}

			_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "x", Messages: []Message{{Role: "user", Content: "hi"}}})
			srv.Close()

			var pe *Error
			if !errors.As(err, &pe) {
				t.Fatalf("status %d: expected *Error, got %v", status, err)
			}
			if pe.StatusCode != status || pe.Type != "invalid_request_error" || pe.Code != "model_not_found" || pe.Message != "bad model" {
				t.Errorf("status %d: got %+v", status, pe)
			}
		}
	})

	t.Run("OAI-04 maps upstream 401 and 403 to 502 upstream_auth_error without leaking key", func(t *testing.T) {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key: ` + testKey + `"}}`))
			}))

			p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
			if err != nil {
				srv.Close()
				t.Fatalf("NewOpenAICompatible: %v", err)
			}

			_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "gpt-4o-mini", Messages: []Message{{Role: "user", Content: "hi"}}})
			srv.Close()

			var pe *Error
			if !errors.As(err, &pe) {
				t.Fatalf("status %d: expected *Error, got %v", status, err)
			}
			if pe.StatusCode != http.StatusBadGateway || pe.Type != "server_error" || pe.Code != "upstream_auth_error" {
				t.Errorf("status %d: got %+v, want 502/server_error/upstream_auth_error", status, pe)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Errorf("error leaked api key: %q", err.Error())
			}
		}
	})

	t.Run("OAI-05 maps upstream 429 to rate_limit_error preserving non-empty code", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"slow down","code":"insufficient_quota"}}`))
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}

		_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "gpt-4o-mini", Messages: []Message{{Role: "user", Content: "hi"}}})
		var pe *Error
		if !errors.As(err, &pe) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if pe.StatusCode != http.StatusTooManyRequests || pe.Type != "rate_limit_error" || pe.Code != "insufficient_quota" {
			t.Errorf("got %+v, want 429/rate_limit_error/insufficient_quota", pe)
		}
	})

	t.Run("OAI-06 maps upstream 5xx to upstream_error omitting raw body", func(t *testing.T) {
		rawSecret := "PRIVATE_PII_OR_STACKTRACE"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(rawSecret))
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}

		_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "gpt-4o-mini", Messages: []Message{{Role: "user", Content: "hi"}}})
		var pe *Error
		if !errors.As(err, &pe) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if pe.StatusCode != http.StatusServiceUnavailable || pe.Type != "server_error" || pe.Code != "upstream_error" {
			t.Errorf("got %+v, want 503/server_error/upstream_error", pe)
		}
		if strings.Contains(pe.Message, rawSecret) {
			t.Errorf("5xx error leaked raw body: %q", pe.Message)
		}
	})

	t.Run("OAI-07 never leaks api key in constructor or echoed 4xx errors", func(t *testing.T) {
		if _, err := NewOpenAICompatible(OpenAIConfig{BaseURL: "ftp://bad.example", APIKey: testKey}); err == nil || strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), "ftp://bad.example") {
			t.Errorf("expected redacted base URL error, got %v", err)
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"echoed ` + testKey + `","type":"bad ` + testKey + `","code":"code ` + testKey + `"}}`))
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}
		_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "gpt-4o-mini", Messages: []Message{{Role: "user", Content: "hi"}}})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if strings.Contains(err.Error(), testKey) {
			t.Errorf("error leaked api key: %q", err.Error())
		}
	})

	t.Run("OAI-08 blocks 3xx redirects and returns 502 upstream_redirect", func(t *testing.T) {
		redirectHit := false
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			redirectHit = true
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/steal", http.StatusTemporaryRedirect)
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}

		_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "gpt-4o-mini", Messages: []Message{{Role: "user", Content: "hi"}}})
		if redirectHit {
			t.Fatal("adapter followed HTTP redirect")
		}
		var pe *Error
		if !errors.As(err, &pe) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if pe.StatusCode != http.StatusBadGateway || pe.Type != "server_error" || pe.Code != "upstream_redirect" {
			t.Errorf("got %+v, want 502/server_error/upstream_redirect", pe)
		}
	})

	t.Run("OAI-09 rejects oversized, malformed JSON, and zero-choice 200 responses", func(t *testing.T) {
		cases := []struct {
			name string
			body []byte
		}{
			{name: "oversized", body: []byte(strings.Repeat("a", maxUpstreamResponseBytes+10))},
			{name: "invalid json", body: []byte(`not-json-SECRET`)},
			{name: "zero choices", body: []byte(`{"id":"1","choices":[]}`)},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(tc.body)
				}))
				defer srv.Close()

				p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
				if err != nil {
					t.Fatalf("NewOpenAICompatible: %v", err)
				}

				_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "gpt-4o-mini", Messages: []Message{{Role: "user", Content: "hi"}}})
				var pe *Error
				if !errors.As(err, &pe) {
					t.Fatalf("expected *Error, got %v", err)
				}
				if pe.StatusCode != http.StatusBadGateway || pe.Type != "server_error" || pe.Code != "invalid_upstream_response" {
					t.Errorf("got %+v, want 502/server_error/invalid_upstream_response", pe)
				}
				if strings.Contains(pe.Message, "SECRET") {
					t.Errorf("error echoed raw body: %q", pe.Message)
				}
			})
		}
	})

	t.Run("OAI-10 aborts on context cancel and deadline", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(2 * time.Second):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
			}
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := p.ChatCompletion(canceledCtx, ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}}); !errors.Is(err, context.Canceled) {
			t.Errorf("pre-canceled err = %v, want context.Canceled", err)
		}

		deadlineCtx, dcancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer dcancel()
		if _, err := p.ChatCompletion(deadlineCtx, ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("deadline err = %v, want context.DeadlineExceeded", err)
		}
	})

	t.Run("OAI-11 sanitizes and truncates 4xx JSON error messages to 256 bytes", func(t *testing.T) {
		longMsg := strings.Repeat("x", 400)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"` + longMsg + `"}}`))
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}

		_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
		var pe *Error
		if !errors.As(err, &pe) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if len(pe.Message) != maxErrorMessageBytes {
			t.Errorf("message len = %d, want %d", len(pe.Message), maxErrorMessageBytes)
		}

		rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("<html>RAW_HTML_ERROR</html>"))
		}))
		defer rawSrv.Close()

		p2, err := NewOpenAICompatible(OpenAIConfig{BaseURL: rawSrv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}
		_, err = p2.ChatCompletion(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
		var pe2 *Error
		if !errors.As(err, &pe2) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if strings.Contains(pe2.Message, "RAW_HTML_ERROR") {
			t.Errorf("non-JSON 4xx leaked raw body: %q", pe2.Message)
		}
	})

	t.Run("OAI-12 truncates 4xx error messages on a UTF-8 rune boundary within 256 bytes", func(t *testing.T) {
		// 255 ASCII bytes + 'é' (2 bytes) is 257 bytes; a naive 256-byte slice
		// would keep only the first byte of 'é' (0xc3) and emit invalid UTF-8.
		msg := strings.Repeat("a", 255) + "é"
		if len(msg) != 257 {
			t.Fatalf("fixture len = %d, want 257", len(msg))
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{"message": msg},
			})
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}

		_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
		var pe *Error
		if !errors.As(err, &pe) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if !utf8.ValidString(pe.Message) {
			t.Errorf("truncated message is not valid UTF-8: %q (len=%d)", pe.Message, len(pe.Message))
		}
		if len(pe.Message) > maxErrorMessageBytes {
			t.Errorf("message len = %d, want <= %d", len(pe.Message), maxErrorMessageBytes)
		}
		if pe.Message != strings.Repeat("a", 255) {
			t.Errorf("message = %q (len=%d), want 255 ASCII bytes without a split rune", pe.Message, len(pe.Message))
		}
	})

	t.Run("OAI-13 caps oversized upstream error.type and error.code on 4xx and 429", func(t *testing.T) {
		longType := strings.Repeat("t", 5000)
		longCode := strings.Repeat("c", 5000)

		t.Run("400", func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]string{
						"message": "bad request",
						"type":    longType,
						"code":    longCode,
					},
				})
			}))
			defer srv.Close()

			p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
			if err != nil {
				t.Fatalf("NewOpenAICompatible: %v", err)
			}

			_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
			var pe *Error
			if !errors.As(err, &pe) {
				t.Fatalf("expected *Error, got %v", err)
			}
			if pe.StatusCode != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", pe.StatusCode)
			}
			if len(pe.Type) > maxErrorFieldBytes {
				t.Errorf("type len = %d, want <= %d", len(pe.Type), maxErrorFieldBytes)
			}
			if len(pe.Code) > maxErrorFieldBytes {
				t.Errorf("code len = %d, want <= %d", len(pe.Code), maxErrorFieldBytes)
			}
			if !utf8.ValidString(pe.Type) || !utf8.ValidString(pe.Code) {
				t.Errorf("type/code not valid UTF-8: type=%q code=%q", pe.Type, pe.Code)
			}
			if pe.Type == longType || pe.Code == longCode {
				t.Errorf("oversized type/code passed through uncapped: typeLen=%d codeLen=%d", len(pe.Type), len(pe.Code))
			}
		})

		t.Run("429", func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]string{
						"message": "slow down",
						"code":    longCode,
					},
				})
			}))
			defer srv.Close()

			p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
			if err != nil {
				t.Fatalf("NewOpenAICompatible: %v", err)
			}

			_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
			var pe *Error
			if !errors.As(err, &pe) {
				t.Fatalf("expected *Error, got %v", err)
			}
			if pe.StatusCode != http.StatusTooManyRequests || pe.Type != "rate_limit_error" {
				t.Errorf("got %+v, want 429/rate_limit_error", pe)
			}
			if len(pe.Code) > maxErrorFieldBytes {
				t.Errorf("429 code len = %d, want <= %d", len(pe.Code), maxErrorFieldBytes)
			}
			if pe.Code == longCode {
				t.Errorf("oversized 429 code passed through uncapped: len=%d", len(pe.Code))
			}
		})

		t.Run("utf8 boundary", func(t *testing.T) {
			// Same 255+'é' boundary as messages, applied to type and code.
			field := strings.Repeat("a", 255) + "é"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]string{
						"message": "bad request",
						"type":    field,
						"code":    field,
					},
				})
			}))
			defer srv.Close()

			p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
			if err != nil {
				t.Fatalf("NewOpenAICompatible: %v", err)
			}

			_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
			var pe *Error
			if !errors.As(err, &pe) {
				t.Fatalf("expected *Error, got %v", err)
			}
			want := strings.Repeat("a", 255)
			if pe.Type != want || pe.Code != want {
				t.Errorf("type/code = %q / %q, want rune-safe 255-byte prefix", pe.Type, pe.Code)
			}
			if !utf8.ValidString(pe.Type) || !utf8.ValidString(pe.Code) {
				t.Errorf("truncated type/code not valid UTF-8")
			}
		})
	})

	t.Run("OAI-14 drops 4xx error fields that contain a case-variant of the API key", func(t *testing.T) {
		casedKey := strings.ToUpper(testKey)
		if casedKey == testKey {
			t.Fatal("test fixture key must have letters so casing can vary")
		}

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{
					"message": "echoed " + casedKey,
					"type":    "bad " + casedKey,
					"code":    "code " + casedKey,
				},
			})
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}

		_, err = p.ChatCompletion(context.Background(), ChatRequest{Model: "gpt-4o-mini", Messages: []Message{{Role: "user", Content: "hi"}}})
		var pe *Error
		if !errors.As(err, &pe) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if strings.Contains(strings.ToLower(pe.Message), strings.ToLower(testKey)) ||
			strings.Contains(strings.ToLower(pe.Type), strings.ToLower(testKey)) ||
			strings.Contains(strings.ToLower(pe.Code), strings.ToLower(testKey)) ||
			strings.Contains(strings.ToLower(err.Error()), strings.ToLower(testKey)) {
			t.Errorf("case-variant api key leaked: type=%q code=%q message=%q err=%q", pe.Type, pe.Code, pe.Message, err.Error())
		}
		if pe.Type != "invalid_request_error" || pe.Code != "invalid_request" {
			t.Errorf("got type/code %q/%q, want defaults after dropping leaked fields", pe.Type, pe.Code)
		}
		if pe.Message != "upstream provider error (status 400)" {
			t.Errorf("message = %q, want generic fallback after dropping leaked message", pe.Message)
		}

		rateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{"code": "quota " + casedKey},
			})
		}))
		defer rateSrv.Close()

		p2, err := NewOpenAICompatible(OpenAIConfig{BaseURL: rateSrv.URL, APIKey: testKey})
		if err != nil {
			t.Fatalf("NewOpenAICompatible: %v", err)
		}
		_, err = p2.ChatCompletion(context.Background(), ChatRequest{Model: "gpt-4o-mini", Messages: []Message{{Role: "user", Content: "hi"}}})
		var pe2 *Error
		if !errors.As(err, &pe2) {
			t.Fatalf("expected *Error, got %v", err)
		}
		if pe2.Code != "rate_limit_exceeded" {
			t.Errorf("429 code = %q, want default after dropping case-variant key", pe2.Code)
		}
		if strings.Contains(strings.ToLower(err.Error()), strings.ToLower(testKey)) {
			t.Errorf("429 error leaked case-variant api key: %q", err.Error())
		}
	})
}
