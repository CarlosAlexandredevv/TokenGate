package fallback

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/breaker"
	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
)

type spyBreaker struct {
	mu             sync.Mutex
	allowPermit    map[string]breaker.Permit
	successes      map[string]int
	failures       map[string]int
	releasedProbes map[string]int
}

func newSpyBreaker() *spyBreaker {
	return &spyBreaker{
		allowPermit:    make(map[string]breaker.Permit),
		successes:      make(map[string]int),
		failures:       make(map[string]int),
		releasedProbes: make(map[string]int),
	}
}

func (s *spyBreaker) Allow(_ context.Context, name string) (breaker.Permit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.allowPermit[name]; ok {
		return p, nil
	}
	return breaker.Permit{Allowed: true}, nil
}

func (s *spyBreaker) RecordSuccess(_ context.Context, name string, _ string) error {
	s.mu.Lock()
	s.successes[name]++
	s.mu.Unlock()
	return nil
}

func (s *spyBreaker) RecordFailure(_ context.Context, name string, _ string) error {
	s.mu.Lock()
	s.failures[name]++
	s.mu.Unlock()
	return nil
}

func (s *spyBreaker) ReleaseProbe(_ context.Context, name string, _ string) error {
	s.mu.Lock()
	s.releasedProbes[name]++
	s.mu.Unlock()
	return nil
}

type emptyStreamProvider struct {
	name string
}

func (p emptyStreamProvider) Name() string { return p.name }
func (p emptyStreamProvider) ChatCompletion(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
	return provider.ChatResponse{}, nil
}
func (p emptyStreamProvider) ChatCompletionStream(context.Context, provider.ChatRequest) (provider.Stream, error) {
	return emptyStream{}, nil
}

type emptyStream struct{}

func (emptyStream) Next(context.Context) (provider.StreamChunk, error) {
	return provider.StreamChunk{}, io.EOF
}
func (emptyStream) Close() error { return nil }

type nonStreamingProvider struct{ name string }

func (p nonStreamingProvider) Name() string { return p.name }
func (p nonStreamingProvider) ChatCompletion(context.Context, provider.ChatRequest) (provider.ChatResponse, error) {
	return provider.ChatResponse{}, nil
}

