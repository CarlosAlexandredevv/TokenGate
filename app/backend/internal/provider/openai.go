package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	DefaultOpenAIBaseURL     = "https://api.openai.com/v1"
	maxUpstreamResponseBytes = 4 << 20 // 4 MiB
	maxSSELineBytes          = 1 << 20 // 1 MiB per SSE line
	maxErrorMessageBytes     = 256
	maxErrorFieldBytes       = 256 // type and code
)

// OpenAIConfig configures an OpenAI-compatible HTTP provider adapter.
type OpenAIConfig struct {
	Name    string
	BaseURL string
	APIKey  string
	Model   string
}

// OpenAICompatible calls any OpenAI-compatible POST /chat/completions endpoint using net/http.
type OpenAICompatible struct {
	name     string
	endpoint string
	apiKey   string
	model    string
	client   *http.Client
}

type upstreamErrorEnvelope struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error"`
}

// NewOpenAICompatible validates configuration and constructs a concurrency-safe adapter.
// Validation errors never echo raw URLs or API keys.
func NewOpenAICompatible(cfg OpenAIConfig) (*OpenAICompatible, error) {
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = "openai"
	}

	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("provider %q: api key is required", name)
	}

	baseURL, err := NormalizeOpenAIBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("provider %q: %w", name, err)
	}

	var transport http.RoundTripper = http.DefaultTransport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = dt.Clone()
	}

	client := &http.Client{
		Timeout:   0, // Per-attempt timeout is enforced via context by fallback.Executor.
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	return &OpenAICompatible{
		name:     name,
		endpoint: baseURL + "/chat/completions",
		apiKey:   apiKey,
		model:    strings.TrimSpace(cfg.Model),
		client:   client,
	}, nil
}

// NormalizeOpenAIBaseURL defaults blank URLs to DefaultOpenAIBaseURL, trims trailing slashes,
// and rejects malformed schemes, missing hosts, userinfo, queries, or fragments without echoing the URL.
func NormalizeOpenAIBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultOpenAIBaseURL, nil
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errors.New("invalid base URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("base URL must use http:// or https:// scheme")
	}
	if u.Host == "" {
		return "", errors.New("base URL must include a host")
	}
	if u.User != nil {
		return "", errors.New("base URL must not include userinfo")
	}
	if u.RawQuery != "" || u.ForceQuery {
		return "", errors.New("base URL must not include query parameters")
	}
	if u.Fragment != "" {
		return "", errors.New("base URL must not include a fragment")
	}

	normalized := strings.TrimRight(u.String(), "/")
	return normalized, nil
}

// Name returns the configured provider identifier.
func (o *OpenAICompatible) Name() string {
	return o.name
}

// ChatCompletion sends a non-streaming chat completion request to the upstream endpoint.
func (o *OpenAICompatible) ChatCompletion(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return ChatResponse{}, err
	}

	model := req.Model
	if o.model != "" {
		model = o.model
	}

	payload, err := json.Marshal(struct {
		Model    string    `json:"model"`
		Messages []Message `json:"messages"`
		Stream   bool      `json:"stream"`
	}{
		Model:    model,
		Messages: req.Messages,
		Stream:   false,
	})
	if err != nil {
		return ChatResponse{}, errors.New("failed to encode upstream request")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint, bytes.NewReader(payload))
	if err != nil {
		return ChatResponse{}, errors.New("failed to build upstream request")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+o.apiKey)

	resp, err := o.client.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ChatResponse{}, fmt.Errorf("upstream request aborted: %w", ctxErr)
		}
		return ChatResponse{}, &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "upstream_error",
			Message:    "upstream provider request failed",
		}
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamResponseBytes+1))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ChatResponse{}, fmt.Errorf("upstream request aborted: %w", ctxErr)
		}
		return ChatResponse{}, &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "invalid_upstream_response",
			Message:    "failed to read upstream response",
		}
	}
	if int64(len(body)) > maxUpstreamResponseBytes {
		return ChatResponse{}, &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "invalid_upstream_response",
			Message:    "upstream response exceeded maximum allowed size",
		}
	}

	if resp.StatusCode == http.StatusOK {
		var out ChatResponse
		if err := json.Unmarshal(body, &out); err != nil || len(out.Choices) == 0 {
			return ChatResponse{}, &Error{
				StatusCode: http.StatusBadGateway,
				Type:       "server_error",
				Code:       "invalid_upstream_response",
				Message:    "upstream returned invalid chat completion response",
			}
		}
		return out, nil
	}

	return ChatResponse{}, o.errorFromStatus(resp.StatusCode, body)
}

