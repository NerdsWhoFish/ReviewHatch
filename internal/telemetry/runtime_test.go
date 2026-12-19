package telemetry

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	logspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	metricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	tracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

func TestRuntimeExportsCorrelatedSignals(t *testing.T) {
	var mu sync.Mutex
	payloads := map[string][]byte{}
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Content-Type"); got != "application/x-protobuf" {
			t.Errorf("content type for %s = %q", r.URL.Path, got)
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read export: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		payloads[r.URL.Path] = body
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(collector.Close)

	runtime, err := New(t.Context(), slog.New(slog.DiscardHandler), collector.URL+"/receive")
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/health?test=private-query", nil)
	request.Header.Set("Authorization", "Bearer private-header")
	recorder := httptest.NewRecorder()
	runtime.Handler(healthMux()).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("health status = %d", recorder.Code)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := runtime.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	traces := &tracepb.ExportTraceServiceRequest{}
	logs := &logspb.ExportLogsServiceRequest{}
	metrics := &metricspb.ExportMetricsServiceRequest{}
	for signal, message := range map[string]proto.Message{"traces": traces, "logs": logs, "metrics": metrics} {
		body := payloads["/receive/v1/"+signal]
		if len(body) == 0 {
			t.Fatalf("no %s payload", signal)
		}
		if bytes.Contains(body, []byte("private-")) {
			t.Fatalf("request data leaked into %s", signal)
		}
		if err := proto.Unmarshal(body, message); err != nil {
			t.Fatalf("decode %s payload: %v", signal, err)
		}
	}

	var traceID, spanID []byte
	for _, group := range traces.GetResourceSpans() {
		for _, scope := range group.GetScopeSpans() {
			for _, span := range scope.GetSpans() {
				if span.GetName() == "GET /api/health" {
					traceID, spanID = span.GetTraceId(), span.GetSpanId()
				}
			}
		}
	}
	if len(traceID) == 0 || len(spanID) == 0 {
		t.Fatal("health request trace missing")
	}

	var logMatches bool
	for _, group := range logs.GetResourceLogs() {
		for _, scope := range group.GetScopeLogs() {
			for _, entry := range scope.GetLogRecords() {
				if entry.GetBody().GetStringValue() == "HTTP request" &&
					bytes.Equal(entry.GetTraceId(), traceID) && bytes.Equal(entry.GetSpanId(), spanID) {
					logMatches = true
				}
			}
		}
	}
	if !logMatches {
		t.Fatal("exported request log did not match the span")
	}

	var requestCount uint64
	for _, group := range metrics.GetResourceMetrics() {
		for _, scope := range group.GetScopeMetrics() {
			for _, metric := range scope.GetMetrics() {
				if metric.GetName() == "http.server.request.duration" {
					for _, point := range metric.GetHistogram().GetDataPoints() {
						requestCount += point.GetCount()
					}
				}
			}
		}
	}
	if requestCount != 1 {
		t.Fatalf("health request duration samples = %d, want 1", requestCount)
	}
}

func TestRuntimeWithoutExportStillLogs(t *testing.T) {
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("export attempted with ReviewRabbit export disabled")
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(collector.Close)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)

	var output bytes.Buffer
	runtime, err := New(t.Context(), slog.New(slog.NewJSONHandler(&output, nil)), "")
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	runtime.Handler(healthMux()).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/health", nil))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := runtime.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusOK || !bytes.Contains(output.Bytes(), []byte("\"trace_id\"")) {
		t.Fatalf("local request was not served and traced: status=%d log=%s", recorder.Code, &output)
	}
}

func TestCollectorFailureDoesNotBlockApplicationRequests(t *testing.T) {
	calls := make(chan string, 10)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case calls <- r.URL.Path:
		default:
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer collector.Close()
	runtime, err := New(t.Context(), slog.New(slog.DiscardHandler), collector.URL)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	runtime.Handler(healthMux()).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("health status = %d", response.Code)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_ = runtime.Shutdown(ctx)
	if len(calls) == 0 {
		t.Fatal("the unavailable collector was not exercised")
	}
}

func healthMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return mux
}
