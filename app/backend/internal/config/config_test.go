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

func TestTargetProviderConfig(t *testing.T) {
	t.Run("CFG-01 defaults target type to mock and rejects unknown type", func(t *testing.T) {
		env := baseEnv()
		env["FALLBACK_CHAIN"] = "primary,backup"
		env["FALLBACK_TARGET_PRIMARY_TYPE"] = "  OPENAI  "
		env["FALLBACK_TARGET_PRIMARY_API_KEY"] = "sk-test-123"

		cfg, err := LoadFrom(mapLookup(env))
		if err != nil {
			t.Fatalf("LoadFrom: %v", err)
		}
		if cfg.Targets["primary"].Type != "openai" {
			t.Errorf("primary type = %q, want openai", cfg.Targets["primary"].Type)
		}
		if cfg.Targets["backup"].Type != "mock" {
			t.Errorf("backup type = %q, want mock", cfg.Targets["backup"].Type)
		}

		bad := baseEnv()
		bad["FALLBACK_CHAIN"] = "primary"
		bad["FALLBACK_TARGET_PRIMARY_TYPE"] = "anthropic"
		_, err = LoadFrom(mapLookup(bad))
		if err == nil || !strings.Contains(err.Error(), "FALLBACK_TARGET_PRIMARY_TYPE") {
			t.Errorf("expected error naming FALLBACK_TARGET_PRIMARY_TYPE, got %v", err)
		}
	})

	t.Run("CFG-02 requires API key and redacts invalid BASE_URL without leaking secrets", func(t *testing.T) {
		missingKey := baseEnv()
		missingKey["FALLBACK_CHAIN"] = "openai-primary"
		missingKey["FALLBACK_TARGET_OPENAI_PRIMARY_TYPE"] = "openai"
		missingKey["FALLBACK_TARGET_OPENAI_PRIMARY_API_KEY"] = "   "
		_, err := LoadFrom(mapLookup(missingKey))
		if err == nil || !strings.Contains(err.Error(), "FALLBACK_TARGET_OPENAI_PRIMARY_API_KEY") {
			t.Errorf("expected error naming API_KEY env var, got %v", err)
		}

		cases := []struct {
			name   string
			url    string
			secret string
		}{
			{name: "invalid scheme", url: "ftp://secret:PASS1@example.com/v1", secret: "PASS1"},
			{name: "empty host", url: "https:///v1", secret: "https:///v1"},
			{name: "userinfo", url: "https://user:PASS2@api.openai.com/v1", secret: "PASS2"},
			{name: "query", url: "https://api.openai.com/v1?api_key=SECRETQ", secret: "SECRETQ"},
			{name: "fragment", url: "https://api.openai.com/v1#FRAGSECRET", secret: "FRAGSECRET"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := baseEnv()
				env["FALLBACK_CHAIN"] = "openai-primary"
				env["FALLBACK_TARGET_OPENAI_PRIMARY_TYPE"] = "openai"
				env["FALLBACK_TARGET_OPENAI_PRIMARY_API_KEY"] = "sk-valid-key"
				env["FALLBACK_TARGET_OPENAI_PRIMARY_BASE_URL"] = tc.url

				_, err := LoadFrom(mapLookup(env))
				if err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
				msg := err.Error()
				if !strings.Contains(msg, "FALLBACK_TARGET_OPENAI_PRIMARY_BASE_URL") {
					t.Errorf("error = %q, want env var name", msg)
				}
				if strings.Contains(msg, tc.secret) || strings.Contains(msg, tc.url) || strings.Contains(msg, "sk-valid-key") {
					t.Errorf("error leaked raw URL or secret: %q", msg)
				}
			})
		}
	})

	t.Run("CFG-03 defaults OpenAI base URL and trims optional model override", func(t *testing.T) {
		env := baseEnv()
		env["FALLBACK_CHAIN"] = "openai-primary,local-vllm"
		env["FALLBACK_TARGET_OPENAI_PRIMARY_TYPE"] = "openai"
		env["FALLBACK_TARGET_OPENAI_PRIMARY_API_KEY"] = "  sk-primary  "
		env["FALLBACK_TARGET_OPENAI_PRIMARY_MODEL"] = "  gpt-4o-mini  "
		env["FALLBACK_TARGET_LOCAL_VLLM_TYPE"] = "openai"
		env["FALLBACK_TARGET_LOCAL_VLLM_API_KEY"] = "local-token"
		env["FALLBACK_TARGET_LOCAL_VLLM_BASE_URL"] = "http://localhost:8000/v1/"

		cfg, err := LoadFrom(mapLookup(env))
		if err != nil {
			t.Fatalf("LoadFrom: %v", err)
		}

		p := cfg.Targets["openai-primary"]
		if p.BaseURL != "https://api.openai.com/v1" || p.APIKey != "sk-primary" || p.Model != "gpt-4o-mini" {
			t.Errorf("openai-primary = %+v, want default base URL, trimmed key and model", p)
		}
		v := cfg.Targets["local-vllm"]
		if v.BaseURL != "http://localhost:8000/v1" || v.APIKey != "local-token" || v.Model != "" {
			t.Errorf("local-vllm = %+v, want normalized localhost base URL", v)
		}
	})
}

