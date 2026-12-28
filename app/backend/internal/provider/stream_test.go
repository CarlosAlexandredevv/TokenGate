package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMockChatCompletionStream(t *testing.T) {
	t.Run("streams deterministic chunks with final usage chunk matching ChatCompletion", func(t *testing.T) {
		m := NewMock(MockConfig{
			Name:         "mock-stream",
			ResponseText: "Hello streaming world from TokenGate",
		})
		req := ChatRequest{
			Model:    "gpt-4o-mini",
			Messages: []Message{{Role: "user", Content: "say hello"}},
			Stream:   true,
		}

		nonStream, err := m.ChatCompletion(context.Background(), req)
		if err != nil {
			t.Fatalf("ChatCompletion err = %v", err)
		}

		stream, err := m.ChatCompletionStream(context.Background(), req)
		if err != nil {
			t.Fatalf("ChatCompletionStream err = %v", err)
		}
		defer func() { _ = stream.Close() }()

		var (
			assembled    strings.Builder
			chunkID      string
			sawRole      bool
			sawFinish    bool
			gotUsage     *Usage
			contentCount int
		)
		for {
			chunk, err := stream.Next(context.Background())
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("Next err = %v", err)
			}
			if chunk.Object != "chat.completion.chunk" {
				t.Errorf("chunk.Object = %q, want chat.completion.chunk", chunk.Object)
			}
			if chunkID == "" {
				chunkID = chunk.ID
			} else if chunk.ID != chunkID {
				t.Errorf("chunk.ID changed from %q to %q", chunkID, chunk.ID)
			}
			if chunk.Model != req.Model {
				t.Errorf("chunk.Model = %q, want %q", chunk.Model, req.Model)
			}
			for _, ch := range chunk.Choices {
				if ch.Delta.Role == "assistant" {
					sawRole = true
				}
				if ch.Delta.Content != "" {
					contentCount++
					assembled.WriteString(ch.Delta.Content)
				}
				if ch.FinishReason != nil && *ch.FinishReason == "stop" {
					sawFinish = true
				}
			}
			if chunk.Usage != nil {
				u := *chunk.Usage
				gotUsage = &u
			}
		}

		if assembled.String() != "Hello streaming world from TokenGate" {
			t.Errorf("assembled = %q, want %q", assembled.String(), "Hello streaming world from TokenGate")
		}
		if contentCount < 2 {
			t.Errorf("contentCount = %d, want >= 2", contentCount)
		}
		if !sawRole || !sawFinish {
			t.Errorf("sawRole=%v sawFinish=%v, want both true", sawRole, sawFinish)
		}
		if gotUsage == nil {
			t.Fatal("expected final usage chunk, got nil")
		}
		if *gotUsage != nonStream.Usage {
			t.Errorf("stream usage = %+v, want %+v", *gotUsage, nonStream.Usage)
		}
	})

	t.Run("OmitStreamUsage omits final usage chunk", func(t *testing.T) {
		m := NewMock(MockConfig{
			ResponseText:    "no usage here",
			OmitStreamUsage: true,
		})
		stream, err := m.ChatCompletionStream(context.Background(), ChatRequest{
			Model:    "gpt-4o-mini",
			Messages: []Message{{Role: "user", Content: "hi"}},
			Stream:   true,
		})
		if err != nil {
			t.Fatalf("ChatCompletionStream err = %v", err)
		}
		defer func() { _ = stream.Close() }()

		for {
			chunk, err := stream.Next(context.Background())
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("Next err = %v", err)
			}
			if chunk.Usage != nil {
				t.Fatalf("unexpected usage chunk: %+v", chunk.Usage)
			}
		}
	})

	t.Run("MidStreamErrorAt fails at exact chunk index", func(t *testing.T) {
		m := NewMock(MockConfig{
			ResponseText:     "one two three four",
			MidStreamErrorAt: 3,
		})
		stream, err := m.ChatCompletionStream(context.Background(), ChatRequest{
			Model:    "gpt-4o-mini",
			Messages: []Message{{Role: "user", Content: "hi"}},
			Stream:   true,
		})
		if err != nil {
			t.Fatalf("ChatCompletionStream err = %v", err)
		}
		defer func() { _ = stream.Close() }()

		chunks := 0
		var gotErr error
		for {
			_, err := stream.Next(context.Background())
			if err != nil {
				gotErr = err
				break
			}
			chunks++
		}
		if chunks != 2 {
			t.Errorf("chunks before mid-stream error = %d, want 2", chunks)
		}
		var provErr *Error
		if !errors.As(gotErr, &provErr) || provErr.Code != "stream_error" {
			t.Errorf("gotErr = %v, want provider.Error with code stream_error", gotErr)
		}
	})

	t.Run("respects context cancellation during chunk delay and concurrent calls", func(t *testing.T) {
		m := NewMock(MockConfig{
			ResponseText: "a b c d e",
			ChunkDelay:   30 * time.Millisecond,
		})
		ctx, cancel := context.WithCancel(context.Background())
		stream, err := m.ChatCompletionStream(ctx, ChatRequest{
			Model:    "m",
			Messages: []Message{{Role: "user", Content: "hi"}},
			Stream:   true,
		})
		if err != nil {
			t.Fatalf("ChatCompletionStream err = %v", err)
		}
		defer func() { _ = stream.Close() }()

		if _, err := stream.Next(ctx); err != nil {
			t.Fatalf("first chunk err = %v", err)
		}
		cancel()
		if _, err := stream.Next(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("second chunk err = %v, want context.Canceled", err)
		}

		fast := NewMock(MockConfig{ResponseText: "concurrent stream test"})
		var wg sync.WaitGroup
		for range 10 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				st, err := fast.ChatCompletionStream(context.Background(), ChatRequest{
					Model:    "m",
					Messages: []Message{{Role: "user", Content: "hi"}},
					Stream:   true,
				})
				if err != nil {
					t.Errorf("concurrent open err = %v", err)
					return
				}
				defer func() { _ = st.Close() }()
				for {
					_, err := st.Next(context.Background())
					if errors.Is(err, io.EOF) {
						return
					}
					if err != nil {
						t.Errorf("concurrent next err = %v", err)
						return
					}
				}
			}()
		}
		wg.Wait()
	})
}

