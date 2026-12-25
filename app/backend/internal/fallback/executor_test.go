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

func TestFallbackGuardsAndObservability(t *testing.T) {
	req := provider.ChatRequest{
		Model:    "gpt-test",
		Messages: []provider.Message{{Role: "user", Content: "hello"}},
	}

	t.Run("FB-04 client 4xx stops immediately without fallback or recording failure", func(t *testing.T) {
		br := &fakeBreaker{}
		p1 := provider.NewMock(provider.MockConfig{Name: "primary", ErrorStatus: http.StatusBadRequest})
		p2 := &stubProvider{name: "secondary", fn: func(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
			t.Fatal("secondary must not be called after client 4xx")
			return provider.ChatResponse{}, nil
		}}

		exec, err := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2}, br)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		_, err = exec.Execute(context.Background(), req)
		var provErr *provider.Error
		if !errors.As(err, &provErr) || provErr.StatusCode != http.StatusBadRequest {
			t.Fatalf("err = %v, want 400 provider.Error", err)
		}
		if len(br.failureCalls) != 0 {
			t.Fatalf("failureCalls = %v, want none on 4xx", br.failureCalls)
		}
	})

	t.Run("FB-04 client 4xx on fallback stops chain immediately", func(t *testing.T) {
		br := &fakeBreaker{}
		p1 := provider.NewMock(provider.MockConfig{Name: "p1", ErrorStatus: http.StatusInternalServerError})
		p2 := provider.NewMock(provider.MockConfig{Name: "p2", ErrorStatus: http.StatusUnprocessableEntity})
		p3 := &stubProvider{name: "p3", fn: func(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
			t.Fatal("p3 must not be called after p2 returned 422")
			return provider.ChatResponse{}, nil
		}}

		exec, err := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2, p3}, br)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		_, err = exec.Execute(context.Background(), req)
		var provErr *provider.Error
		if !errors.As(err, &provErr) || provErr.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("err = %v, want 422 provider.Error", err)
		}
		var attemptErr *AttemptError
		if !errors.As(err, &attemptErr) || attemptErr.Provider != "p2" || attemptErr.FallbackCount != 1 {
			t.Fatalf("attemptErr = %+v, want provider=p2 fallback_count=1", attemptErr)
		}
		if len(br.failureCalls) != 1 || br.failureCalls[0] != "p1" {
			t.Fatalf("failureCalls = %v, want [p1] only", br.failureCalls)
		}
	})

	t.Run("FB-05 client cancel stops immediately without fallback or recording failure", func(t *testing.T) {
		br := &fakeBreaker{}
		ctx, cancel := context.WithCancel(context.Background())
		p1 := &stubProvider{name: "p1", fn: func(callCtx context.Context, _ provider.ChatRequest) (provider.ChatResponse, error) {
			cancel()
			<-callCtx.Done()
			return provider.ChatResponse{}, callCtx.Err()
		}}
		p2 := &stubProvider{name: "p2", fn: func(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
			t.Fatal("p2 must not be called after context.Canceled")
			return provider.ChatResponse{}, nil
		}}

		exec, err := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2}, br)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		_, err = exec.Execute(ctx, req)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		var attemptErr *AttemptError
		if !errors.As(err, &attemptErr) || attemptErr.Provider != "p1" || attemptErr.FallbackCount != 0 {
			t.Fatalf("attemptErr = %+v, want provider=p1 fallback_count=0", attemptErr)
		}
		if len(br.failureCalls) != 0 {
			t.Fatalf("failureCalls = %v, want none on cancel", br.failureCalls)
		}
	})

	t.Run("OBS-01 reports skipped open and failed counts accurately", func(t *testing.T) {
		br := &fakeBreaker{
			allowFn: func(_ context.Context, p string) (breaker.Permit, error) {
				if p == "p1-open" {
					return breaker.Permit{Allowed: false, State: breaker.StateOpen}, nil
				}
				return breaker.Permit{Allowed: true, State: breaker.StateClosed}, nil
			},
		}
		p1 := provider.NewMock(provider.MockConfig{Name: "p1-open"})
		p2 := provider.NewMock(provider.MockConfig{Name: "p2-500", ErrorStatus: http.StatusInternalServerError})
		p3 := provider.NewMock(provider.MockConfig{Name: "p3-ok", ResponseText: "ok"})

		exec, err := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2, p3}, br)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		res, err := exec.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Provider != "p3-ok" || res.FallbackCount != 2 || res.SkippedOpenCount != 1 {
			t.Fatalf("unexpected metadata: %+v", res)
		}
	})

	t.Run("FB-06 returns ErrAllProvidersUnavailable when every target is OPEN", func(t *testing.T) {
		br := &fakeBreaker{
			allowFn: func(context.Context, string) (breaker.Permit, error) {
				return breaker.Permit{Allowed: false, State: breaker.StateOpen}, nil
			},
		}
		p1 := &stubProvider{name: "p1", fn: func(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
			t.Fatal("p1 must not be called while OPEN")
			return provider.ChatResponse{}, nil
		}}
		p2 := &stubProvider{name: "p2", fn: func(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
			t.Fatal("p2 must not be called while OPEN")
			return provider.ChatResponse{}, nil
		}}

		exec, err := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2}, br)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		_, err = exec.Execute(context.Background(), req)
		if !errors.Is(err, ErrAllProvidersUnavailable) {
			t.Fatalf("err = %v, want ErrAllProvidersUnavailable", err)
		}
		var attemptErr *AttemptError
		if !errors.As(err, &attemptErr) || attemptErr.Provider != "" || attemptErr.FallbackCount != 2 || attemptErr.SkippedOpenCount != 2 {
			t.Fatalf("attemptErr = %+v, want provider=\"\" fallback_count=2 skipped_open=2", attemptErr)
		}
	})

	t.Run("FB-05 post-Allow cancel after prior failure returns context.Canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		br := &fakeBreaker{
			allowFn: func(_ context.Context, p string) (breaker.Permit, error) {
				if p == "p2" {
					cancel()
					return breaker.Permit{Allowed: true, State: breaker.StateHalfOpen, Token: "tok-2", IsProbe: true}, nil
				}
				return breaker.Permit{Allowed: true, State: breaker.StateClosed}, nil
			},
		}
		p1 := provider.NewMock(provider.MockConfig{Name: "p1", ErrorStatus: http.StatusInternalServerError})
		p2 := &stubProvider{name: "p2", fn: func(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
			t.Fatal("p2 must not be called when ctx canceled during Allow")
			return provider.ChatResponse{}, nil
		}}

		exec, err := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2}, br)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		_, err = exec.Execute(ctx, req)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if len(br.releaseCalls) != 1 || br.releaseCalls[0] != "p2" || br.releasedTokens[0] != "tok-2" {
			t.Fatalf("releaseCalls = %v tokens = %v, want [p2] [tok-2] (CB-04)", br.releaseCalls, br.releasedTokens)
		}
	})

	t.Run("FB-07 upstream context.Canceled while parent active is treated as retryable", func(t *testing.T) {
		br := &fakeBreaker{}
		p1 := &stubProvider{name: "p1", fn: func(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
			return provider.ChatResponse{}, context.Canceled
		}}
		p2 := provider.NewMock(provider.MockConfig{Name: "p2", ResponseText: "recovered"})

		exec, err := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2}, br)
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		res, err := exec.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Provider != "p2" || res.FallbackCount != 1 {
			t.Fatalf("unexpected metadata: %+v", res)
		}
		if len(br.failureCalls) != 1 || br.failureCalls[0] != "p1" {
			t.Fatalf("failureCalls = %v, want [p1]", br.failureCalls)
		}
	})
}
