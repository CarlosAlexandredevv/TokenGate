package fallback

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
)

type stubProvider struct {
	name  string
	fn    func(ctx context.Context, req provider.ChatRequest) (provider.ChatResponse, error)
	calls int
}

func (s *stubProvider) Name() string { return s.name }
func (s *stubProvider) ChatCompletion(ctx context.Context, req provider.ChatRequest) (provider.ChatResponse, error) {
	s.calls++
	return s.fn(ctx, req)
}

type fakeBreaker struct {
	allowFn         func(ctx context.Context, provider string) (breaker.Permit, error)
	successCalls    []string
	failureCalls    []string
	releaseCalls    []string
	releasedTokens  []string
	recordedSuccess []string
	recordedFailure []string
}

func (f *fakeBreaker) Allow(ctx context.Context, p string) (breaker.Permit, error) {
	if f.allowFn != nil {
		return f.allowFn(ctx, p)
	}
	return breaker.Permit{Allowed: true, State: breaker.StateClosed}, nil
}

func (f *fakeBreaker) RecordSuccess(_ context.Context, p, token string) error {
	f.successCalls = append(f.successCalls, p)
	f.recordedSuccess = append(f.recordedSuccess, token)
	return nil
}

func (f *fakeBreaker) RecordFailure(_ context.Context, p, token string) error {
	f.failureCalls = append(f.failureCalls, p)
	f.recordedFailure = append(f.recordedFailure, token)
	return nil
}

func (f *fakeBreaker) ReleaseProbe(_ context.Context, p, token string) error {
	f.releaseCalls = append(f.releaseCalls, p)
	f.releasedTokens = append(f.releasedTokens, token)
	return nil
}

func TestFallbackCore(t *testing.T) {
	req := provider.ChatRequest{
		Model:    "gpt-test",
		Messages: []provider.Message{{Role: "user", Content: "hello"}},
	}

	t.Run("FB-01 primary succeeds with fallback count 0", func(t *testing.T) {
		p1 := provider.NewMock(provider.MockConfig{Name: "primary", ResponseText: "ok-primary"})
		p2 := &stubProvider{name: "secondary", fn: func(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
			t.Fatal("secondary must not be called when primary succeeds")
			return provider.ChatResponse{}, nil
		}}

		exec, err := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2}, nil)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		res, err := exec.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Provider != "primary" || res.FallbackCount != 0 || res.SkippedOpenCount != 0 {
			t.Fatalf("unexpected result metadata: %+v", res)
		}
		if res.Response.Choices[0].Message.Content != "ok-primary" {
			t.Fatalf("content = %q, want ok-primary", res.Response.Choices[0].Message.Content)
		}
	})

	t.Run("FB-02 fails over on 429, 5xx, and transport errors", func(t *testing.T) {
		p1 := provider.NewMock(provider.MockConfig{Name: "p1-429", ErrorStatus: http.StatusTooManyRequests})
		p2 := provider.NewMock(provider.MockConfig{Name: "p2-500", ErrorStatus: http.StatusInternalServerError})
		p3 := &stubProvider{name: "p3-net", fn: func(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
			return provider.ChatResponse{}, errors.New("connection reset by peer")
		}}
		p4 := provider.NewMock(provider.MockConfig{Name: "p4-ok", ResponseText: "from-p4"})

		exec, err := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2, p3, p4}, nil)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		res, err := exec.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Provider != "p4-ok" || res.FallbackCount != 3 || res.SkippedOpenCount != 0 {
			t.Fatalf("unexpected result metadata: %+v", res)
		}
		if res.Response.Choices[0].Message.Content != "from-p4" {
			t.Fatalf("content = %q, want from-p4", res.Response.Choices[0].Message.Content)
		}
	})

	t.Run("FB-03 per-attempt timeout cancels slow target, records failure, and falls back", func(t *testing.T) {
		br := &fakeBreaker{}
		slow := provider.NewMock(provider.MockConfig{Name: "slow", Latency: 500 * time.Millisecond})
		fast := provider.NewMock(provider.MockConfig{Name: "fast", ResponseText: "fast-reply"})

		exec, err := New(Config{AttemptTimeout: 30 * time.Millisecond}, []provider.Provider{slow, fast}, br)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		res, err := exec.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Provider != "fast" || res.FallbackCount != 1 {
			t.Fatalf("unexpected result metadata: %+v", res)
		}
		if len(br.failureCalls) != 1 || br.failureCalls[0] != "slow" {
			t.Fatalf("failureCalls = %v, want [slow]", br.failureCalls)
		}
		if len(br.successCalls) != 1 || br.successCalls[0] != "fast" {
			t.Fatalf("successCalls = %v, want [fast]", br.successCalls)
		}
	})

	t.Run("FB-03 parent deadline stops loop and releases probe without recording failure", func(t *testing.T) {
		br := &fakeBreaker{
			allowFn: func(context.Context, string) (breaker.Permit, error) {
				return breaker.Permit{Allowed: true, State: breaker.StateHalfOpen, Token: "tok-1", IsProbe: true}, nil
			},
		}
		slow := provider.NewMock(provider.MockConfig{Name: "slow", Latency: 500 * time.Millisecond})
		second := &stubProvider{name: "second", fn: func(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
			t.Fatal("second must not be called after parent deadline exceeded")
			return provider.ChatResponse{}, nil
		}}

		exec, err := New(Config{AttemptTimeout: 2 * time.Second}, []provider.Provider{slow, second}, br)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
		defer cancel()

		_, err = exec.Execute(ctx, req)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if len(br.failureCalls) != 0 {
			t.Fatalf("failureCalls = %v, want none on parent deadline", br.failureCalls)
		}
		if len(br.releaseCalls) != 1 || br.releaseCalls[0] != "slow" || br.releasedTokens[0] != "tok-1" {
			t.Fatalf("releaseCalls = %v tokens = %v, want [slow] [tok-1]", br.releaseCalls, br.releasedTokens)
		}
	})

	t.Run("FB-07 all attempted providers fail returns last upstream error", func(t *testing.T) {
		p1 := provider.NewMock(provider.MockConfig{Name: "p1", ErrorStatus: http.StatusTooManyRequests})
		p2 := provider.NewMock(provider.MockConfig{Name: "p2", ErrorStatus: http.StatusServiceUnavailable})

		exec, err := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2}, nil)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		_, err = exec.Execute(context.Background(), req)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		var provErr *provider.Error
		if !errors.As(err, &provErr) || provErr.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("err = %v, want provider.Error 503", err)
		}
		var attemptErr *AttemptError
		if !errors.As(err, &attemptErr) || attemptErr.Provider != "p2" || attemptErr.FallbackCount != 1 {
			t.Fatalf("attemptErr = %+v, want provider=p2 fallback_count=1", attemptErr)
		}
	})
}
