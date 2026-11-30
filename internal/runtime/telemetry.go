package runtime

import (
	"context"
	"errors"
	"net/url"
	"os"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/fx"
)

type telemetry struct {
	tracer   trace.Tracer
	duration metric.Float64Histogram
	checks   metric.Int64Counter
}

func newTelemetry(m mode, lc fx.Lifecycle) (*telemetry, error) {
	r := resource.NewSchemaless(attribute.String("service.name", "tsuzuri-"+string(m)))
	traces := []sdktrace.TracerProviderOption{sdktrace.WithResource(r)}
	metrics := []sdkmetric.Option{sdkmetric.WithResource(r)}
	if endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("invalid OTEL_EXPORTER_OTLP_ENDPOINT")
		}
		ctx := context.Background()
		tx, err := otlptracehttp.New(ctx, otlptracehttp.WithTimeout(2*time.Second))
		if err != nil {
			return nil, errors.New("cannot configure trace exporter")
		}
		mx, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithTimeout(2*time.Second))
		if err != nil {
			_ = tx.Shutdown(ctx)
			return nil, errors.New("cannot configure metric exporter")
		}
		traces = append(traces, sdktrace.WithBatcher(tx, sdktrace.WithMaxQueueSize(1024), sdktrace.WithExportTimeout(2*time.Second)))
		metrics = append(metrics, sdkmetric.WithReader(sdkmetric.NewPeriodicReader(mx, sdkmetric.WithInterval(15*time.Second), sdkmetric.WithTimeout(2*time.Second))))
	}
	tp := sdktrace.NewTracerProvider(traces...)
	mp := sdkmetric.NewMeterProvider(metrics...)
	lc.Append(fx.StopHook(func(ctx context.Context) error { return errors.Join(tp.Shutdown(ctx), mp.Shutdown(ctx)) }))
	meter := mp.Meter("tsuzuri")
	duration, err := meter.Float64Histogram("http.server.request.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	checks, err := meter.Int64Counter("tsuzuri.worker.dependency_checks")
	if err != nil {
		return nil, err
	}
	return &telemetry{tp.Tracer("tsuzuri"), duration, checks}, nil
}
