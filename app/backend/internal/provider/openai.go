package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

const (
	DefaultOpenAIBaseURL     = "https://api.openai.com/v1"
	maxUpstreamResponseBytes = 4 << 20 // 4 MiB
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

	switch {
	case resp.StatusCode == http.StatusOK:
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

	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return ChatResponse{}, &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "upstream_redirect",
			Message:    "upstream provider returned a redirect",
		}

	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ChatResponse{}, &Error{
			StatusCode: http.StatusBadGateway,
			Type:       "server_error",
			Code:       "upstream_auth_error",
			Message:    "upstream provider authentication failed",
		}

	case resp.StatusCode == http.StatusTooManyRequests:
		code := "rate_limit_exceeded"
		var env upstreamErrorEnvelope
		if json.Unmarshal(body, &env) == nil {
			if c, ok := sanitizeUpstreamErrorField(env.Error.Code, o.apiKey, maxErrorFieldBytes); ok {
				code = c
			}
		}
		return ChatResponse{}, &Error{
			StatusCode: http.StatusTooManyRequests,
			Type:       "rate_limit_error",
			Code:       code,
			Message:    "upstream provider rate limit exceeded",
		}

	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		return ChatResponse{}, o.clientErrorFromBody(resp.StatusCode, body)

	case resp.StatusCode >= 500 && resp.StatusCode < 600:
		return ChatResponse{}, &Error{
			StatusCode: resp.StatusCode,
			Type:       "server_error",
			Code:       "upstream_error",
			Message:    fmt.Sprintf("upstream provider error (status %d)", resp.StatusCode),
		}

	default:
		return ChatResponse{}, &Error{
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
