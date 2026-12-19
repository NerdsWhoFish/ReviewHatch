package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	var s *Service
	s, err = OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs, Tracer: diag.Tracer(), Logger: diag.Logger(),
		AuthenticateNative: func(Session) bool { return true },
		Check: func(_ context.Context, _ Session, item Review) ([]Finding, error) {
			if item.Title != "private-fixture" {
				return nil, nil
			}
			return []Finding{{Linter: "fixture", Blocking: true, Message: "private-fixture"}}, nil
		},
		ReviewerProfiles: func(string) []ReviewerProfile {
			return []ReviewerProfile{{Name: "private-fixture", Harness: "codex", Prompt: "private-fixture"}}
		},
		RunReviewerTurn: func(ctx context.Context, turn ReviewerTurn) error {
			return s.submitReviewerVerdict(ctx, turn.Token, ReviewerVerdictInput{
				AssignmentID: turn.AssignmentID, Decision: Denied, Reason: "private-fixture",
			})
		},
		Render: func(Session, Review, Delivery) (string, error) { return "private-fixture", nil },
		LookupCodexTitle: func(context.Context, Session) (string, error) {
			return "", errors.New("private-fixture socket failure")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	token := strings.Repeat("b", 32)
	registration := Registration{
		Agent: "codex", Name: "Fallback", Root: "/private-fixture/root", NativeID: "private-fixture-native-id",
		Capabilities: []string{"wake"},
	}
	if _, err := s.Register(token, registration); err != nil {
		t.Fatal(err)
	}
	agentAPI := diag.AgentHandler(s.AgentAPI())
	session, err := s.Agent(token)
	if err != nil {
		t.Fatal(err)
	}
	s.refreshNativeTitle(t.Context(), session)
	stored, err := s.Agent(token)
	if err != nil || stored.displayName() != "Fallback" {
		t.Fatal("title lookup failure changed the fallback")
	}
	title := "private-fixture native title"
	registration.NativeTitle = &title
	if _, err := s.Register(token, registration); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/agent/v1/session/name", strings.NewReader(`{"name":"private-fixture explicit name"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rename := httptest.NewRecorder()
	agentAPI.ServeHTTP(rename, req)
	if rename.Code != http.StatusOK {
		t.Fatalf("rename status %d", rename.Code)
	}
	descriptionRequest := httptest.NewRequest(http.MethodPost, "/agent/v1/session/description", strings.NewReader(`{"description":"private-fixture current work"}`))
	descriptionRequest.Header.Set("Authorization", "Bearer "+token)
	described := httptest.NewRecorder()
	agentAPI.ServeHTTP(described, descriptionRequest)
	if described.Code != http.StatusOK {
		t.Fatalf("describe status %d", described.Code)
	}
	modeRequest := httptest.NewRequest(http.MethodPost, "/agent/v1/session/mode", strings.NewReader(`{"mode":"non-blocking"}`))
	modeRequest.Header.Set("Authorization", "Bearer "+token)
	mode := httptest.NewRecorder()
	agentAPI.ServeHTTP(mode, modeRequest)
	if mode.Code != http.StatusOK {
		t.Fatalf("mode status %d", mode.Code)
	}
	closeRequest := httptest.NewRequest(http.MethodPost, "http://localhost/api/sessions/"+session.ID+"/close", strings.NewReader("{}"))
	closeRequest.Header.Set("Origin", "http://localhost")
	closed := httptest.NewRecorder()
	diag.Handler(s.Browser(http.NotFoundHandler(), BrowserAccess{})).ServeHTTP(closed, closeRequest)
	if closed.Code != http.StatusOK {
		t.Fatalf("close status %d", closed.Code)
	}
	endRequest := httptest.NewRequest(http.MethodPost, "/agent/v1/session/end", strings.NewReader("{}"))
	endRequest.Header.Set("Authorization", "Bearer "+token)
	ended := httptest.NewRecorder()
	agentAPI.ServeHTTP(ended, endRequest)
	if ended.Code != http.StatusOK {
		t.Fatalf("session end status %d", ended.Code)
	}
	startRequest := httptest.NewRequest(http.MethodPost, "/agent/v1/session/start", strings.NewReader("{}"))
	startRequest.Header.Set("Authorization", "Bearer "+token)
	started := httptest.NewRecorder()
	agentAPI.ServeHTTP(started, startRequest)
	if started.Code != http.StatusOK {
		t.Fatalf("session start status %d", started.Code)
	}
	if err := s.CloseSession(t.Context(), session.ID); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/agent/v1/reviews?private-fixture", strings.NewReader(
		`{"requestId":"r","title":"private-fixture","subagent":"private-fixture subagent","kind":"edit","files":[{"path":"private-fixture.txt","after":"private-fixture"}]}`))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("traceparent", "00-11111111111111111111111111111111-2222222222222222-01")
	response := httptest.NewRecorder()
	agentAPI.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("submit: %d %s", response.Code, response.Body)
	}
	var deliveredTo string
	s.deliverNext(t.Context(), func(_ context.Context, recipient Session, _ Feedback) string {
		deliveredTo = recipient.ID
		return deliveryAcknowledged
	})
	if deliveredTo != session.ID {
		t.Fatal("title lookup failure prevented feedback delivery")
	}
	if err := s.setReviewerSelection(t.Context(), session.ID, reviewerSelection{Name: "private-fixture", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	editJSON, err := json.Marshal(testProposal())
	if err != nil {
		t.Fatal(err)
	}
	editRequest := httptest.NewRequest(http.MethodPost, "/agent/v1/reviews", bytes.NewReader(editJSON))
	editRequest.Header.Set("Authorization", "Bearer "+token)
	editRequest.Header.Set("traceparent", request.Header.Get("traceparent"))
	editResponse := httptest.NewRecorder()
	agentAPI.ServeHTTP(editResponse, editRequest)
	var edit Verdict
	err = json.NewDecoder(editResponse.Body).Decode(&edit)
	if editResponse.Code != http.StatusOK || err != nil || !edit.Released {
		t.Fatalf("non-blocking edit did not release: %d, %+v, %v", editResponse.Code, edit, err)
	}
	if err := s.ReportApply(session, edit.ID, edit.Revision, true); err != nil {
		t.Fatal(err)
	}
	item := waitForReviewerResults(t, s, edit.ID)
	if item.AgentReviews[0].Status != Denied {
		t.Fatalf("reviewer verdict did not settle: %+v", item.AgentReviews)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := diag.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	found := make(map[string]bool)
	var reopened, lintRejected, attributed bool
	for _, body := range batches {
		if bytes.Contains(body, []byte(session.ID)) || bytes.Contains(body, []byte(item.AgentReviews[0].ID)) {
			t.Error("session or assignment record ID reached OTLP")
		}
		result := &tracepb.ExportTraceServiceRequest{}
		if err := proto.Unmarshal(body, result); err != nil {
			t.Fatal(err)
		}
		for _, resource := range result.ResourceSpans {
			for _, scope := range resource.ScopeSpans {
				for _, span := range scope.Spans {
					found[span.Name] = true
					for _, field := range span.Attributes {
						reopened = reopened || span.Name == "review.intake" &&
							field.Key == "reviewhatch.session_reopened" && field.Value.GetBoolValue()
						attributed = attributed || span.Name == "review.intake" &&
							field.Key == "reviewhatch.subagent_attributed" && field.Value.GetBoolValue()
						lintRejected = lintRejected || span.Name == "review.lint" &&
							field.Key == "reviewhatch.outcome" && field.Value.GetStringValue() == "rejected"
					}
					if span.Name == "review.intake" || span.Name == "review.lint" {
						if !bytes.Equal(span.TraceId, bytes.Repeat([]byte{0x11}, 16)) {
							t.Errorf("review span %s lost the incoming trace context", span.Name)
						}
					}
				}
			}
		}
	}
	for _, name := range []string{
		"POST /agent/v1/reviews", "review.intake", "review.lint", "review.storage.write", "review.feedback.wake",
		"POST /agent/v1/session/name", "review.session.name", "review.session.lookup_title", "review.session.report_title",
		"POST /agent/v1/session/description", "review.session.description",
		"POST /agent/v1/session/mode", "review.session.mode",
		"POST /agent/v1/session/start", "review.session.start",
		"POST /api/sessions/{id}/close", "POST /agent/v1/session/end", "review.session.close",
		"review.agent_review.selection", "review.agent_review.assignment", "review.agent_review.turn", "review.agent_review.verdict",
	} {
		if !found[name] {
			t.Errorf("missing span %s", name)
		}
	}
	if !reopened || !lintRejected || !attributed {
		t.Errorf("missing behavioral attributes: reopened=%t lintRejected=%t attributed=%t", reopened, lintRejected, attributed)
	}
}
