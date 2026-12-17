package review

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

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