func TestOpenAICompatibleStream(t *testing.T) {
	const testKey = "sk-upstream-stream-secret-54321"

	t.Run("SSE-04 sends stream=true + stream_options.include_usage=true and parses SSE with comments and usage", func(t *testing.T) {
		var (
			gotAuth   string
			gotAccept string
			gotBody   map[string]any
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotAccept = r.Header.Get("Accept")
			_ = json.NewDecoder(r.Body).Decode(&gotBody)

			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)

			frames := []string{
				": keep-alive comment\n\n",
				"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o-override\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Hello\"},\"finish_reason\":null}]}\n\n",
				"data:{\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o-override\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\" world\"},\"finish_reason\":null}]}\n\n",
				"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o-override\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n",
				"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o-override\",\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":5,\"total_tokens\":17}}\n\n",
				"data: [DONE]\n\n",
			}
			for _, f := range frames {
				_, _ = io.WriteString(w, f)
				flusher.Flush()
			}
		}))
		defer srv.Close()

		p, err := NewOpenAICompatible(OpenAIConfig{
			Name:    "openai-primary",
			BaseURL: srv.URL,
			APIKey:  testKey,
			Model:   "gpt-4o-override",
		})
		if err != nil {
			t.Fatalf("NewOpenAICompatible err = %v", err)
		}

		st, err := p.ChatCompletionStream(context.Background(), ChatRequest{
			Model:    "gpt-4o-mini",
			Messages: []Message{{Role: "user", Content: "hi"}},
			Stream:   true,
		})
		if err != nil {
			t.Fatalf("ChatCompletionStream err = %v", err)
		}
		defer func() { _ = st.Close() }()

		var content strings.Builder
		var usage *Usage
		for {
			chunk, err := st.Next(context.Background())
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("Next err = %v", err)
			}
			for _, ch := range chunk.Choices {
				content.WriteString(ch.Delta.Content)
			}
			if chunk.Usage != nil {
				u := *chunk.Usage
				usage = &u
			}
		}

		if gotAuth != "Bearer "+testKey {
			t.Errorf("Authorization = %q, want Bearer key", gotAuth)
		}
		if gotAccept != "text/event-stream" {
			t.Errorf("Accept = %q, want text/event-stream", gotAccept)
		}
		if gotBody["stream"] != true {
			t.Errorf("stream = %v, want true", gotBody["stream"])
		}
		if gotBody["model"] != "gpt-4o-override" {
			t.Errorf("model = %v, want gpt-4o-override", gotBody["model"])
		}
		so, _ := gotBody["stream_options"].(map[string]any)
		if so == nil || so["include_usage"] != true {
			t.Errorf("stream_options = %v, want include_usage:true", gotBody["stream_options"])
		}
		if content.String() != "Hello world" {
			t.Errorf("content = %q, want %q", content.String(), "Hello world")
		}
		if usage == nil || usage.PromptTokens != 12 || usage.CompletionTokens != 5 || usage.TotalTokens != 17 {
			t.Errorf("usage = %+v, want {12 5 17}", usage)
		}
	})

	t.Run("SSE-04 rejects non-SSE 200 Content-Type as 502 invalid_upstream_response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "{\"choices\":[]}")
		}))
		defer srv.Close()

		p, _ := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
		_, err := p.ChatCompletionStream(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}, Stream: true})
		var provErr *Error
		if !errors.As(err, &provErr) || provErr.StatusCode != http.StatusBadGateway || provErr.Code != "invalid_upstream_response" {
			t.Fatalf("err = %v, want 502 invalid_upstream_response", err)
		}
	})

	t.Run("SSE-04 rejects malformed SSE JSON and sanitizes mid-stream error envelope without leaking key", func(t *testing.T) {
		cases := []struct {
			name     string
			sseBody  string
			wantCode string
		}{
			{
				name:     "malformed json",
				sseBody:  "data: {not-json\n\n",
				wantCode: "invalid_upstream_response",
			},
			{
				name:     "mid-stream error envelope with api key",
				sseBody:  fmt.Sprintf("data: {\"error\":{\"message\":\"failed with %s\",\"type\":\"server_error\",\"code\":\"upstream_fail\"}}\n\n", testKey),
				wantCode: "upstream_fail",
			},
			{
				name:     "premature EOF after partial delta without finish_reason or DONE",
				sseBody:  "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":null}]}\n\n",
				wantCode: "stream_error",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(http.StatusOK)
					_, _ = io.WriteString(w, tc.sseBody)
				}))
				defer srv.Close()

				p, _ := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
				st, err := p.ChatCompletionStream(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}, Stream: true})
				if err != nil {
					t.Fatalf("open err = %v", err)
				}
				defer func() { _ = st.Close() }()

				var gotErr error
				for {
					_, err := st.Next(context.Background())
					if err != nil {
						gotErr = err
						break
					}
				}
				var provErr *Error
				if !errors.As(gotErr, &provErr) || provErr.StatusCode != http.StatusBadGateway || provErr.Code != tc.wantCode {
					t.Fatalf("gotErr = %v, want 502 %s", gotErr, tc.wantCode)
				}
				if strings.Contains(provErr.Error(), testKey) {
					t.Errorf("error leaked api key: %s", provErr.Error())
				}
			})
		}
	})

	t.Run("SSE-04 maps pre-stream 401/429/400/500 errors identically to ChatCompletion without leaking key", func(t *testing.T) {
		for _, tc := range []struct {
			status     int
			wantStatus int
		}{
			{http.StatusUnauthorized, http.StatusBadGateway},
			{http.StatusTooManyRequests, http.StatusTooManyRequests},
			{http.StatusBadRequest, http.StatusBadRequest},
			{http.StatusInternalServerError, http.StatusInternalServerError},
		} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, "{\"error\":{\"message\":\"secret %s\",\"type\":\"invalid_request_error\",\"code\":\"bad\"}}", testKey)
			}))
			p, _ := NewOpenAICompatible(OpenAIConfig{BaseURL: srv.URL, APIKey: testKey})
			_, err := p.ChatCompletionStream(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}, Stream: true})
			srv.Close()
			var provErr *Error
			if !errors.As(err, &provErr) || provErr.StatusCode != tc.wantStatus {
				t.Errorf("status %d: err = %v, want status %d", tc.status, err, tc.wantStatus)
			}
			if provErr != nil && strings.Contains(provErr.Error(), testKey) {
				t.Errorf("status %d: leaked api key in %q", tc.status, provErr.Error())
			}
		}
	})
}
