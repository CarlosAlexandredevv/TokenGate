package provider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// MockConfig configures the behavior of the in-memory Mock provider.
type MockConfig struct {
	Name         string
	Latency      time.Duration
	ErrorStatus  int
	ResponseText string
}

// Mock is a concurrency-safe in-memory Provider for local dev, tests, and benchmarks.
type Mock struct {
	cfg MockConfig
}

// NewMock creates a Mock provider with immutable configuration.
func NewMock(cfg MockConfig) *Mock {
	return &Mock{cfg: cfg}
}

// Name returns the provider identifier, defaulting to "mock".
func (m *Mock) Name() string {
	if name := strings.TrimSpace(m.cfg.Name); name != "" {
		return name
	}
	return "mock"
}

// ChatCompletion simulates a provider call respecting context cancellation and deadlines.
func (m *Mock) ChatCompletion(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return ChatResponse{}, err
	}

	if m.cfg.Latency > 0 {
		timer := time.NewTimer(m.cfg.Latency)
		defer timer.Stop()

		select {
		case <-timer.C:
		case <-ctx.Done():
			return ChatResponse{}, ctx.Err()
		}
	}

	if m.cfg.ErrorStatus > 0 {
		errType, errCode := errorMetaForStatus(m.cfg.ErrorStatus)
		return ChatResponse{}, &Error{
			StatusCode: m.cfg.ErrorStatus,
			Type:       errType,
			Code:       errCode,
			Message:    fmt.Sprintf("mock provider error (status %d)", m.cfg.ErrorStatus),
		}
	}

	reply := m.cfg.ResponseText
	if reply == "" {
		reply = "Mock response from model " + req.Model
	}

	promptTokens := 0
	for _, msg := range req.Messages {
		promptTokens += estimateTokens(msg.Content)
	}
	completionTokens := estimateTokens(reply)

	return ChatResponse{
		ID:      "chatcmpl-" + randomHex16(),
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   req.Model,
		Choices: []Choice{
			{
				Index: 0,
				Message: Message{
					Role:    "assistant",
					Content: reply,
				},
				FinishReason: "stop",
			},
		},
		Usage: Usage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      promptTokens + completionTokens,
		},
	}, nil
}

func estimateTokens(text string) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	return (len(trimmed) + 3) / 4
}

func errorMetaForStatus(status int) (errType, errCode string) {
	switch {
	case status == http.StatusTooManyRequests:
		return "rate_limit_error", "rate_limit_exceeded"
	case status >= 400 && status < 500:
		return "invalid_request_error", "invalid_request"
	default:
		return "server_error", "provider_error"
	}
}

func randomHex16() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
