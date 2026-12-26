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
		"DATABASE_URL":  "postgres://tokengate:tokengate@localhost:5432/tokengate?sslmode=disable",
		"REDIS_URL":     "redis://localhost:6379/0",
		"ADMIN_API_KEY": "test-admin-secret",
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
		"ADMIN_API_KEY":      "  custom-admin-key  ",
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
	if cfg.AdminAPIKey != "custom-admin-key" {
		t.Errorf("AdminAPIKey = %q, want %q", cfg.AdminAPIKey, "custom-admin-key")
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

func TestCFG01AdminAPIKeyValidation(t *testing.T) {
	t.Run("CFG-01 rejects missing or blank ADMIN_API_KEY without leaking value", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			mutate func(map[string]string)
		}{
			{name: "missing", mutate: func(m map[string]string) { delete(m, "ADMIN_API_KEY") }},
			{name: "empty", mutate: func(m map[string]string) { m["ADMIN_API_KEY"] = "" }},
			{name: "whitespace", mutate: func(m map[string]string) { m["ADMIN_API_KEY"] = "   \t  " }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := baseEnv()
				tc.mutate(env)
				_, err := LoadFrom(mapLookup(env))
				if err == nil {
					t.Fatalf("expected error for %s ADMIN_API_KEY, got nil", tc.name)
				}
				if !strings.Contains(err.Error(), "ADMIN_API_KEY") {
					t.Errorf("error = %q, want mention of ADMIN_API_KEY", err.Error())
				}
			})
		}
	})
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

func TestFallbackAndBreakerConfig(t *testing.T) {
	t.Run("FB-08 loads defaults and custom per-target overrides", func(t *testing.T) {
		def, err := LoadFrom(mapLookup(baseEnv()))
		if err != nil {
			t.Fatalf("LoadFrom defaults: %v", err)
		}
		if len(def.FallbackChain) != 1 || def.FallbackChain[0] != "mock" {
			t.Errorf("FallbackChain = %v, want [mock]", def.FallbackChain)
		}
		if def.AttemptTimeout != 10*time.Second || def.CBFailureThreshold != 5 || def.CBCooldown != 30*time.Second || def.CBHalfOpenMaxProbes != 1 || def.CBProbeLease != 20*time.Second {
			t.Errorf("unexpected defaults: %+v", def)
		}

		env := baseEnv()
		env["FALLBACK_CHAIN"] = "mock-primary, mock-secondary"
		env["ATTEMPT_TIMEOUT"] = "4s"
		env["CB_FAILURE_THRESHOLD"] = "3"
		env["CB_COOLDOWN"] = "15s"
		env["CB_HALF_OPEN_MAX_PROBES"] = "1"
		env["CB_PROBE_LEASE"] = "12s"
		env["FALLBACK_TARGET_MOCK_PRIMARY_ERROR_STATUS"] = "500"
		env["FALLBACK_TARGET_MOCK_PRIMARY_LATENCY"] = "25ms"
		env["FALLBACK_TARGET_MOCK_SECONDARY_RESPONSE_TEXT"] = "backup ok"

		cfg, err := LoadFrom(mapLookup(env))
		if err != nil {
			t.Fatalf("LoadFrom custom: %v", err)
		}
		if len(cfg.FallbackChain) != 2 || cfg.FallbackChain[0] != "mock-primary" || cfg.FallbackChain[1] != "mock-secondary" {
			t.Fatalf("FallbackChain = %v, want [mock-primary mock-secondary]", cfg.FallbackChain)
		}
		p := cfg.MockTargets["mock-primary"]
		if p.ErrorStatus != 500 || p.Latency != 25*time.Millisecond {
			t.Errorf("mock-primary target = %+v, want status=500 latency=25ms", p)
		}
		s := cfg.MockTargets["mock-secondary"]
		if s.ResponseText != "backup ok" {
			t.Errorf("mock-secondary target = %+v, want responseText=backup ok", s)
		}
	})

	t.Run("FB-08 rejects invalid fallback and circuit breaker configuration", func(t *testing.T) {
		tests := []struct {
			name    string
			mutate  func(map[string]string)
			wantErr string
		}{
			{
				name:    "empty chain segment",
				mutate:  func(m map[string]string) { m["FALLBACK_CHAIN"] = "mock-a," },
				wantErr: "FALLBACK_CHAIN",
			},
			{
				name:    "invalid target characters",
				mutate:  func(m map[string]string) { m["FALLBACK_CHAIN"] = "mock a" },
				wantErr: "FALLBACK_CHAIN",
			},
			{
				name:    "duplicate target name",
				mutate:  func(m map[string]string) { m["FALLBACK_CHAIN"] = "mock-a,mock-a" },
				wantErr: "FALLBACK_CHAIN",
			},
			{
				name:    "zero attempt timeout",
				mutate:  func(m map[string]string) { m["ATTEMPT_TIMEOUT"] = "0s" },
				wantErr: "ATTEMPT_TIMEOUT",
			},
			{
				name:    "zero failure threshold",
				mutate:  func(m map[string]string) { m["CB_FAILURE_THRESHOLD"] = "0" },
				wantErr: "CB_FAILURE_THRESHOLD",
			},
			{
				name:    "zero cooldown",
				mutate:  func(m map[string]string) { m["CB_COOLDOWN"] = "0s" },
				wantErr: "CB_COOLDOWN",
			},
			{
				name:    "half-open max probes not 1",
				mutate:  func(m map[string]string) { m["CB_HALF_OPEN_MAX_PROBES"] = "2" },
				wantErr: "CB_HALF_OPEN_MAX_PROBES",
			},
			{
				name: "probe lease not greater than attempt timeout",
				mutate: func(m map[string]string) {
					m["ATTEMPT_TIMEOUT"] = "10s"
					m["CB_PROBE_LEASE"] = "10s"
				},
				wantErr: "CB_PROBE_LEASE",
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
	})
}
