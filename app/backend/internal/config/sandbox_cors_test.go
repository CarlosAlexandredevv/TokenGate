package config

import (
	"testing"
	"time"
)

func sandboxBaseEnv() map[string]string {
	return map[string]string{
		"DATABASE_URL":  "postgres://user:pass@localhost:5432/tokengate?sslmode=disable",
		"REDIS_URL":     "redis://localhost:6379/0",
		"ADMIN_API_KEY": "test-admin-key",
	}
}

func sandboxMapLookup(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

func TestCORSAndSandboxConfig(t *testing.T) {
	t.Run("defaults are fail-closed and safe", func(t *testing.T) {
		cfg, err := LoadFrom(sandboxMapLookup(sandboxBaseEnv()))
		if err != nil {
			t.Fatalf("LoadFrom: %v", err)
		}
		if len(cfg.CORSAllowedOrigins) != 0 {
			t.Errorf("CORSAllowedOrigins = %v, want empty", cfg.CORSAllowedOrigins)
		}
		if cfg.SandboxEnabled {
			t.Errorf("SandboxEnabled = true, want false")
		}
		if cfg.SandboxRateLimitIPRPM != 20 || cfg.SandboxRateLimitGlobalRPM != 120 {
			t.Errorf("unexpected sandbox RPM defaults: ip=%d global=%d", cfg.SandboxRateLimitIPRPM, cfg.SandboxRateLimitGlobalRPM)
		}
		if cfg.SandboxMaxInjectedLatency != 2*time.Second {
			t.Errorf("SandboxMaxInjectedLatency = %v, want 2s", cfg.SandboxMaxInjectedLatency)
		}
	})

	t.Run("parses valid CORS origins and sandbox overrides", func(t *testing.T) {
		env := sandboxBaseEnv()
		env["CORS_ALLOWED_ORIGINS"] = "http://localhost:3000, https://tokengate.vercel.app , http://localhost:3000"
		env["SANDBOX_ENABLED"] = "true"
		env["SANDBOX_RATE_LIMIT_IP_RPM"] = "15"
		env["SANDBOX_RATE_LIMIT_GLOBAL_RPM"] = "90"
		env["SANDBOX_MAX_INJECTED_LATENCY"] = "1500ms"

		cfg, err := LoadFrom(sandboxMapLookup(env))
		if err != nil {
			t.Fatalf("LoadFrom: %v", err)
		}
		if len(cfg.CORSAllowedOrigins) != 2 || cfg.CORSAllowedOrigins[0] != "http://localhost:3000" || cfg.CORSAllowedOrigins[1] != "https://tokengate.vercel.app" {
			t.Errorf("CORSAllowedOrigins = %v", cfg.CORSAllowedOrigins)
		}
		if !cfg.SandboxEnabled || cfg.SandboxRateLimitIPRPM != 15 || cfg.SandboxRateLimitGlobalRPM != 90 || cfg.SandboxMaxInjectedLatency != 1500*time.Millisecond {
			t.Errorf("unexpected sandbox config: %+v", cfg)
		}
	})

	t.Run("rejects invalid CORS origins and out-of-bounds sandbox latency", func(t *testing.T) {
		badCases := []struct {
			key string
			val string
		}{
			{"CORS_ALLOWED_ORIGINS", "ftp://example.com"},
			{"CORS_ALLOWED_ORIGINS", "https://example.com/path"},
			{"CORS_ALLOWED_ORIGINS", "http://localhost:3000,"},
			{"SANDBOX_MAX_INJECTED_LATENCY", "10s"},
			{"SANDBOX_RATE_LIMIT_IP_RPM", "0"},
			{"SANDBOX_RATE_LIMIT_GLOBAL_RPM", "-5"},
		}
		for _, tc := range badCases {
			env := sandboxBaseEnv()
			env[tc.key] = tc.val
			if _, err := LoadFrom(sandboxMapLookup(env)); err == nil {
				t.Errorf("expected error for %s=%q, got nil", tc.key, tc.val)
			}
		}
	})
}
