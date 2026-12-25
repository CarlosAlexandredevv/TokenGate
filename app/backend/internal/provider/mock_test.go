package provider

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMockDefaultResponseAndTokens(t *testing.T) {
	m := NewMock(MockConfig{})
	if m.Name() != "mock" {
		t.Fatalf("Name() = %q, want %q", m.Name(), "mock")
	}

	req := ChatRequest{
		Model: "mock-gpt-4o-mini",
		Messages: []Message{
			{Role: "user", Content: "Hello world"}, // 11 bytes -> (11+3)/4 = 3
			{Role: "user", Content: "   "},         // empty after trim -> 0
		},
	}

	resp1, err := m.ChatCompletion(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	resp2, err := m.ChatCompletion(context.Background(), req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.HasPrefix(resp1.ID, "chatcmpl-") || len(resp1.ID) != len("chatcmpl-")+32 {
		t.Errorf("ID = %q, want chatcmpl- plus 32 hex chars", resp1.ID)
	}
	if resp1.ID == resp2.ID {
		t.Errorf("expected unique IDs across calls, got duplicate %q", resp1.ID)
	}
	if resp1.Object != "chat.completion" {
		t.Errorf("Object = %q, want %q", resp1.Object, "chat.completion")
	}
	if resp1.Created <= 0 {
		t.Errorf("Created = %d, want positive unix timestamp", resp1.Created)
	}
	if resp1.Model != req.Model {
		t.Errorf("Model = %q, want %q", resp1.Model, req.Model)
	}
	if len(resp1.Choices) != 1 {
		t.Fatalf("len(Choices) = %d, want 1", len(resp1.Choices))
	}

	wantContent := "Mock response from model mock-gpt-4o-mini"
	choice := resp1.Choices[0]
	if choice.Index != 0 || choice.FinishReason != "stop" {
		t.Errorf("unexpected choice metadata: %+v", choice)
	}
	if choice.Message.Role != "assistant" || choice.Message.Content != wantContent {
		t.Errorf("choice.Message = %+v, want role=assistant content=%q", choice.Message, wantContent)
	}

	wantCompletion := (len(wantContent) + 3) / 4
	if resp1.Usage.PromptTokens != 3 || resp1.Usage.CompletionTokens != wantCompletion || resp1.Usage.TotalTokens != 3+wantCompletion {
		t.Errorf("Usage = %+v, want prompt=3 completion=%d total=%d", resp1.Usage, wantCompletion, 3+wantCompletion)
	}
}

func TestMockCustomResponseText(t *testing.T) {
	m := NewMock(MockConfig{ResponseText: "custom reply"})
	resp, err := m.ChatCompletion(context.Background(), ChatRequest{
		Model:    "mock-model",
		Messages: []Message{{Role: "user", Content: "ping"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.Choices[0].Message.Content != "custom reply" {
		t.Errorf("content = %q, want %q", resp.Choices[0].Message.Content, "custom reply")
	}
}

func TestMockErrorInjection(t *testing.T) {
	tests := []struct {
		status   int
		wantType string
		wantCode string
	}{
		{status: 400, wantType: "invalid_request_error", wantCode: "invalid_request"},
		{status: 429, wantType: "rate_limit_error", wantCode: "rate_limit_exceeded"},
		{status: 500, wantType: "server_error", wantCode: "provider_error"},
	}

	for _, tc := range tests {
		m := NewMock(MockConfig{ErrorStatus: tc.status})
		_, err := m.ChatCompletion(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})

		var provErr *Error
		if !errors.As(err, &provErr) {
			t.Fatalf("status %d: expected *Error, got %T (%v)", tc.status, err, err)
		}
		if provErr.StatusCode != tc.status || provErr.Type != tc.wantType || provErr.Code != tc.wantCode {
			t.Errorf("status %d: got %+v, want type=%q code=%q", tc.status, provErr, tc.wantType, tc.wantCode)
		}
	}
}

func TestMockLatencyAndContextCancellation(t *testing.T) {
	m := NewMock(MockConfig{Latency: 25 * time.Millisecond})
	start := time.Now()
	if _, err := m.ChatCompletion(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Errorf("expected latency >= 20ms, got %v", elapsed)
	}

	slow := NewMock(MockConfig{Latency: 5 * time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	start = time.Now()
	_, err := slow.ChatCompletion(ctx, ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("cancellation took too long: %v", elapsed)
	}

	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := NewMock(MockConfig{}).ChatCompletion(canceledCtx, ChatRequest{Model: "m"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected Canceled on pre-canceled context, got %v", err)
	}
}

func TestMockConcurrentAccess(t *testing.T) {
	m := NewMock(MockConfig{Latency: time.Millisecond})
	req := ChatRequest{Model: "mock", Messages: []Message{{Role: "user", Content: "hello"}}}

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.ChatCompletion(context.Background(), req); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("concurrent ChatCompletion error: %v", err)
	}
}
