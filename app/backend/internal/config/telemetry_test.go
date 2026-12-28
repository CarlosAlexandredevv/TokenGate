package config

import (
	"strings"
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/telemetry"
)

func TestTEL11GatewayTelemetryConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		cfg, err := LoadFrom(mapLookup(baseEnv()))
		if err != nil {
			t.Fatalf("LoadFrom: %v", err)
		}
		if !cfg.TelemetryEnabled {
			t.Errorf("TelemetryEnabled = false, want true")
		}
		if cfg.TelemetryStreamKey != telemetry.DefaultStreamKey {
			t.Errorf("TelemetryStreamKey = %q, want %q", cfg.TelemetryStreamKey, telemetry.DefaultStreamKey)
		}
		if cfg.TelemetryStreamMaxLen != telemetry.DefaultStreamMaxLen {
			t.Errorf("TelemetryStreamMaxLen = %d, want %d", cfg.TelemetryStreamMaxLen, telemetry.DefaultStreamMaxLen)
		}
		if cfg.TelemetryBufferSize != telemetry.DefaultBufferSize {
			t.Errorf("TelemetryBufferSize = %d, want %d", cfg.TelemetryBufferSize, telemetry.DefaultBufferSize)
		}
		if cfg.TelemetryPublishTimeout != telemetry.DefaultPublishTimeout {
			t.Errorf("TelemetryPublishTimeout = %v, want %v", cfg.TelemetryPublishTimeout, telemetry.DefaultPublishTimeout)
		}
	})

	t.Run("custom values", func(t *testing.T) {
		env := baseEnv()
		env["TELEMETRY_ENABLED"] = "false"
		env["TELEMETRY_STREAM_KEY"] = "custom:stream"
		env["TELEMETRY_STREAM_MAX_LEN"] = "5000"
		env["TELEMETRY_BUFFER_SIZE"] = "256"
		env["TELEMETRY_PUBLISH_TIMEOUT"] = "750ms"

		cfg, err := LoadFrom(mapLookup(env))
		if err != nil {
			t.Fatalf("LoadFrom: %v", err)
		}
		if cfg.TelemetryEnabled || cfg.TelemetryStreamKey != "custom:stream" || cfg.TelemetryStreamMaxLen != 5000 || cfg.TelemetryBufferSize != 256 || cfg.TelemetryPublishTimeout != 750*time.Millisecond {
			t.Fatalf("unexpected telemetry config: %+v", cfg)
		}
	})

	t.Run("rejects invalid telemetry settings", func(t *testing.T) {
		for _, tc := range []struct {
			key string
			val string
		}{
			{"TELEMETRY_ENABLED", "notabool"},
			{"TELEMETRY_STREAM_MAX_LEN", "0"},
			{"TELEMETRY_BUFFER_SIZE", "-5"},
			{"TELEMETRY_PUBLISH_TIMEOUT", "0s"},
		} {
			env := baseEnv()
			env[tc.key] = tc.val
			if _, err := LoadFrom(mapLookup(env)); err == nil {
				t.Errorf("expected error for %s=%q", tc.key, tc.val)
			}
		}
	})
}

func TestTEL11LoadWorkerFrom(t *testing.T) {
	workerEnv := func() map[string]string {
		return map[string]string{
			"DATABASE_URL": "postgres://tokengate:secret@localhost:5432/tokengate",
			"REDIS_URL":    "redis://:redispass@localhost:6379/0",
		}
	}

	t.Run("defaults without requiring ADMIN_API_KEY", func(t *testing.T) {
		cfg, err := LoadWorkerFrom(mapLookup(workerEnv()))
		if err != nil {
			t.Fatalf("LoadWorkerFrom: %v", err)
		}
		if cfg.StreamKey != telemetry.DefaultStreamKey || cfg.DLQStreamKey != telemetry.DefaultDLQStreamKey || cfg.GroupName != telemetry.DefaultConsumerGroup {
			t.Fatalf("unexpected stream defaults: %+v", cfg)
		}
		if cfg.BatchSize != telemetry.DefaultBatchSize || cfg.FlushInterval != telemetry.DefaultFlushInterval || cfg.MaxRetries != telemetry.DefaultMaxRetries {
			t.Fatalf("unexpected worker defaults: %+v", cfg)
		}
	})

	t.Run("invalid URLs never leak credentials", func(t *testing.T) {
		secret := "TOP_SECRET_CRED_999"
		env := workerEnv()
		env["DATABASE_URL"] = "mysql://user:" + secret + "@db:3306/app"
		_, err := LoadWorkerFrom(mapLookup(env))
		if err == nil {
			t.Fatal("expected error for invalid DATABASE_URL")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked secret: %q", err.Error())
		}
	})
}