func TestRateLimitDefaultsConfig(t *testing.T) {
	t.Run("RL-01 defaults DEFAULT_RPM_LIMIT to 60 and DEFAULT_TPM_LIMIT to 100000", func(t *testing.T) {
		cfg, err := LoadFrom(mapLookup(baseEnv()))
		if err != nil {
			t.Fatalf("LoadFrom defaults: %v", err)
		}
		if cfg.DefaultRPMLimit != 60 || cfg.DefaultTPMLimit != 100000 {
			t.Errorf("got RPM=%d TPM=%d, want 60/100000", cfg.DefaultRPMLimit, cfg.DefaultTPMLimit)
		}

		env := baseEnv()
		env["DEFAULT_RPM_LIMIT"] = "  120  "
		env["DEFAULT_TPM_LIMIT"] = "2147483647"
		custom, err := LoadFrom(mapLookup(env))
		if err != nil {
			t.Fatalf("LoadFrom custom: %v", err)
		}
		if custom.DefaultRPMLimit != 120 || custom.DefaultTPMLimit != 2147483647 {
			t.Errorf("got RPM=%d TPM=%d, want 120/2147483647", custom.DefaultRPMLimit, custom.DefaultTPMLimit)
		}
	})

	t.Run("RL-01 rejects non-integer, non-positive, and >MaxInt32 rate limit env vars", func(t *testing.T) {
		cases := []struct {
			key string
			val string
		}{
			{key: "DEFAULT_RPM_LIMIT", val: "abc"},
			{key: "DEFAULT_RPM_LIMIT", val: "0"},
			{key: "DEFAULT_RPM_LIMIT", val: "-5"},
			{key: "DEFAULT_RPM_LIMIT", val: "2147483648"},
			{key: "DEFAULT_TPM_LIMIT", val: "1.5"},
			{key: "DEFAULT_TPM_LIMIT", val: "0"},
			{key: "DEFAULT_TPM_LIMIT", val: "-100"},
			{key: "DEFAULT_TPM_LIMIT", val: "2147483648"},
		}
		for _, tc := range cases {
			t.Run(tc.key+"="+tc.val, func(t *testing.T) {
				env := baseEnv()
				env[tc.key] = tc.val
				_, err := LoadFrom(mapLookup(env))
				if err == nil {
					t.Fatalf("expected error for %s=%q, got nil", tc.key, tc.val)
				}
				if !strings.Contains(err.Error(), tc.key) {
					t.Errorf("error = %q, want env var name %q", err.Error(), tc.key)
				}
			})
		}
	})
}

