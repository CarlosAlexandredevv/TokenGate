package provider

import (
	"context"
	"fmt"
)

// Message represents a single chat message in the OpenAI-compatible format.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// StreamOptions configures optional streaming behavior on chat completion requests.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

// ChatRequest represents a chat completion request payload.
type ChatRequest struct {
	Model         string         `json:"model"`
	Messages      []Message      `json:"messages"`
	Stream        bool           `json:"stream,omitempty"`
	StreamOptions *StreamOptions `json:"stream_options,omitempty"`
}

// Choice represents a single completion candidate returned by a provider.
type Choice struct {
	Index        int     `json:"index"`
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"`
}

// Usage reports token accounting for a chat completion call.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ChatResponse represents a non-streaming OpenAI-compatible chat completion response.
type ChatResponse struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   Usage    `json:"usage"`
}

// StreamDelta represents incremental message fields in a streaming chunk choice.
type StreamDelta struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
}

// StreamChoice represents a single choice in a streaming chat completion chunk.
type StreamChoice struct {
	Index        int         `json:"index"`
	Delta        StreamDelta `json:"delta"`
	FinishReason *string     `json:"finish_reason"`
}

// StreamChunk represents one OpenAI-compatible chat.completion.chunk SSE payload.
type StreamChunk struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []StreamChoice `json:"choices"`
	Usage   *Usage         `json:"usage,omitempty"`
}

// Stream represents an open upstream SSE stream of chat completion chunks.
// Callers must always call Close to release underlying resources.
type Stream interface {
	Next(ctx context.Context) (StreamChunk, error)
	Close() error
}

// Provider defines the contract implemented by upstream LLM adapters and mocks.
type Provider interface {
	Name() string
	ChatCompletion(ctx context.Context, req ChatRequest) (ChatResponse, error)
}

// StreamProvider is an optional interface implemented by providers that support SSE streaming.
type StreamProvider interface {
	Provider
	ChatCompletionStream(ctx context.Context, req ChatRequest) (Stream, error)
}

// Error represents an upstream HTTP error returned by a provider.
// Preserving StatusCode keeps non-retryable client 4xx errors distinct from 429/5xx.
type Error struct {
	StatusCode int
	Type       string
	Code       string
	Message    string
}

func (e *Error) Error() string {
	return fmt.Sprintf("provider error (%d %s): %s", e.StatusCode, e.Code, e.Message)
}