// ChatCompletionStream sends a streaming SSE chat completion request to the upstream endpoint.
// It always requests stream_options.include_usage=true so the gateway receives exact token usage.
func (o *OpenAICompatible) ChatCompletionStream(ctx context.Context, req ChatRequest) (Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	model := req.Model
	if o.model != "" {
		model = o.model
	}

	payload, err := json.Marshal(struct {
		Model         string         `json:"model"`
		Messages      []Message      `json:"messages"`
		Stream        bool           `json:"stream"`
		StreamOptions *StreamOptions `json:"stream_options,omitempty"`
	}{
		Model:         model,
		Messages:      req.Messages,
		Stream:        true,
		StreamOptions: &StreamOptions{IncludeUsage: true},
	})
	if err != nil {
		return nil, errors.New("failed to encode upstream request")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, errors.New("failed to build upstream request")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Authorization", "Bearer "+o.apiKey)

	resp, err := o.client.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("upstream request aborted: %w", ctxErr)
		}
		return nil, &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "upstream_error",
			Message:    "upstream provider request failed",
		}
	}

	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamResponseBytes+1))
		if readErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, fmt.Errorf("upstream request aborted: %w", ctxErr)
			}
			return nil, &Error{
				StatusCode: http.StatusBadGateway,
				Type:       "server_error",
				Code:       "invalid_upstream_response",
				Message:    "failed to read upstream response",
			}
		}
		return nil, o.errorFromStatus(resp.StatusCode, body)
	}

	if ct := strings.TrimSpace(resp.Header.Get("Content-Type")); ct != "" && !strings.HasPrefix(strings.ToLower(ct), "text/event-stream") {
		_ = resp.Body.Close()
		return nil, &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "invalid_upstream_response",
			Message:    "upstream did not return text/event-stream",
		}
	}

	return &openAISSEStream{
		body:   resp.Body,
		reader: bufio.NewReaderSize(resp.Body, 32*1024),
		apiKey: o.apiKey,
	}, nil
}

type openAISSEStream struct {
	mu          sync.Mutex
	body        io.ReadCloser
	reader      *bufio.Reader
	apiKey      string
	closed      bool
	done        bool
	sawAnyChunk bool
	sawTerminal bool // true once finish_reason or usage chunk was observed
}

func (s *openAISSEStream) Next(ctx context.Context) (StreamChunk, error) {
	for {
		if err := ctx.Err(); err != nil {
			return StreamChunk{}, err
		}

		s.mu.Lock()
		if s.closed || s.done {
			s.mu.Unlock()
			return StreamChunk{}, io.EOF
		}
		s.mu.Unlock()

		line, err := readBoundedLine(s.reader, maxSSELineBytes)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return StreamChunk{}, fmt.Errorf("upstream stream aborted: %w", ctxErr)
			}
			if errors.Is(err, errSSELineTooLong) {
				return StreamChunk{}, &Error{
					StatusCode: http.StatusBadGateway,
					Type:       "server_error",
					Code:       "invalid_upstream_response",
					Message:    "upstream SSE line exceeded maximum allowed size",
				}
			}
			if errors.Is(err, io.EOF) {
				// Process any final line without trailing newline before returning EOF.
				if strings.TrimSpace(line) != "" {
					chunk, done, parseErr := s.parseSSELine(line)
					if parseErr != nil {
						return StreamChunk{}, parseErr
					}
					if done {
						s.markDone()
						return StreamChunk{}, io.EOF
					}
					if chunk != nil {
						s.recordChunk(*chunk)
						return *chunk, nil
					}
				}
				s.mu.Lock()
				sawAny := s.sawAnyChunk
				sawTerm := s.sawTerminal
				s.done = true
				s.mu.Unlock()
				if sawAny && !sawTerm {
					return StreamChunk{}, &Error{
						StatusCode: http.StatusBadGateway,
						Type:       "server_error",
						Code:       "stream_error",
						Message:    "upstream stream terminated unexpectedly",
					}
				}
				return StreamChunk{}, io.EOF
			}
			return StreamChunk{}, &Error{
				StatusCode: http.StatusBadGateway,
				Type:       "server_error",
				Code:       "stream_error",
				Message:    "failed to read upstream SSE stream",
			}
		}

		chunk, done, parseErr := s.parseSSELine(line)
		if parseErr != nil {
			return StreamChunk{}, parseErr
		}
		if done {
			s.markDone()
			return StreamChunk{}, io.EOF
		}
		if chunk != nil {
			s.recordChunk(*chunk)
			return *chunk, nil
		}
	}
}