func TestBudgetDefaultsConfig(t *testing.T) {
	t.Run("BUD-01 defaults budget to 0 and input/output prices to 1000000/3000000", func(t *testing.T) {
		cfg, err := LoadFrom(mapLookup(baseEnv()))
		if err != nil {
			t.Fatalf("LoadFrom defaults: %v", err)
		}
		if cfg.DefaultMonthlyBudgetMicroUSD != 0 {
			t.Errorf("DefaultMonthlyBudgetMicroUSD = %d, want 0", cfg.DefaultMonthlyBudgetMicroUSD)
		}
		if cfg.DefaultInputPriceMicroUSDPer1M != 1_000_000 || cfg.DefaultOutputPriceMicroUSDPer1M != 3_000_000 {
			t.Errorf("prices = %d/%d, want 1000000/3000000", cfg.DefaultInputPriceMicroUSDPer1M, cfg.DefaultOutputPriceMicroUSDPer1M)
		}

		env := baseEnv()
		env["DEFAULT_MONTHLY_BUDGET_MICRO_USD"] = " 9000000000000 "
		env["DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M"] = "0"
		env["DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M"] = "1000000000"
		custom, err := LoadFrom(mapLookup(env))
		if err != nil {
			t.Fatalf("LoadFrom custom: %v", err)
		}
		if custom.DefaultMonthlyBudgetMicroUSD != 9_000_000_000_000 || custom.DefaultInputPriceMicroUSDPer1M != 0 || custom.DefaultOutputPriceMicroUSDPer1M != 1_000_000_000 {
			t.Errorf("unexpected custom budget config: %+v", custom)
		}
	})

	t.Run("BUD-01 rejects non-integer, negative, and out-of-bounds budget/price env vars", func(t *testing.T) {
		cases := []struct {
			key string
			val string
		}{
			{key: "DEFAULT_MONTHLY_BUDGET_MICRO_USD", val: "abc"},
			{key: "DEFAULT_MONTHLY_BUDGET_MICRO_USD", val: "-1"},
			{key: "DEFAULT_MONTHLY_BUDGET_MICRO_USD", val: "9000000000001"},
			{key: "DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M", val: "1.5"},
			{key: "DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M", val: "-1"},
			{key: "DEFAULT_INPUT_PRICE_MICRO_USD_PER_1M", val: "1000000001"},
			{key: "DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M", val: "nope"},
			{key: "DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M", val: "-5"},
			{key: "DEFAULT_OUTPUT_PRICE_MICRO_USD_PER_1M", val: "1000000001"},
		}
		for _, tc := range cases {
			t.Run(tc.key+"="+tc.val, func(t *testing.T) {
				env := baseEnv()
				env[tc.key] = tc.val
				_, err := LoadFrom(mapLookup(env))
				if err == nil {
					t.Fatalf("expected error for %s=%q, got nil", tc.key, tc.val)
				}
				if !strings.Contains(err.Error(), tc.key) {
					t.Errorf("error = %q, want env var name %q", err.Error(), tc.key)
				}
			})
		}
	})
}

func TestPII01DefaultPIIPolicyConfig(t *testing.T) {
	t.Run("PII-01 defaults DEFAULT_PII_POLICY to off and normalizes valid values", func(t *testing.T) {
		cfg, err := LoadFrom(mapLookup(baseEnv()))
		if err != nil {
			t.Fatalf("LoadFrom defaults: %v", err)
		}
		if cfg.DefaultPIIPolicy != "off" {
			t.Errorf("DefaultPIIPolicy = %q, want off", cfg.DefaultPIIPolicy)
		}

		for _, tc := range []struct {
			raw  string
			want string
		}{
			{"", "off"},
			{"   ", "off"},
			{" OFF ", "off"},
			{"Block", "block"},
			{" redact\t", "redact"},
		} {
			env := baseEnv()
			env["DEFAULT_PII_POLICY"] = tc.raw
			got, err := LoadFrom(mapLookup(env))
			if err != nil {
				t.Fatalf("LoadFrom(%q): %v", tc.raw, err)
			}
			if got.DefaultPIIPolicy != tc.want {
				t.Errorf("DefaultPIIPolicy(%q) = %q, want %q", tc.raw, got.DefaultPIIPolicy, tc.want)
			}
		}
	})

	t.Run("PII-01 fails startup with env var name for invalid DEFAULT_PII_POLICY", func(t *testing.T) {
		for _, bad := range []string{"warn", "mask", "strict"} {
			env := baseEnv()
			env["DEFAULT_PII_POLICY"] = bad
			_, err := LoadFrom(mapLookup(env))
			if err == nil {
				t.Fatalf("expected error for DEFAULT_PII_POLICY=%q, got nil", bad)
			}
			if !strings.Contains(err.Error(), "DEFAULT_PII_POLICY") {
				t.Errorf("error = %q, want DEFAULT_PII_POLICY", err.Error())
			}
		}
	})
}
