package observability

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutmetric"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	"go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
)

const instrumentationScope = "github.com/CarlosAlexandredevv/TokenGate"

// Provider holds configured OpenTelemetry tracer/meter providers, W3C propagator,
// and pre-initialized TokenGate metric instruments.
type Provider struct {
	enabled        bool
	tracerProvider trace.TracerProvider
	meterProvider  metric.MeterProvider
	propagator     propagation.TextMapPropagator
	tracer         trace.Tracer
	meter          metric.Meter
	instruments    *Instruments
	shutdownFns    []func(context.Context) error
}

// DefaultPropagator returns the standard W3C TraceContext + Baggage propagator.
func DefaultPropagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)
}

// Noop returns a zero-overhead Provider backed by OTel noop providers.
// It makes no external network calls and starts no background goroutines.
func Noop() *Provider {
	tp := nooptrace.NewTracerProvider()
	mp := noopmetric.NewMeterProvider()
	meter := mp.Meter(instrumentationScope)
	inst, _ := newInstruments(meter)
	return &Provider{
		enabled:        false,
		tracerProvider: tp,
		meterProvider:  mp,
		propagator:     DefaultPropagator(),
		tracer:         tp.Tracer(instrumentationScope),
		meter:          meter,
		instruments:    inst,
	}
}

// NewForTesting builds a Provider backed by caller-supplied TracerProvider and MeterProvider
// (such as tracetest.NewInMemoryExporter + sdkmetric.NewManualReader) without mutating global OTel state.
func NewForTesting(tp trace.TracerProvider, mp metric.MeterProvider) (*Provider, error) {
	if tp == nil {
		tp = nooptrace.NewTracerProvider()
	}
	if mp == nil {
		mp = noopmetric.NewMeterProvider()
	}
	meter := mp.Meter(instrumentationScope)
	inst, err := newInstruments(meter)
	if err != nil {
		return nil, err
	}
	return &Provider{
		enabled:        true,
		tracerProvider: tp,
		meterProvider:  mp,
		propagator:     DefaultPropagator(),
		tracer:         tp.Tracer(instrumentationScope),
		meter:          meter,
		instruments:    inst,
	}, nil
}

// Setup initializes OpenTelemetry according to cfg and installs global providers and propagators.
// When cfg.Enabled is false, noop providers are installed with zero background overhead.
func Setup(ctx context.Context, cfg Config) (*Provider, error) {
	norm, err := cfg.NormalizeAndValidate()
	if err != nil {
		return nil, err
	}

	prop := DefaultPropagator()
	otel.SetTextMapPropagator(prop)

	if !norm.Enabled || (norm.TracesExporter == ExporterNone && norm.MetricsExporter == ExporterNone) {
		p := Noop()
		otel.SetTracerProvider(p.tracerProvider)
		otel.SetMeterProvider(p.meterProvider)
		return p, nil
	}

	res, err := resource.Merge(
		resource.Default(),
		resource.NewSchemaless(
			attribute.String("service.name", norm.ServiceName),
			attribute.String("service.version", norm.ServiceVersion),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("create otel resource: %w", err)
	}

	var (
		tp          trace.TracerProvider = nooptrace.NewTracerProvider()
		mp          metric.MeterProvider = noopmetric.NewMeterProvider()
		shutdownFns []func(context.Context) error
	)

	if norm.TracesExporter != ExporterNone {
		spanExp, err := buildSpanExporter(ctx, norm)
		if err != nil {
			return nil, fmt.Errorf("create otel trace exporter: %w", err)
		}
		sampler := sdktrace.ParentBased(sdktrace.TraceIDRatioBased(norm.TracesSampleRatio))
		sdkTP := sdktrace.NewTracerProvider(
			sdktrace.WithBatcher(spanExp),
			sdktrace.WithResource(res),
			sdktrace.WithSampler(sampler),
		)
		tp = sdkTP
		shutdownFns = append(shutdownFns, sdkTP.Shutdown)
	}

	if norm.MetricsExporter != ExporterNone {
		metricExp, err := buildMetricExporter(ctx, norm)
		if err != nil {
			// Clean up any already-created trace provider before returning.
			for _, fn := range shutdownFns {
				_ = fn(ctx)
			}
			return nil, fmt.Errorf("create otel metric exporter: %w", err)
		}
		reader := sdkmetric.NewPeriodicReader(
			metricExp,
			sdkmetric.WithInterval(norm.MetricExportPeriod),
		)
		sdkMP := sdkmetric.NewMeterProvider(
			sdkmetric.WithReader(reader),
			sdkmetric.WithResource(res),
		)
		mp = sdkMP
		shutdownFns = append(shutdownFns, sdkMP.Shutdown)
	}

	meter := mp.Meter(instrumentationScope)
	inst, err := newInstruments(meter)
	if err != nil {
		for _, fn := range shutdownFns {
			_ = fn(ctx)
		}
		return nil, fmt.Errorf("create otel instruments: %w", err)
	}

	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)

	return &Provider{
		enabled:        true,
		tracerProvider: tp,
		meterProvider:  mp,
		propagator:     prop,
		tracer:         tp.Tracer(instrumentationScope),
		meter:          meter,
		instruments:    inst,
		shutdownFns:    shutdownFns,
	}, nil
}

