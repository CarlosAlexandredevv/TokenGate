package provider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// MockConfig configures the behavior of the in-memory Mock provider.
type MockConfig struct {
	Name             string
	Latency          time.Duration
	ChunkDelay       time.Duration
	ErrorStatus      int
	MidStreamErrorAt int
	OmitStreamUsage  bool
	ResponseText     string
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

// ChatCompletionStream simulates a streaming SSE provider call with deterministic chunks.
func (m *Mock) ChatCompletionStream(ctx context.Context, req ChatRequest) (Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if m.cfg.Latency > 0 {
		timer := time.NewTimer(m.cfg.Latency)
		defer timer.Stop()

		select {
		case <-timer.C:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	if m.cfg.ErrorStatus > 0 {
		errType, errCode := errorMetaForStatus(m.cfg.ErrorStatus)
		return nil, &Error{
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

	id := "chatcmpl-" + randomHex16()
	created := time.Now().Unix()
	parts := splitStreamParts(reply)

	chunks := make([]StreamChunk, 0, len(parts)+2)
	for i, part := range parts {
		delta := StreamDelta{Content: part}
		if i == 0 {
			delta.Role = "assistant"
		}
		chunks = append(chunks, StreamChunk{
			ID:      id,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   req.Model,
			Choices: []StreamChoice{
				{
					Index:        0,
					Delta:        delta,
					FinishReason: nil,
				},
			},
		})
	}

	stopReason := "stop"
	chunks = append(chunks, StreamChunk{
		ID:      id,
		Object:  "chat.completion.chunk",
		Created: created,
		Model:   req.Model,
		Choices: []StreamChoice{
			{
				Index:        0,
				Delta:        StreamDelta{},
				FinishReason: &stopReason,
			},
		},
	})

	if !m.cfg.OmitStreamUsage {
		usage := Usage{
			PromptTokens:     promptTokens,
			CompletionTokens: completionTokens,
			TotalTokens:      promptTokens + completionTokens,
		}
		chunks = append(chunks, StreamChunk{
			ID:      id,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   req.Model,
			Choices: []StreamChoice{},
			Usage:   &usage,
		})
	}

	return &mockStream{
		chunks:           chunks,
		chunkDelay:       m.cfg.ChunkDelay,
		midStreamErrorAt: m.cfg.MidStreamErrorAt,
	}, nil
}

type mockStream struct {
	mu               sync.Mutex
	chunks           []StreamChunk
	index            int
	chunkDelay       time.Duration
	midStreamErrorAt int
	closed           bool
}

func (s *mockStream) Next(ctx context.Context) (StreamChunk, error) {
	if err := ctx.Err(); err != nil {
		return StreamChunk{}, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return StreamChunk{}, io.EOF
	}
	idx := s.index
	delay := s.chunkDelay
	midErrAt := s.midStreamErrorAt
	if idx >= len(s.chunks) {
		s.mu.Unlock()
		return StreamChunk{}, io.EOF
	}
	s.mu.Unlock()

	if delay > 0 && idx > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()

		select {
		case <-timer.C:
		case <-ctx.Done():
			return StreamChunk{}, ctx.Err()
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return StreamChunk{}, io.EOF
	}
	if midErrAt > 0 && s.index+1 == midErrAt {
		s.closed = true
		return StreamChunk{}, &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "stream_error",
			Message:    "mock provider mid-stream error",
		}
	}
	if s.index >= len(s.chunks) {
		return StreamChunk{}, io.EOF
	}
	chunk := s.chunks[s.index]
	s.index++
	return chunk, nil
}

func (s *mockStream) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

// splitStreamParts splits text into deterministic chunks whose concatenation equals text.
func splitStreamParts(text string) []string {
	if text == "" {
		return []string{""}
	}
	words := strings.Split(text, " ")
	parts := make([]string, 0, len(words))
	for i, w := range words {
		if i > 0 {
			parts = append(parts, " "+w)
		} else {
			parts = append(parts, w)
		}
	}
	return parts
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
