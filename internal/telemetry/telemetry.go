package telemetry

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	otelprometheus "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

const (
	defaultServiceName   = "imgsrv"
	defaultMetricsPath   = "/metrics"
	defaultHTTPRouteName = "imgsrv.http"
)

// Config configures OpenTelemetry providers and export listeners.
type Config struct {
	// ServiceName is the OpenTelemetry service.name resource attribute.
	ServiceName string

	// ServiceVersion is the OpenTelemetry service.version resource attribute.
	ServiceVersion string

	// MetricsPath is the HTTP path that exposes Prometheus-formatted metrics.
	MetricsPath string
}

// Telemetry holds the process-wide OpenTelemetry providers for injected use.
type Telemetry struct {
	// MeterProvider creates package-scoped meters for application metrics.
	MeterProvider metric.MeterProvider

	// TracerProvider creates package-scoped tracers for application traces.
	TracerProvider trace.TracerProvider

	// MetricsHandler serves Prometheus-formatted OpenTelemetry metrics.
	MetricsHandler http.Handler

	// MetricsPath is the HTTP path registered for MetricsHandler.
	MetricsPath string

	propagators   propagation.TextMapPropagator
	meterProvider *sdkmetric.MeterProvider
}

// New constructs OpenTelemetry providers and a Prometheus metrics handler.
func New(_ context.Context, config Config) (*Telemetry, error) {
	if config.ServiceName == "" {
		config.ServiceName = defaultServiceName
	}
	if config.MetricsPath == "" {
		config.MetricsPath = defaultMetricsPath
	}
	if !strings.HasPrefix(config.MetricsPath, "/") {
		return nil, fmt.Errorf("metrics path %q must start with /", config.MetricsPath)
	}

	registerer := prometheus.NewRegistry()
	exporter, err := otelprometheus.New(otelprometheus.WithRegisterer(registerer))
	if err != nil {
		return nil, fmt.Errorf("create prometheus exporter: %w", err)
	}

	meterProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(exporter),
		sdkmetric.WithResource(newResource(config)),
	)

	mux := http.NewServeMux()
	mux.Handle(config.MetricsPath, promhttp.HandlerFor(registerer, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
	}))

	return &Telemetry{
		MeterProvider:  meterProvider,
		TracerProvider: noop.NewTracerProvider(),
		MetricsHandler: mux,
		MetricsPath:    config.MetricsPath,
		propagators: propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		),
		meterProvider: meterProvider,
	}, nil
}

// Meter returns a package-scoped meter from the configured meter provider.
func (telemetry *Telemetry) Meter(name string, opts ...metric.MeterOption) metric.Meter {
	return telemetry.MeterProvider.Meter(name, opts...)
}

// Tracer returns a package-scoped tracer from the configured tracer provider.
func (telemetry *Telemetry) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	return telemetry.TracerProvider.Tracer(name, opts...)
}

// WrapHTTPHandler instruments an HTTP handler with OpenTelemetry middleware.
func (telemetry *Telemetry) WrapHTTPHandler(handler http.Handler) http.Handler {
	if telemetry == nil {
		return handler
	}

	return otelhttp.NewHandler(
		handler,
		defaultHTTPRouteName,
		otelhttp.WithMeterProvider(telemetry.MeterProvider),
		otelhttp.WithTracerProvider(telemetry.TracerProvider),
		otelhttp.WithPropagators(telemetry.propagators),
		otelhttp.WithSpanNameFormatter(formatSpanName),
	)
}

// Shutdown flushes and releases telemetry provider resources.
func (telemetry *Telemetry) Shutdown(ctx context.Context) error {
	if telemetry == nil || telemetry.meterProvider == nil {
		return nil
	}
	if err := telemetry.meterProvider.Shutdown(ctx); err != nil {
		return fmt.Errorf("shutdown meter provider: %w", err)
	}

	return nil
}

func newResource(config Config) *resource.Resource {
	attributes := []attribute.KeyValue{semconv.ServiceName(config.ServiceName)}
	if config.ServiceVersion != "" {
		attributes = append(attributes, semconv.ServiceVersion(config.ServiceVersion))
	}

	return resource.NewWithAttributes(semconv.SchemaURL, attributes...)
}

func formatSpanName(_ string, request *http.Request) string {
	if request.Pattern != "" {
		return request.Method + " " + request.Pattern
	}

	return request.Method + " " + request.URL.Path
}
