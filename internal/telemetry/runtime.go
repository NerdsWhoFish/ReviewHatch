package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const (
	serviceName   = "reviewhatch"
	exportTimeout = 2 * time.Second
)

type Runtime struct {
	logger   *slog.Logger
	traces   *sdktrace.TracerProvider
	metrics  *sdkmetric.MeterProvider
	logs     *sdklog.LoggerProvider
	duration metric.Float64Histogram
}

func New(ctx context.Context, logger *slog.Logger, endpoint string) (*Runtime, error) {
	res := resource.NewSchemaless(attribute.String("service.name", serviceName))
	traceOptions := []sdktrace.TracerProviderOption{sdktrace.WithResource(res)}
	metricOptions := []sdkmetric.Option{sdkmetric.WithResource(res)}
	runtime := &Runtime{logger: logger}

	if endpoint != "" {
		base, err := url.Parse(endpoint)
		if err != nil || base.Hostname() == "" || (base.Scheme != "http" && base.Scheme != "https") ||
			base.User != nil || base.ForceQuery || base.RawQuery != "" || base.Fragment != "" {
			return nil, errors.New("REVIEWHATCH_OTLP_ENDPOINT must be an HTTP or HTTPS URL without user information, query, or fragment")
		}
		traces, logs, metrics, err := newExporters(ctx, base)
		if err != nil {
			return nil, err
		}
		traceOptions = append(traceOptions, sdktrace.WithBatcher(traces, sdktrace.WithExportTimeout(exportTimeout)))
		metricOptions = append(metricOptions, sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metrics, sdkmetric.WithTimeout(exportTimeout))))
		runtime.logs = sdklog.NewLoggerProvider(
			sdklog.WithResource(res),
			sdklog.WithProcessor(sdklog.NewBatchProcessor(logs, sdklog.WithExportTimeout(exportTimeout))),
		)
		runtime.logger = slog.New(slog.NewMultiHandler(logger.Handler(), otelslog.NewHandler(serviceName, otelslog.WithLoggerProvider(runtime.logs))))
	}

	runtime.traces = sdktrace.NewTracerProvider(traceOptions...)
	runtime.metrics = sdkmetric.NewMeterProvider(metricOptions...)
	duration, err := runtime.metrics.Meter(serviceName).Float64Histogram("http.server.request.duration", metric.WithUnit("s"))
	if err != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), exportTimeout)
		defer cancel()
		_ = runtime.Shutdown(shutdownCtx)
		return nil, errors.New("could not initialize HTTP request metrics")
	}
	runtime.duration = duration
	return runtime, nil
}

func newExporters(ctx context.Context, base *url.URL) (sdktrace.SpanExporter, sdklog.Exporter, sdkmetric.Exporter, error) {
	traces, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(base.JoinPath("v1", "traces").String()), otlptracehttp.WithTimeout(exportTimeout))
	if err != nil {
		return nil, nil, nil, errors.New("could not initialize OTLP trace export")
	}
	logs, err := otlploghttp.New(ctx, otlploghttp.WithEndpointURL(base.JoinPath("v1", "logs").String()), otlploghttp.WithTimeout(exportTimeout))
	if err != nil {
		_ = traces.Shutdown(ctx)
		return nil, nil, nil, errors.New("could not initialize OTLP log export")
	}
	metrics, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(base.JoinPath("v1", "metrics").String()), otlpmetrichttp.WithTimeout(exportTimeout))
	if err != nil {
		_ = traces.Shutdown(ctx)
		_ = logs.Shutdown(ctx)
		return nil, nil, nil, errors.New("could not initialize OTLP metric export")
	}
	return traces, logs, metrics, nil
}

func (r *Runtime) Handler(next http.Handler) http.Handler {
	return observeHTTP(next, r.logger, r.traces.Tracer(serviceName), r.duration)
}

func (r *Runtime) Tracer() trace.Tracer {
	return r.traces.Tracer(serviceName)
}

func (r *Runtime) Logger() *slog.Logger {
	return r.logger
}

func (r *Runtime) Shutdown(ctx context.Context) error {
	err := errors.Join(r.traces.Shutdown(ctx), r.metrics.Shutdown(ctx))
	if r.logs != nil {
		err = errors.Join(err, r.logs.Shutdown(ctx))
	}
	return err
}