// Enabled reports whether real telemetry export is active (false in noop mode).
func (p *Provider) Enabled() bool {
	if p == nil {
		return false
	}
	return p.enabled
}

// Tracer returns the TokenGate instrumentation tracer (never nil).
func (p *Provider) Tracer() trace.Tracer {
	if p == nil || p.tracer == nil {
		return nooptrace.NewTracerProvider().Tracer(instrumentationScope)
	}
	return p.tracer
}

// Meter returns the TokenGate instrumentation meter (never nil).
func (p *Provider) Meter() metric.Meter {
	if p == nil || p.meter == nil {
		return noopmetric.NewMeterProvider().Meter(instrumentationScope)
	}
	return p.meter
}

// Propagator returns the W3C TraceContext + Baggage propagator (never nil).
func (p *Provider) Propagator() propagation.TextMapPropagator {
	if p == nil || p.propagator == nil {
		return DefaultPropagator()
	}
	return p.propagator
}

// Instruments returns the pre-initialized metric instruments (never nil).
func (p *Provider) Instruments() *Instruments {
	if p == nil || p.instruments == nil {
		return Noop().instruments
	}
	return p.instruments
}

// Shutdown flushes and shuts down all configured SDK providers cleanly.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p == nil || len(p.shutdownFns) == 0 {
		return nil
	}
	var errs []error
	for _, fn := range p.shutdownFns {
		if err := fn(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func buildSpanExporter(ctx context.Context, cfg Config) (sdktrace.SpanExporter, error) {
	switch cfg.TracesExporter {
	case ExporterStdout:
		return stdouttrace.New(stdouttrace.WithPrettyPrint())
	case ExporterOTLP:
		if cfg.OTLPProtocol == ProtocolGRPC {
			opts := []otlptracegrpc.Option{
				otlptracegrpc.WithEndpoint(stripScheme(cfg.OTLPEndpoint)),
			}
			if shouldUseInsecure(cfg.OTLPEndpoint, cfg.OTLPInsecure) {
				opts = append(opts, otlptracegrpc.WithInsecure())
			}
			return otlptracegrpc.New(ctx, opts...)
		}
		opts := []otlptracehttp.Option{
			otlptracehttp.WithEndpointURL(cfg.OTLPEndpoint),
		}
		return otlptracehttp.New(ctx, opts...)
	default:
		return nil, fmt.Errorf("unsupported trace exporter %q", cfg.TracesExporter)
	}
}

func buildMetricExporter(ctx context.Context, cfg Config) (sdkmetric.Exporter, error) {
	switch cfg.MetricsExporter {
	case ExporterStdout:
		return stdoutmetric.New()
	case ExporterOTLP:
		if cfg.OTLPProtocol == ProtocolGRPC {
			opts := []otlpmetricgrpc.Option{
				otlpmetricgrpc.WithEndpoint(stripScheme(cfg.OTLPEndpoint)),
			}
			if shouldUseInsecure(cfg.OTLPEndpoint, cfg.OTLPInsecure) {
				opts = append(opts, otlpmetricgrpc.WithInsecure())
			}
			return otlpmetricgrpc.New(ctx, opts...)
		}
		opts := []otlpmetrichttp.Option{
			otlpmetrichttp.WithEndpointURL(cfg.OTLPEndpoint),
		}
		return otlpmetrichttp.New(ctx, opts...)
	default:
		return nil, fmt.Errorf("unsupported metric exporter %q", cfg.MetricsExporter)
	}
}

func stripScheme(endpoint string) string {
	if strings.Contains(endpoint, "://") {
		if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
			return u.Host
		}
	}
	return endpoint
}

func shouldUseInsecure(endpoint string, fallbackInsecure bool) bool {
	if strings.HasPrefix(strings.ToLower(endpoint), "https://") {
		return false
	}
	if strings.HasPrefix(strings.ToLower(endpoint), "http://") {
		return true
	}
	return fallbackInsecure
}