func TestExecuteStreamFallbackAndBreaker(t *testing.T) {
	req := provider.ChatRequest{
		Model:    "gpt-4o-mini",
		Messages: []provider.Message{{Role: "user", Content: "hello"}},
		Stream:   true,
	}

	t.Run("SSE-05 falls back on pre-first-chunk 500, empty stream, and TTFT timeout", func(t *testing.T) {
		sb := newSpyBreaker()
		p1 := provider.NewMock(provider.MockConfig{Name: "p1-500", ErrorStatus: http.StatusInternalServerError})
		p2 := emptyStreamProvider{name: "p2-empty"}
		p3 := provider.NewMock(provider.MockConfig{Name: "p3-slow", Latency: 200 * time.Millisecond})
		p4 := provider.NewMock(provider.MockConfig{Name: "p4-ok", ResponseText: "recovered stream"})

		exec, err := New(Config{AttemptTimeout: 40 * time.Millisecond}, []provider.Provider{p1, p2, p3, p4}, sb)
		if err != nil {
			t.Fatalf("New err = %v", err)
		}

		res, err := exec.ExecuteStream(context.Background(), req)
		if err != nil {
			t.Fatalf("ExecuteStream err = %v", err)
		}
		if res.Provider != "p4-ok" || res.FallbackCount != 3 {
			t.Errorf("res = {Provider:%q FallbackCount:%d}, want p4-ok / 3", res.Provider, res.FallbackCount)
		}

		// Breaker must not record success until Finish(StreamOutcomeSuccess)
		if sb.successes["p4-ok"] != 0 {
			t.Errorf("expected 0 successes before Finish, got %d", sb.successes["p4-ok"])
		}
		res.Finish(StreamOutcomeSuccess)
		res.Finish(StreamOutcomeFailure) // idempotent: ignored

		if sb.failures["p1-500"] != 1 || sb.failures["p2-empty"] != 1 || sb.failures["p3-slow"] != 1 {
			t.Errorf("failures = %+v, want 1 each for p1/p2/p3", sb.failures)
		}
		if sb.successes["p4-ok"] != 1 || sb.failures["p4-ok"] != 0 {
			t.Errorf("p4-ok successes=%d failures=%d, want 1 / 0", sb.successes["p4-ok"], sb.failures["p4-ok"])
		}
	})

	t.Run("SSE-05 non-retryable 4xx stops immediately without fallback or breaker failure", func(t *testing.T) {
		sb := newSpyBreaker()
		p1 := provider.NewMock(provider.MockConfig{Name: "p1-400", ErrorStatus: http.StatusBadRequest})
		p2 := provider.NewMock(provider.MockConfig{Name: "p2-ok"})

		exec, _ := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2}, sb)
		_, err := exec.ExecuteStream(context.Background(), req)
		var provErr *provider.Error
		if !errors.As(err, &provErr) || provErr.StatusCode != http.StatusBadRequest {
			t.Fatalf("err = %v, want 400 provider.Error", err)
		}
		if sb.failures["p1-400"] != 0 {
			t.Errorf("4xx must not record breaker failure, got %d", sb.failures["p1-400"])
		}
	})

	t.Run("SSE-07 and SSE-08 Finish records failure on mid-stream error and releases probe on cancel without tripping breaker", func(t *testing.T) {
		sb := newSpyBreaker()
		sb.allowPermit["p1"] = breaker.Permit{Allowed: true, IsProbe: true, Token: "tok-1"}
		p1 := provider.NewMock(provider.MockConfig{Name: "p1", ResponseText: "a b c"})

		exec, _ := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1}, sb)
		res, err := exec.ExecuteStream(context.Background(), req)
		if err != nil {
			t.Fatalf("ExecuteStream err = %v", err)
		}
		res.Finish(StreamOutcomeCanceled)
		if sb.failures["p1"] != 0 || sb.releasedProbes["p1"] != 1 {
			t.Errorf("cancel: failures=%d releasedProbes=%d, want 0 / 1", sb.failures["p1"], sb.releasedProbes["p1"])
		}

		res2, err := exec.ExecuteStream(context.Background(), req)
		if err != nil {
			t.Fatalf("ExecuteStream 2 err = %v", err)
		}
		res2.Finish(StreamOutcomeFailure)
		if sb.failures["p1"] != 1 {
			t.Errorf("mid-stream failure: failures=%d, want 1", sb.failures["p1"])
		}
	})

	t.Run("AttemptTimeout bounds TTFT only, not total stream duration", func(t *testing.T) {
		// First chunk arrives immediately (Latency=0); subsequent chunks take 25ms * 4 = 100ms > AttemptTimeout(40ms)
		p1 := provider.NewMock(provider.MockConfig{
			Name:         "p1-long",
			ChunkDelay:   25 * time.Millisecond,
			ResponseText: "one two three four",
		})
		exec, _ := New(Config{AttemptTimeout: 40 * time.Millisecond}, []provider.Provider{p1}, nil)
		res, err := exec.ExecuteStream(context.Background(), req)
		if err != nil {
			t.Fatalf("ExecuteStream err = %v", err)
		}
		defer res.Finish(StreamOutcomeSuccess)

		chunks := 1 // FirstChunk
		for {
			_, err := res.Stream.Next(context.Background())
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("Next err = %v (stream should not be killed by TTFT AttemptTimeout)", err)
			}
			chunks++
		}
		if chunks < 5 {
			t.Errorf("chunks = %d, want >= 5", chunks)
		}
	})

	t.Run("non-streaming provider falls back to streaming provider", func(t *testing.T) {
		p1 := nonStreamingProvider{name: "no-stream"}
		p2 := provider.NewMock(provider.MockConfig{Name: "stream-ok", ResponseText: "ok"})
		exec, _ := New(Config{AttemptTimeout: time.Second}, []provider.Provider{p1, p2}, nil)
		res, err := exec.ExecuteStream(context.Background(), req)
		if err != nil {
			t.Fatalf("ExecuteStream err = %v", err)
		}
		res.Finish(StreamOutcomeSuccess)
		if res.Provider != "stream-ok" || res.FallbackCount != 1 {
			t.Errorf("got provider=%q fallback=%d, want stream-ok / 1", res.Provider, res.FallbackCount)
		}
	})
}
