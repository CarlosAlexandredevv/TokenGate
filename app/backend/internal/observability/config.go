package observability

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	ExporterNone   = "none"
	ExporterOTLP   = "otlp"
	ExporterStdout = "stdout"

	ProtocolHTTP = "http/protobuf"
	ProtocolGRPC = "grpc"

	DefaultGatewayServiceName = "tokengate-gateway"
	DefaultWorkerServiceName  = "tokengate-worker"
	DefaultServiceVersion     = "dev"
	DefaultOTLPHTTPEndpoint   = "http://localhost:4318"
	DefaultOTLPGRPCEndpoint   = "localhost:4317"
	DefaultTracesSampleRatio  = 1.0
	DefaultMetricExportPeriod = 30 * time.Second
)

// Config controls OpenTelemetry tracing and metrics setup.
// When Enabled is false, Setup returns a zero-overhead noop Provider
// that makes no external network calls and starts no background goroutines.
type Config struct {
	Enabled            bool
	ServiceName        string
	ServiceVersion     string
	TracesExporter     string
	MetricsExporter    string
	OTLPProtocol       string
	OTLPEndpoint       string
	OTLPInsecure       bool
	TracesSampleRatio  float64
	MetricExportPeriod time.Duration
}

// DefaultConfig returns a disabled (noop) observability configuration for serviceName.
func DefaultConfig(serviceName string) Config {
	if strings.TrimSpace(serviceName) == "" {
		serviceName = DefaultGatewayServiceName
	}
	return Config{
		Enabled:            false,
		ServiceName:        serviceName,
		ServiceVersion:     DefaultServiceVersion,
		TracesExporter:     ExporterNone,
		MetricsExporter:    ExporterNone,
		OTLPProtocol:       ProtocolHTTP,
		OTLPEndpoint:       DefaultOTLPHTTPEndpoint,
		OTLPInsecure:       true,
		TracesSampleRatio:  DefaultTracesSampleRatio,
		MetricExportPeriod: DefaultMetricExportPeriod,
	}
}

// NormalizeAndValidate applies defaults and validates all fields.
func (c Config) NormalizeAndValidate() (Config, error) {
	c.ServiceName = strings.TrimSpace(c.ServiceName)
	if c.ServiceName == "" {
		c.ServiceName = DefaultGatewayServiceName
	}
	c.ServiceVersion = strings.TrimSpace(c.ServiceVersion)
	if c.ServiceVersion == "" {
		c.ServiceVersion = DefaultServiceVersion
	}

	c.TracesExporter = strings.ToLower(strings.TrimSpace(c.TracesExporter))
	c.MetricsExporter = strings.ToLower(strings.TrimSpace(c.MetricsExporter))
	c.OTLPProtocol = strings.ToLower(strings.TrimSpace(c.OTLPProtocol))
	c.OTLPEndpoint = strings.TrimSpace(c.OTLPEndpoint)

	if !c.Enabled {
		c.TracesExporter = ExporterNone
		c.MetricsExporter = ExporterNone
		if c.OTLPProtocol == "" {
			c.OTLPProtocol = ProtocolHTTP
		}
		if c.TracesSampleRatio == 0 {
			c.TracesSampleRatio = DefaultTracesSampleRatio
		}
		if c.MetricExportPeriod <= 0 {
			c.MetricExportPeriod = DefaultMetricExportPeriod
		}
		return c, nil
	}

	if c.TracesExporter == "" {
		c.TracesExporter = ExporterOTLP
	}
	if c.MetricsExporter == "" {
		c.MetricsExporter = ExporterOTLP
	}
	if err := validateExporter("OTEL_TRACES_EXPORTER", c.TracesExporter); err != nil {
		return Config{}, err
	}
	if err := validateExporter("OTEL_METRICS_EXPORTER", c.MetricsExporter); err != nil {
		return Config{}, err
	}

	if c.OTLPProtocol == "" {
		c.OTLPProtocol = ProtocolHTTP
	}
	if c.OTLPProtocol != ProtocolHTTP && c.OTLPProtocol != ProtocolGRPC {
		return Config{}, fmt.Errorf("invalid OTEL_EXPORTER_OTLP_PROTOCOL %q: must be %q or %q", c.OTLPProtocol, ProtocolHTTP, ProtocolGRPC)
	}

	if c.OTLPEndpoint == "" {
		if c.OTLPProtocol == ProtocolGRPC {
			c.OTLPEndpoint = DefaultOTLPGRPCEndpoint
		} else {
			c.OTLPEndpoint = DefaultOTLPHTTPEndpoint
		}
	}
	if c.TracesExporter == ExporterOTLP || c.MetricsExporter == ExporterOTLP {
		if err := validateOTLPEndpoint(c.OTLPEndpoint, c.OTLPProtocol); err != nil {
			return Config{}, err
		}
	}

	if c.TracesSampleRatio < 0 || c.TracesSampleRatio > 1 {
		return Config{}, fmt.Errorf("invalid OTEL_TRACES_SAMPLER_ARG %v: must be between 0.0 and 1.0", c.TracesSampleRatio)
	}
	if c.MetricExportPeriod <= 0 {
		c.MetricExportPeriod = DefaultMetricExportPeriod
	}

	return c, nil
}

func validateExporter(name, val string) error {
	switch val {
	case ExporterNone, ExporterOTLP, ExporterStdout:
		return nil
	default:
		return fmt.Errorf("invalid %s %q: must be one of %s, %s, %s", name, val, ExporterNone, ExporterOTLP, ExporterStdout)
	}
}

func validateOTLPEndpoint(endpoint, protocol string) error {
	if strings.TrimSpace(endpoint) == "" {
		return errors.New("OTEL_EXPORTER_OTLP_ENDPOINT must not be empty when OTLP exporter is enabled")
	}
	if strings.Contains(endpoint, "://") {
		u, err := url.Parse(endpoint)
		if err != nil || u.Host == "" {
			return fmt.Errorf("invalid OTEL_EXPORTER_OTLP_ENDPOINT %q", endpoint)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("invalid OTEL_EXPORTER_OTLP_ENDPOINT %q: scheme must be http or https", endpoint)
		}
		return nil
	}
	if protocol == ProtocolGRPC {
		// host:port form is valid for gRPC endpoints.
		if !strings.Contains(endpoint, ":") {
			return fmt.Errorf("invalid OTEL_EXPORTER_OTLP_ENDPOINT %q: expected host:port or http(s)://host:port", endpoint)
		}
		return nil
	}
	return fmt.Errorf("invalid OTEL_EXPORTER_OTLP_ENDPOINT %q: expected http:// or https:// URL for %s", endpoint, protocol)
}
