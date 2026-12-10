package review

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewHatch/internal/telemetry"
	tracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

func TestReviewWorkflowExportsSanitizedTrace(t *testing.T) {
	var mu sync.Mutex
	var batches [][]byte
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if bytes.Contains(body, []byte("private-fixture")) {
			t.Error("private fixture data reached OTLP")
		}
		if r.URL.Path == "/v1/traces" {
			mu.Lock()
			batches = append(batches, body)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	diag, err := telemetry.New(t.Context(), slog.New(slog.DiscardHandler), collector.URL)
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		DefaultMode: NonBlocking, AuthorizeRoot: filepath.Abs, Tracer: diag.Tracer(), Logger: diag.Logger(),
		Check: func(context.Context, Session, Review) ([]Finding, error) {
			return []Finding{{Linter: "fixture", Blocking: true, Message: "private-fixture"}}, nil
		},
		Render: func(Session, Review, Delivery) (string, error) { return "private-fixture", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	newTestAgent(t, s, "a")
	request := httptest.NewRequest(http.MethodPost, "/agent/v1/reviews?private-fixture", strings.NewReader(
		`{"requestId":"r","title":"private-fixture","kind":"edit","files":[{"path":"private-fixture.txt","after":"private-fixture"}]}`))
	request.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 32))
	request.Header.Set("traceparent", "00-11111111111111111111111111111111-2222222222222222-01")
	response := httptest.NewRecorder()
	diag.Handler(s.AgentAPI()).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("submit: %d %s", response.Code, response.Body)
	}
	s.deliverNext(t.Context(), func(context.Context, Session, Feedback) string { return deliveryAcknowledged })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := diag.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	found := make(map[string]bool)
	for _, body := range batches {
		result := &tracepb.ExportTraceServiceRequest{}
		if err := proto.Unmarshal(body, result); err != nil {
			t.Fatal(err)
		}
		for _, resource := range result.ResourceSpans {
			for _, scope := range resource.ScopeSpans {
				for _, span := range scope.Spans {
					found[span.Name] = true
					if span.Name == "review.intake" || span.Name == "review.lint" {
						if !bytes.Equal(span.TraceId, bytes.Repeat([]byte{0x11}, 16)) {
							t.Errorf("review span %s lost the incoming trace context", span.Name)
						}
					}
				}
			}
		}
	}
	for _, name := range []string{"POST /agent/v1/reviews", "review.intake", "review.lint", "review.storage.write", "review.feedback.wake"} {
		if !found[name] {
			t.Errorf("missing span %s", name)
		}
	}
}
