package review

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeQuestionInboxAndAnswer(t *testing.T) {
	received := make(chan map[string]string, 1)
	started := make(chan struct{}, 1)
	dir := filepath.Join(t.TempDir(), "data")
	s, err := OpenService(dir, Operations{
		AuthorizeRoot:      filepath.Abs,
		AuthenticateNative: func(Session) bool { return true },
		WatchQuestion: func(ctx context.Context, session Session, call NativeQuestionCall, publish PublishQuestion) (QuestionResolution, error) {
			if session.NativeID != "host-thread" || call.TurnID != "native-turn" || call.ToolUseID != "native-tool" {
				t.Error("native observer received a different thread, turn, or tool")
			}
			started <- struct{}{}
			answers := publish([]QuestionPrompt{
				{ID: "choice", Header: "Choice", Question: "Private fixture question", Options: []QuestionOption{{Label: "Yes"}}},
				{ID: "notes", Header: "Notes", Question: "What should change?"},
			})
			select {
			case selected := <-answers:
				received <- selected
				return QuestionResolution{Resolved: true, Forwarded: selected}, nil
			case <-ctx.Done():
				return QuestionResolution{}, ctx.Err()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	token := strings.Repeat("x", 32)
	session, err := s.Register(token, Registration{Agent: "codex", NativeID: "host-thread", Root: t.TempDir(), Name: "Agent"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CloseSession(t.Context(), session.ID); err != nil {
		t.Fatal(err)
	}
	observe := func(credential string) int {
		req := httptest.NewRequest(http.MethodPost, "/agent/v1/questions", strings.NewReader(
			`{"turnId":"native-turn","toolUseId":"native-tool"}`))
		req.Header.Set("Authorization", "Bearer "+credential)
		out := httptest.NewRecorder()
		s.AgentAPI().ServeHTTP(out, req)
		return out.Code
	}
	if status := observe("wrong-token"); status != http.StatusForbidden {
		t.Fatalf("observer authorization status = %d", status)
	}
	if status := observe(token); status != http.StatusOK {
		t.Fatalf("observer status = %d", status)
	}
	waiting := awaitReview(t, s, session.ID, Pending)
	if view, err := s.Inbox(); err != nil || len(view.Sessions) != 1 || view.Sessions[0].Hidden || waiting.Kind != "question" {
		t.Fatalf("active question did not reopen its session: %+v, %v", view, err)
	}
	if status := observe(token); status != http.StatusOK || len(started) != 1 {
		t.Fatal("one native tool call should start one observer")
	}
	if err := s.CloseSession(t.Context(), session.ID); err != nil {
		t.Fatal(err)
	}
	if view, err := s.Inbox(); err != nil || len(view.Reviews) != 1 || view.Reviews[0].ID != waiting.ID || !view.Sessions[0].Hidden {
		t.Fatalf("closing did not preserve the global pending question: %+v, %v", view, err)
	}
	answer := func(origin, revision, choice string) int {
		data, _ := json.Marshal(questionAnswer{Revision: revision, Answers: map[string]string{"choice": choice, "notes": "Some notes"}})
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/reviews/"+waiting.ID+"/answer", bytes.NewReader(data))
		req.Header.Set("Origin", origin)
		out := httptest.NewRecorder()
		s.Browser(http.NotFoundHandler(), BrowserAccess{}).ServeHTTP(out, req)
		return out.Code
	}
	for _, tc := range []struct {
		origin   string
		revision string
		choice   string
		want     int
	}{
		{"http://other", waiting.Revision, "Yes", http.StatusForbidden},
		{"http://localhost", "stale", "Yes", http.StatusConflict},
		{"http://localhost", waiting.Revision, "No", http.StatusBadRequest},
		{"http://localhost", waiting.Revision, "Yes", http.StatusOK},
		{"http://localhost", waiting.Revision, "Yes", http.StatusConflict},
	} {
		if status := answer(tc.origin, tc.revision, tc.choice); status != tc.want {
			t.Errorf("answer status = %d, want %d", status, tc.want)
		}
	}
	if actual := <-received; actual["notes"] != "Some notes" || actual["choice"] != "Yes" {
		t.Fatalf("wrong native answer: %v", actual)
	}
	if item, err := s.Review(waiting.ID); err != nil || item.Status != Resolved || len(item.Questions) != 0 ||
		len(item.QuestionReplies) != 2 || item.QuestionReplies[0].Answer != "Yes" || item.QuestionReplies[1].Answer != "Some notes" {
		t.Fatalf("resolved details = %+v, %v", item, err)
	}
	if view, err := s.Inbox(); err != nil || len(view.Reviews) != 0 {
		t.Fatalf("resolved question stayed in pending Inbox: %+v, %v", view, err)
	}
	stored, err := s.Agent(token)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.reopenQuestionSession(t.Context(), stored); err != nil {
		t.Fatal(err)
	}
	if view, err := s.Inbox(); err != nil || len(view.Reviews) != 1 || view.Reviews[0].Status != Resolved {
		t.Fatalf("visible session is missing recent question activity: %+v, %v", view, err)
	}
	changed := s.Changed()
	s.questions.mu.Lock()
	s.questions.records[waiting.ID].review.UpdatedAt = time.Now().Add(-questionHistoryTTL)
	s.questions.mu.Unlock()
	if _, err := s.Review(waiting.ID); err != ErrNotFound {
		t.Fatalf("expired question remains available: %v", err)
	}
	select {
	case <-changed:
	default:
		t.Fatal("an expired question did not notify clients to clear its details")
	}
	if view, err := s.Inbox(); err != nil || len(view.Reviews) != 0 || len(view.Sessions) != 1 {
		t.Fatalf("expired question should leave its session visible: %+v, %v", view, err)
	}
	data, err := os.ReadFile(s.db.Path())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("Private fixture question")) || bytes.Contains(data, []byte("Some notes")) {
		t.Fatal("question or answer text reached the persistent store")
	}
}

func TestQuestionAnswerReportsAwaitingConfirmation(t *testing.T) {
	confirm := make(chan struct{})
	received := make(chan struct{})
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot:      filepath.Abs,
		AuthenticateNative: func(Session) bool { return true },
		WatchQuestion: func(ctx context.Context, _ Session, _ NativeQuestionCall, publish PublishQuestion) (QuestionResolution, error) {
			answers := publish([]QuestionPrompt{{ID: "confirmation", Header: "Confirm", Question: "Continue?"}})
			var selected map[string]string
			select {
			case selected = <-answers:
				close(received)
			case <-ctx.Done():
				return QuestionResolution{}, ctx.Err()
			}
			select {
			case <-confirm:
				return QuestionResolution{Resolved: true, Forwarded: selected}, nil
			case <-ctx.Done():
				return QuestionResolution{}, ctx.Err()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	token := strings.Repeat("t", 32)
	session, err := s.Register(token, Registration{Agent: "codex", NativeID: "thread", Root: t.TempDir(), Name: "Agent"})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := s.Agent(token)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.observeQuestion(agent, NativeQuestionCall{TurnID: "turn", ToolUseID: "tool"}); err != nil {
		t.Fatal(err)
	}
	waiting := awaitReview(t, s, session.ID, Pending)
	body, _ := json.Marshal(questionAnswer{Revision: waiting.Revision, Answers: map[string]string{"confirmation": "Yes"}})
	req := httptest.NewRequest(http.MethodPost, "http://localhost/api/reviews/"+waiting.ID+"/answer", bytes.NewReader(body))
	req.Header.Set("Origin", "http://localhost")
	response := httptest.NewRecorder()
	s.Browser(http.NotFoundHandler(), BrowserAccess{}).ServeHTTP(response, req)
	var acknowledged Review
	if response.Code != http.StatusAccepted || json.Unmarshal(response.Body.Bytes(), &acknowledged) != nil ||
		acknowledged.Status != Pending || acknowledged.AnswerStatus != "awaiting_confirmation" {
		t.Fatalf("answer acknowledgment: %d %s", response.Code, response.Body)
	}
	select {
	case <-received:
	default:
		t.Fatal("native watcher did not receive the answer")
	}
	current, err := s.Review(waiting.ID)
	if err != nil || current.AnswerStatus != acknowledged.AnswerStatus {
		t.Fatalf("answer state was lost on refresh: %+v, %v", current, err)
	}
	close(confirm)
	settled := awaitReview(t, s, session.ID, Resolved)
	current, err = s.Review(settled.ID)
	if err != nil || current.AnswerStatus != "" || len(current.QuestionReplies) != 1 || current.QuestionReplies[0].Answer != "Yes" {
		t.Fatalf("native confirmation did not settle the answer: %+v, %v", current, err)
	}
}

func TestDismissQuestionClearsEndedSessionWithoutAnswer(t *testing.T) {
	observed := make(chan string, 3)
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot:      filepath.Abs,
		AuthenticateNative: func(Session) bool { return true },
		WatchQuestion: func(ctx context.Context, _ Session, call NativeQuestionCall, publish PublishQuestion) (QuestionResolution, error) {
			observed <- call.ToolUseID
			answers := publish([]QuestionPrompt{{ID: "choice", Header: "Choice", Question: "Continue?"}})
			select {
			case values := <-answers:
				t.Errorf("dismissal forwarded answers: %v", values)
			case <-ctx.Done():
			}
			return QuestionResolution{Resolved: true}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	token := strings.Repeat("x", 32)
	registered, err := s.Register(token, Registration{Agent: "codex", NativeID: "thread", Root: t.TempDir(), Name: "Agent"})
	if err != nil {
		t.Fatal(err)
	}
	session, err := s.Agent(token)
	if err != nil {
		t.Fatal(err)
	}
	call := NativeQuestionCall{TurnID: "turn", ToolUseID: "tool", Async: true}
	if err := s.observeQuestion(session, call); err != nil {
		t.Fatal(err)
	}
	waiting := awaitReview(t, s, registered.ID, Pending)
	if err := s.CloseSession(t.Context(), registered.ID); err != nil {
		t.Fatal(err)
	}

	browser := s.Browser(http.NotFoundHandler(), BrowserAccess{})
	post := func(action, origin string, input any, want int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/reviews/"+waiting.ID+"/"+action, bytes.NewReader(body))
		req.Header.Set("Origin", origin)
		result := httptest.NewRecorder()
		browser.ServeHTTP(result, req)
		if result.Code != want {
			t.Fatalf("%s status = %d, want %d: %s", action, result.Code, want, result.Body)
		}
		return result
	}
	input := map[string]string{"revision": waiting.Revision}
	post("dismiss", "http://other", input, http.StatusForbidden)
	post("dismiss", "http://localhost", map[string]string{"revision": "stale"}, http.StatusConflict)
	result := post("dismiss", "http://localhost", input, http.StatusOK)
	var dismissed Review
	if err := json.Unmarshal(result.Body.Bytes(), &dismissed); err != nil || dismissed.Status != Dismissed ||
		len(dismissed.Questions) != 0 || len(dismissed.QuestionReplies) != 0 {
		t.Fatalf("dismissal did not return an unanswered terminal review: %+v, %v", dismissed, err)
	}
	post("dismiss", "http://localhost", input, http.StatusOK)
	post("answer", "http://localhost", questionAnswer{Revision: waiting.Revision, Answers: map[string]string{"choice": "Yes"}}, http.StatusConflict)

	stopped := make(chan struct{})
	go func() {
		s.questions.workers.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("dismissed question still has a native observer")
	}
	if item, err := s.Review(waiting.ID); err != nil || item.Status != Dismissed {
		t.Fatalf("native resolution overwrote dismissal: %+v, %v", item, err)
	}
	if view, err := s.Inbox(); err != nil || len(view.Reviews) != 0 || len(view.Sessions) != 1 || !view.Sessions[0].Hidden {
		t.Fatalf("ended session still shows a waiting question: %+v, %v", view, err)
	}
	if err := s.observeQuestion(session, call); err != nil {
		t.Fatal(err)
	}
	call.ToolUseID = "new-tool"
	if err := s.observeQuestion(session, call); err != nil {
		t.Fatal(err)
	}
	reopened := awaitReview(t, s, registered.ID, Pending)
	if reopened.ID == waiting.ID || len(observed) != 2 {
		t.Fatalf("expected two distinct observed questions, got %d", len(observed))
	}
	if view, err := s.Inbox(); err != nil || len(view.Reviews) != 2 || len(view.Sessions) != 1 || view.Sessions[0].Hidden {
		t.Fatalf("new question did not reopen the session: %+v, %v", view, err)
	}
}

func TestNativeQuestionRetainsRepliesOnlyAfterForwardingWithHistoryEnabled(t *testing.T) {
	for _, tc := range []struct {
		name      string
		forwarded bool
		limit     int
		want      error
	}{
		{name: "resolved externally while answer was waiting to be sent", limit: 10, want: ErrConflict},
		{name: "sent through ReviewRabbit with history disabled", forwarded: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
				AuthorizeRoot:       filepath.Abs,
				AuthenticateNative:  func(Session) bool { return true },
				RecentActivityLimit: &tc.limit,
				WatchQuestion: func(ctx context.Context, _ Session, _ NativeQuestionCall, publish PublishQuestion) (QuestionResolution, error) {
					answers := publish([]QuestionPrompt{{ID: "editor", Header: "Editor", Question: "Which editor?"}})
					select {
					case attempted := <-answers:
						resolution := QuestionResolution{Resolved: true}
						if tc.forwarded {
							resolution.Forwarded = attempted
						}
						return resolution, nil
					case <-ctx.Done():
						return QuestionResolution{}, ctx.Err()
					}
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			token := strings.Repeat("x", 32)
			if _, err := s.Register(token, Registration{Agent: "codex", NativeID: "host-thread", Root: t.TempDir(), Name: "Agent"}); err != nil {
				t.Fatal(err)
			}
			session, err := s.Agent(token)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.observeQuestion(session, NativeQuestionCall{TurnID: "native-turn", ToolUseID: "native-tool"}); err != nil {
				t.Fatal(err)
			}
			waiting := awaitReview(t, s, session.ID, Pending)
			if _, err := s.answerQuestion(t.Context(), waiting.ID, questionAnswer{
				Revision: waiting.Revision, Answers: map[string]string{"editor": "Terminal editor"},
			}); err != tc.want {
				t.Fatalf("submit result = %v, want %v", err, tc.want)
			}
			if item, err := s.Review(waiting.ID); err != nil || item.Status != Resolved || len(item.Questions) != 0 || len(item.QuestionReplies) != 0 {
				t.Fatalf("resolved question kept a prompt or answer: %+v, %v", item, err)
			}
		})
	}
}
