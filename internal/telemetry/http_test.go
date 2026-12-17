package telemetry

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/metric/noop"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestObserveHTTPLinksUntrustedTraceAndLogsOnlyRoute(t *testing.T) {
	const remoteTraceID = "a87fda749574de8f4dce1b0149bf931c"
	const parentID = "6bfda08cc22b9953"
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() { _ = provider.Shutdown(t.Context()) })
	duration, err := noop.NewMeterProvider().Meter("test").Float64Histogram("test.duration")
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		if members := baggage.FromContext(r.Context()).Members(); len(members) != 0 {
			t.Errorf("untrusted baggage reached the handler: %v", members)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	handler := observeHTTP(mux, logger, provider.Tracer("test"), duration)
	request := httptest.NewRequest(http.MethodPost, "/api/items/private-path?x=private-query", strings.NewReader("private-body"))
	request.Header.Set("traceparent", "00-"+remoteTraceID+"-"+parentID+"-01")
	request.Header.Set("baggage", "test=private-baggage")
	request.Header.Set("Authorization", "Bearer private-header")
	handler.ServeHTTP(httptest.NewRecorder(), request)

	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("got %d request spans, want 1", len(spans))
	}
	span := spans[0]
	if span.SpanContext.TraceID().String() == remoteTraceID || span.Parent.IsValid() {
		t.Fatalf("span continued an untrusted trace: %v", span)
	}
	if len(span.Links) != 1 || span.Links[0].SpanContext.TraceID().String() != remoteTraceID || span.Links[0].SpanContext.SpanID().String() != parentID {
		t.Fatalf("span did not link the caller's trace: %v", span.Links)
	}
	traceID := span.SpanContext.TraceID().String()
	if span.Name != "POST /api/items/{id}" || !hasAttribute(span.Attributes, attribute.String("http.route", "/api/items/{id}")) {
		t.Fatalf("unexpected span name or route: %s %v", span.Name, span.Attributes)
	}

	var entry map[string]any
	if err := json.Unmarshal(output.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if entry["trace_id"] != traceID || entry["span_id"] != span.SpanContext.SpanID().String() || entry["http.route"] != "/api/items/{id}" {
		t.Fatalf("log did not match the span: %v", entry)
	}
	if strings.Contains(output.String(), "private-") {
		t.Fatal("request data leaked into structured logs")
	}
	for _, attr := range span.Attributes {
		if strings.Contains(attr.Value.String(), "private-") {
			t.Fatal("request data leaked into a span attribute")
		}
	}
}

func hasAttribute(attrs []attribute.KeyValue, want attribute.KeyValue) bool {
	for _, attr := range attrs {
		if attr == want {
			return true
		}
	}
	return false
}
