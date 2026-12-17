package review

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHookApplicationDetailsOnlyDescribeReviewedFiles(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs, DefaultMode: NonBlocking})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	agent := newTestAgent(t, s, "a")
	verdict, err := s.Submit(t.Context(), agent, testProposal())
	if err != nil || !verdict.Released {
		t.Fatalf("release: %+v, %v", verdict, err)
	}
	send := func(files string) int {
		req := httptest.NewRequest(http.MethodPost, "/agent/v1/reviews/"+verdict.ID+"/applied",
			strings.NewReader(`{"revision":"`+verdict.Revision+`","applied":false,"inputChanged":true,"files":`+files+`}`))
		req.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 32))
		response := httptest.NewRecorder()
		s.AgentAPI().ServeHTTP(response, req)
		return response.Code
	}
	if status := send(`[{"path":"one.go","applied":true},{"path":"unreviewed.go","applied":false}]`); status != http.StatusBadRequest {
		t.Fatalf("unreviewed path accepted with status %d", status)
	}
	files := `[{"path":"one.go","applied":true},{"path":"two.go","applied":false}]`
	for range 2 {
		if status := send(files); status != http.StatusOK {
			t.Fatalf("application report returned status %d", status)
		}
	}
	if err := s.ReportApply(agent, verdict.ID, verdict.Revision, false); err != nil {
		t.Fatal(err)
	}
	item, err := s.Review(verdict.ID)
	if err != nil || item.Status != ApplyFailed || item.Application == nil || !item.Application.InputChanged ||
		!slices.Equal(item.Application.Files, []FileApplication{{Path: "one.go", Applied: true}, {Path: "two.go"}}) {
		t.Fatalf("stored application result: %+v, %v", item, err)
	}
}

func TestUnconfirmedHandoffBecomesVisibleUntilTheHookReports(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs, DefaultMode: NonBlocking})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	agent := newTestAgent(t, s, "a")
	verdict, err := s.Submit(t.Context(), agent, testProposal())
	if err != nil || !verdict.Released {
		t.Fatalf("non-blocking edit was not released: %+v, %v", verdict, err)
	}
	handoff := func() string {
		t.Helper()
		item, err := s.Review(verdict.ID)
		if err != nil {
			t.Fatal(err)
		}
		inbox, err := s.Inbox()
		if err != nil {
			t.Fatal(err)
		}
		index := slices.IndexFunc(inbox.Reviews, func(summary Summary) bool { return summary.ID == item.ID })
		if index < 0 || inbox.Reviews[index].Handoff != item.Handoff {
			t.Fatalf("Inbox and review disagree on the handoff: %+v", inbox.Reviews)
		}
		return item.Handoff
	}

	s.flagUnconfirmedHandoffs(t.Context(), time.Now())
	if got := handoff(); got != "" {
		t.Fatalf("a fresh handoff was flagged: %q", got)
	}
	s.flagUnconfirmedHandoffs(t.Context(), time.Now().Add(handoffConfirmTimeout))
	if got := handoff(); got != HandoffUnconfirmed {
		t.Fatalf("an overdue handoff was not flagged: %q", got)
	}
	if err := s.ReportApply(agent, verdict.ID, verdict.Revision, true); err != nil {
		t.Fatal(err)
	}
	item, err := s.Review(verdict.ID)
	if err != nil || item.Status != Applied || item.Handoff != "" {
		t.Fatalf("late apply report did not settle the review: %+v, %v", item.Summary, err)
	}
}
