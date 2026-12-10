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
		AuthorizeRoot: filepath.Abs,
		WatchQuestion: func(ctx context.Context, session Session, call NativeQuestionCall, publish PublishQuestion) (bool, error) {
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
				return true, nil
			case <-ctx.Done():
				return false, ctx.Err()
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
		s.Browser(http.NotFoundHandler(), nil).ServeHTTP(out, req)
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
	if item, err := s.Review(waiting.ID); err != nil || item.Status != Resolved || len(item.Questions) != 0 {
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
	s.questions.mu.Lock()
	s.questions.prune(time.Now().Add(questionHistoryTTL), false)
	s.questions.mu.Unlock()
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
