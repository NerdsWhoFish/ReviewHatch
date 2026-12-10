package telemetry

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func observeHTTP(next http.Handler, logger *slog.Logger, tracer trace.Tracer, duration metric.Float64Histogram) http.Handler {
	propagator := propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		method := metricMethod(r.Method)
		parent := propagator.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := tracer.Start(parent, method, trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()

		request := r.WithContext(ctx)
		response := &responseStatus{ResponseWriter: w}
		next.ServeHTTP(response, request)

		status := response.code
		if status == 0 {
			status = http.StatusOK
		}
		route := request.Pattern
		if _, pattern, ok := strings.Cut(route, " "); ok {
			route = pattern
		}
		if route == "" {
			route = "unmatched"
		}
		route = strings.TrimSuffix(route, "{$}")
		elapsed := time.Since(started)
		attrs := []attribute.KeyValue{
			attribute.String("http.route", route),
			attribute.String("http.request.method", method),
			attribute.Int("http.response.status_code", status),
		}
		span.SetName(method + " " + route)
		span.SetAttributes(attrs...)
		level := slog.LevelInfo
		if status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, "")
			level = slog.LevelError
		}
		duration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(attrs...))
		logger.LogAttrs(ctx, level, "HTTP request",
			slog.String("http.route", route),
			slog.String("http.request.method", method),
			slog.Int("http.response.status_code", status),
			slog.Float64("duration_ms", elapsed.Seconds()*1000),
			slog.String("trace_id", span.SpanContext().TraceID().String()),
			slog.String("span_id", span.SpanContext().SpanID().String()),
		)
	})
}

func metricMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return method
	default:
		return "_OTHER"
	}
}

type responseStatus struct {
	http.ResponseWriter
	code int
}

func (w *responseStatus) WriteHeader(code int) {
	if w.code == 0 && code >= 200 {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseStatus) Write(body []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

func (w *responseStatus) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
