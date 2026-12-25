package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func mapLookup(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func baseEnv() map[string]string {
	return map[string]string{
		"DATABASE_URL": "postgres://tokengate:tokengate@localhost:5432/tokengate?sslmode=disable",
		"REDIS_URL":    "redis://localhost:6379/0",
	}
}

func TestLoadFromDefaults(t *testing.T) {
	cfg, err := LoadFrom(mapLookup(baseEnv()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Port != 8080 {
		t.Errorf("Port = %d, want 8080", cfg.Port)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want %v", cfg.LogLevel, slog.LevelInfo)
	}
	if cfg.ShutdownTimeout != 10*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 10s", cfg.ShutdownTimeout)
	}
	if cfg.MockLatency != 0 {
		t.Errorf("MockLatency = %v, want 0s", cfg.MockLatency)
	}
	if cfg.MockErrorStatus != 0 {
		t.Errorf("MockErrorStatus = %d, want 0", cfg.MockErrorStatus)
	}
	if cfg.MockResponseText != "" {
		t.Errorf("MockResponseText = %q, want empty", cfg.MockResponseText)
	}
}

func TestLoadFromCustomValues(t *testing.T) {
	env := map[string]string{
		"PORT":               "9090",
		"LOG_LEVEL":          "DEBUG",
		"SHUTDOWN_TIMEOUT":   "25s",
		"DATABASE_URL":       "postgresql://user:pass@db:5432/app",
		"REDIS_URL":          "rediss://cache:6380/1",
		"MOCK_LATENCY":       "250ms",
		"MOCK_ERROR_STATUS":  "429",
		"MOCK_RESPONSE_TEXT": "  hello mock  ",
	}

	cfg, err := LoadFrom(mapLookup(env))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Port != 9090 {
		t.Errorf("Port = %d, want 9090", cfg.Port)
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v, want %v", cfg.LogLevel, slog.LevelDebug)
	}
	if cfg.ShutdownTimeout != 25*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 25s", cfg.ShutdownTimeout)
	}
	if cfg.DatabaseURL != env["DATABASE_URL"] {
		t.Errorf("DatabaseURL = %q, want %q", cfg.DatabaseURL, env["DATABASE_URL"])
	}
	if cfg.RedisURL != env["REDIS_URL"] {
		t.Errorf("RedisURL = %q, want %q", cfg.RedisURL, env["REDIS_URL"])
	}
	if cfg.MockLatency != 250*time.Millisecond {
		t.Errorf("MockLatency = %v, want 250ms", cfg.MockLatency)
	}
	if cfg.MockErrorStatus != 429 {
		t.Errorf("MockErrorStatus = %d, want 429", cfg.MockErrorStatus)
	}
	if cfg.MockResponseText != "hello mock" {
		t.Errorf("MockResponseText = %q, want %q", cfg.MockResponseText, "hello mock")
	}
}

func TestLoadFromErrors(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(map[string]string)
		wantErr string
	}{
		{
			name:    "missing DATABASE_URL",
			mutate:  func(m map[string]string) { delete(m, "DATABASE_URL") },
			wantErr: "DATABASE_URL",
		},
		{
			name:    "blank DATABASE_URL",
			mutate:  func(m map[string]string) { m["DATABASE_URL"] = "   " },
			wantErr: "DATABASE_URL",
		},
		{
			name:    "invalid DATABASE_URL scheme",
			mutate:  func(m map[string]string) { m["DATABASE_URL"] = "mysql://localhost/db" },
			wantErr: "DATABASE_URL",
		},
		{
			name:    "missing REDIS_URL",
			mutate:  func(m map[string]string) { delete(m, "REDIS_URL") },
			wantErr: "REDIS_URL",
		},
		{
			name:    "invalid REDIS_URL scheme",
			mutate:  func(m map[string]string) { m["REDIS_URL"] = "http://localhost:6379" },
			wantErr: "REDIS_URL",
		},
		{
			name:    "non-numeric PORT",
			mutate:  func(m map[string]string) { m["PORT"] = "abc" },
			wantErr: "PORT",
		},
		{
			name:    "zero PORT",
			mutate:  func(m map[string]string) { m["PORT"] = "0" },
			wantErr: "PORT",
		},
		{
			name:    "PORT above max",
			mutate:  func(m map[string]string) { m["PORT"] = "65536" },
			wantErr: "PORT",
		},
		{
			name:    "invalid LOG_LEVEL",
			mutate:  func(m map[string]string) { m["LOG_LEVEL"] = "verbose" },
			wantErr: "LOG_LEVEL",
		},
		{
			name:    "invalid SHUTDOWN_TIMEOUT format",
			mutate:  func(m map[string]string) { m["SHUTDOWN_TIMEOUT"] = "abc" },
			wantErr: "SHUTDOWN_TIMEOUT",
		},
		{
			name:    "zero SHUTDOWN_TIMEOUT",
			mutate:  func(m map[string]string) { m["SHUTDOWN_TIMEOUT"] = "0s" },
			wantErr: "SHUTDOWN_TIMEOUT",
		},
		{
			name:    "negative SHUTDOWN_TIMEOUT",
			mutate:  func(m map[string]string) { m["SHUTDOWN_TIMEOUT"] = "-5s" },
			wantErr: "SHUTDOWN_TIMEOUT",
		},
		{
			name:    "invalid MOCK_LATENCY format",
			mutate:  func(m map[string]string) { m["MOCK_LATENCY"] = "slow" },
			wantErr: "MOCK_LATENCY",
		},
		{
			name:    "negative MOCK_LATENCY",
			mutate:  func(m map[string]string) { m["MOCK_LATENCY"] = "-10ms" },
			wantErr: "MOCK_LATENCY",
		},
		{
			name:    "non-numeric MOCK_ERROR_STATUS",
			mutate:  func(m map[string]string) { m["MOCK_ERROR_STATUS"] = "err" },
			wantErr: "MOCK_ERROR_STATUS",
		},
		{
			name:    "MOCK_ERROR_STATUS below 400",
			mutate:  func(m map[string]string) { m["MOCK_ERROR_STATUS"] = "200" },
			wantErr: "MOCK_ERROR_STATUS",
		},
		{
			name:    "MOCK_ERROR_STATUS above 599",
			mutate:  func(m map[string]string) { m["MOCK_ERROR_STATUS"] = "600" },
			wantErr: "MOCK_ERROR_STATUS",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := baseEnv()
			tc.mutate(env)

			_, err := LoadFrom(mapLookup(env))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestLoadFromErrorsRedactURLCredentials(t *testing.T) {
	tests := []struct {
		name   string
		key    string
		value  string
		secret string
	}{
		{
			name:   "DATABASE_URL invalid scheme",
			key:    "DATABASE_URL",
			value:  "mysql://admin:TOPSECRET123@db.internal:3306/prod",
			secret: "TOPSECRET123",
		},
		{
			name:   "REDIS_URL invalid scheme",
			key:    "REDIS_URL",
			value:  "http://:REDISSECRET@cache:6379/0",
			secret: "REDISSECRET",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := baseEnv()
			env[tc.key] = tc.value

			_, err := LoadFrom(mapLookup(env))
			if err == nil {
				t.Fatalf("expected error for invalid %s, got nil", tc.key)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.key) {
				t.Errorf("error = %q, want substring %q", msg, tc.key)
			}
			if strings.Contains(msg, tc.secret) || strings.Contains(msg, tc.value) {
				t.Errorf("error leaked credentials or raw URL: %q", msg)
			}
		})
	}
}
