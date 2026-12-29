package config

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/CarlosAlexandredevv/TokenGate/internal/observability"
)

func parseOTelConfig(lookup func(string) (string, bool), defaultServiceName string) (observability.Config, error) {
	enabled, err := parseBool(lookup, "OTEL_ENABLED", false)
	if err != nil {
		return observability.Config{}, err
	}

	serviceName := parseStringOrDefault(lookup, "OTEL_SERVICE_NAME", defaultServiceName)
	serviceVersion := parseStringOrDefault(lookup, "OTEL_SERVICE_VERSION", observability.DefaultServiceVersion)
	tracesExporter := parseStringOrDefault(lookup, "OTEL_TRACES_EXPORTER", "")
	metricsExporter := parseStringOrDefault(lookup, "OTEL_METRICS_EXPORTER", "")
	protocol := parseStringOrDefault(lookup, "OTEL_EXPORTER_OTLP_PROTOCOL", observability.ProtocolHTTP)
	endpoint := parseStringOrDefault(lookup, "OTEL_EXPORTER_OTLP_ENDPOINT", "")

	insecure, err := parseBool(lookup, "OTEL_EXPORTER_OTLP_INSECURE", true)
	if err != nil {
		return observability.Config{}, err
	}

	sampleRatio, err := parseFloat64(lookup, "OTEL_TRACES_SAMPLER_ARG", observability.DefaultTracesSampleRatio)
	if err != nil {
		return observability.Config{}, err
	}

	exportInterval, err := parseDuration(lookup, "OTEL_METRIC_EXPORT_INTERVAL", observability.DefaultMetricExportPeriod, false)
	if err != nil {
		return observability.Config{}, err
	}

	cfg := observability.Config{
		Enabled:            enabled,
		ServiceName:        serviceName,
		ServiceVersion:     serviceVersion,
		TracesExporter:     tracesExporter,
		MetricsExporter:    metricsExporter,
		OTLPProtocol:       protocol,
		OTLPEndpoint:       endpoint,
		OTLPInsecure:       insecure,
		TracesSampleRatio:  sampleRatio,
		MetricExportPeriod: exportInterval,
	}
	return cfg.NormalizeAndValidate()
}

func parseFloat64(lookup func(string) (string, bool), key string, fallback float64) (float64, error) {
	raw, ok := lookup(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	val, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: must be a floating-point number", key, raw)
	}
	return val, nil
}
