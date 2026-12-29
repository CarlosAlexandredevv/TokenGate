package config

import (
	"testing"
	"time"

	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
)

func TestOTEL02GatewayAndWorkerEnvConfig(t *testing.T) {
	baseGatewayEnv := map[string]string{
		"DATABASE_URL":  "postgres://tokengate:tokengate@localhost:5432/tokengate?sslmode=disable",
		"REDIS_URL":     "redis://localhost:6379/0",
		"ADMIN_API_KEY": "admin-secret",
	}
	baseWorkerEnv := map[string]string{
		"DATABASE_URL": "postgres://tokengate:tokengate@localhost:5432/tokengate?sslmode=disable",
		"REDIS_URL":    "redis://localhost:6379/0",
	}

	lookupMap := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := m[k]
			return v, ok
		}
	}

	t.Run("defaults are disabled/noop with distinct service names", func(t *testing.T) {
		gwCfg, err := LoadFrom(lookupMap(baseGatewayEnv))
		if err != nil {
			t.Fatalf("LoadFrom failed: %v", err)
		}
		if gwCfg.OTel.Enabled || gwCfg.OTel.ServiceName != observability.DefaultGatewayServiceName {
			t.Fatalf("unexpected gateway default OTel config: %+v", gwCfg.OTel)
		}

		wCfg, err := LoadWorkerFrom(lookupMap(baseWorkerEnv))
		if err != nil {
			t.Fatalf("LoadWorkerFrom failed: %v", err)
		}
		if wCfg.OTel.Enabled || wCfg.OTel.ServiceName != observability.DefaultWorkerServiceName {
			t.Fatalf("unexpected worker default OTel config: %+v", wCfg.OTel)
		}
	})

	t.Run("parses custom OTLP gRPC and stdout env vars", func(t *testing.T) {
		env := map[string]string{
			"DATABASE_URL":                baseGatewayEnv["DATABASE_URL"],
			"REDIS_URL":                   baseGatewayEnv["REDIS_URL"],
			"ADMIN_API_KEY":               baseGatewayEnv["ADMIN_API_KEY"],
			"OTEL_ENABLED":                "true",
			"OTEL_SERVICE_NAME":           "tokengate-prod",
			"OTEL_SERVICE_VERSION":        "1.2.3",
			"OTEL_TRACES_EXPORTER":        "otlp",
			"OTEL_METRICS_EXPORTER":       "stdout",
			"OTEL_EXPORTER_OTLP_PROTOCOL": "grpc",
			"OTEL_EXPORTER_OTLP_ENDPOINT": "otel-collector:4317",
			"OTEL_EXPORTER_OTLP_INSECURE": "true",
			"OTEL_TRACES_SAMPLER_ARG":     "0.5",
			"OTEL_METRIC_EXPORT_INTERVAL": "15s",
		}
		cfg, err := LoadFrom(lookupMap(env))
		if err != nil {
			t.Fatalf("LoadFrom failed: %v", err)
		}
		if !cfg.OTel.Enabled || cfg.OTel.ServiceName != "tokengate-prod" || cfg.OTel.ServiceVersion != "1.2.3" {
			t.Fatalf("unexpected OTel config: %+v", cfg.OTel)
		}
		if cfg.OTel.TracesExporter != observability.ExporterOTLP || cfg.OTel.MetricsExporter != observability.ExporterStdout {
			t.Fatalf("unexpected exporters: %+v", cfg.OTel)
		}
		if cfg.OTel.OTLPProtocol != observability.ProtocolGRPC || cfg.OTel.OTLPEndpoint != "otel-collector:4317" {
			t.Fatalf("unexpected OTLP settings: %+v", cfg.OTel)
		}
		if cfg.OTel.TracesSampleRatio != 0.5 || cfg.OTel.MetricExportPeriod != 15*time.Second {
			t.Fatalf("unexpected sampler/interval: %+v", cfg.OTel)
		}
	})

	t.Run("rejects invalid OTel env vars", func(t *testing.T) {
		badCases := []map[string]string{
			{"OTEL_ENABLED": "not-a-bool"},
			{"OTEL_ENABLED": "true", "OTEL_TRACES_EXPORTER": "zipkin"},
			{"OTEL_ENABLED": "true", "OTEL_METRICS_EXPORTER": "bad"},
			{"OTEL_ENABLED": "true", "OTEL_EXPORTER_OTLP_PROTOCOL": "udp"},
			{"OTEL_ENABLED": "true", "OTEL_TRACES_SAMPLER_ARG": "2.0"},
			{"OTEL_ENABLED": "true", "OTEL_METRIC_EXPORT_INTERVAL": "-5s"},
		}
		for i, overrides := range badCases {
			env := map[string]string{
				"DATABASE_URL":  baseGatewayEnv["DATABASE_URL"],
				"REDIS_URL":     baseGatewayEnv["REDIS_URL"],
				"ADMIN_API_KEY": baseGatewayEnv["ADMIN_API_KEY"],
			}
			for k, v := range overrides {
				env[k] = v
			}
			if _, err := LoadFrom(lookupMap(env)); err == nil {
				t.Errorf("case %d (%v): expected error, got nil", i, overrides)
			}
		}
	})
}