func (s *openAISSEStream) parseSSELine(line string) (*StreamChunk, bool, error) {
	line = strings.TrimRight(line, "\r\n")
	if line == "" || strings.HasPrefix(line, ":") {
		return nil, false, nil
	}
	if !strings.HasPrefix(line, "data:") {
		return nil, false, nil
	}

	data := strings.TrimPrefix(line, "data:")
	data = strings.TrimPrefix(data, " ")
	data = strings.TrimSpace(data)
	if data == "" {
		return nil, false, nil
	}
	if data == "[DONE]" {
		return nil, true, nil
	}

	var chunk StreamChunk
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return nil, false, &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "invalid_upstream_response",
			Message:    "upstream returned malformed SSE chunk",
		}
	}

	if len(chunk.Choices) == 0 && chunk.Usage == nil {
		var env upstreamErrorEnvelope
		if json.Unmarshal([]byte(data), &env) == nil &&
			(strings.TrimSpace(env.Error.Message) != "" || strings.TrimSpace(env.Error.Code) != "" || strings.TrimSpace(env.Error.Type) != "") {
			errType := "server_error"
			errCode := "stream_error"
			msg := "upstream stream error"
			if t, ok := sanitizeUpstreamErrorField(env.Error.Type, s.apiKey, maxErrorFieldBytes); ok {
				errType = t
			}
			if c, ok := sanitizeUpstreamErrorField(env.Error.Code, s.apiKey, maxErrorFieldBytes); ok {
				errCode = c
			}
			if m, ok := sanitizeUpstreamErrorField(env.Error.Message, s.apiKey, maxErrorMessageBytes); ok {
				msg = m
			}
			return nil, false, &Error{
				StatusCode: http.StatusBadGateway,
				Type:       errType,
				Code:       errCode,
				Message:    msg,
			}
		}
		return nil, false, nil
	}

	return &chunk, false, nil
}

func (s *openAISSEStream) recordChunk(chunk StreamChunk) {
	s.mu.Lock()
	s.sawAnyChunk = true
	if chunk.Usage != nil {
		s.sawTerminal = true
	}
	for _, ch := range chunk.Choices {
		if ch.FinishReason != nil && *ch.FinishReason != "" {
			s.sawTerminal = true
		}
	}
	s.mu.Unlock()
}

func (s *openAISSEStream) markDone() {
	s.mu.Lock()
	s.done = true
	s.mu.Unlock()
}

func (s *openAISSEStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	return s.body.Close()
}

var errSSELineTooLong = errors.New("sse line exceeds maximum allowed size")

func readBoundedLine(r *bufio.Reader, maxBytes int) (string, error) {
	var buf bytes.Buffer
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if buf.Len()+len(frag) > maxBytes {
				return "", errSSELineTooLong
			}
			buf.Write(frag)
		}
		if err != nil {
			return buf.String(), err
		}
		if !isPrefix {
			return buf.String(), nil
		}
	}
}

func (o *OpenAICompatible) errorFromStatus(status int, body []byte) *Error {
	switch {
	case status >= 300 && status < 400:
		return &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "upstream_redirect",
			Message:    "upstream provider returned a redirect",
		}

	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "upstream_auth_error",
			Message:    "upstream provider authentication failed",
		}

	case status == http.StatusTooManyRequests:
		code := "rate_limit_exceeded"
		var env upstreamErrorEnvelope
		if json.Unmarshal(body, &env) == nil {
			if c, ok := sanitizeUpstreamErrorField(env.Error.Code, o.apiKey, maxErrorFieldBytes); ok {
				code = c
			}
		}
		return &Error{
			StatusCode: http.StatusTooManyRequests,
			Type:       "rate_limit_error",
			Code:       code,
			Message:    "upstream provider rate limit exceeded",
		}

	case status >= 400 && status < 500:
		return o.clientErrorFromBody(status, body)

	case status >= 500 && status < 600:
		return &Error{
			StatusCode: status,
			Type:       "server_error",
			Code:       "upstream_error",
			Message:    fmt.Sprintf("upstream provider error (status %d)", status),
		}

	default:
		return &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "invalid_upstream_response",
			Message:    "upstream returned unexpected status",
		}
	}
}

func (o *OpenAICompatible) clientErrorFromBody(status int, body []byte) *Error {
	errType := "invalid_request_error"
	errCode := "invalid_request"
	msg := fmt.Sprintf("upstream provider error (status %d)", status)

	var env upstreamErrorEnvelope
	if json.Unmarshal(body, &env) == nil {
		if t, ok := sanitizeUpstreamErrorField(env.Error.Type, o.apiKey, maxErrorFieldBytes); ok {
			errType = t
		}
		if c, ok := sanitizeUpstreamErrorField(env.Error.Code, o.apiKey, maxErrorFieldBytes); ok {
			errCode = c
		}
		if m, ok := sanitizeUpstreamErrorField(env.Error.Message, o.apiKey, maxErrorMessageBytes); ok {
			msg = m
		}
	}

	return &Error{
		StatusCode: status,
		Type:       errType,
		Code:       errCode,
		Message:    msg,
	}
}

// sanitizeUpstreamErrorField trims value, drops it when it contains the provider
// API key (case-insensitive), and truncates to maxBytes on a UTF-8 rune boundary.
func sanitizeUpstreamErrorField(value, apiKey string, maxBytes int) (string, bool) {
	v := strings.TrimSpace(value)
	if v == "" || containsAPIKey(v, apiKey) {
		return "", false
	}
	return truncateUTF8Bytes(v, maxBytes), true
}

func containsAPIKey(s, apiKey string) bool {
	if apiKey == "" {
		return false
	}
	return strings.Contains(strings.ToLower(s), strings.ToLower(apiKey))
}

// truncateUTF8Bytes caps s at maxBytes without splitting a multi-byte rune.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}
