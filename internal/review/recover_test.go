package review

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
)

func TestRestartDetachesOnlyEditsThatLostTheirWaiter(t *testing.T) {
	before, after := "old\n", "new\n"
	file := prsource.File{Path: "review.go", Identity: "content", After: new("first\n")}
	ops := Operations{
		AuthorizeRoot: filepath.Abs, DefaultMode: Blocking,
		LoadLocalChange: func(context.Context, Session, string) (LocalChangeSet, error) {
			return LocalChangeSet{Base: "main", MergeBase: "base", Files: []File{{Path: "change.go", Before: &before, After: &after}}}, nil
		},
		LoadPR: func(context.Context, string) (prsource.Revision, error) { return prFixture("c", file), nil },
	}
	store := filepath.Join(t.TempDir(), "store")
	s, err := OpenService(store, ops)
	if err != nil {
		t.Fatal(err)
	}
	agent := newTestAgent(t, s, "a")

	ctx, stopWaiting := context.WithCancel(t.Context())
	edit := submitAsync(ctx, s, agent, testProposal())
	pendingEdit := awaitReview(t, s, agent.ID, Pending)
	markdown, err := s.Submit(t.Context(), agent, Proposal{RequestID: "plan", Title: "Plan", Kind: "markdown", Markdown: "# Plan\n"})
	if err != nil {
		t.Fatal(err)
	}
	change, err := s.SubmitLocalChange(t.Context(), agent, LocalChangeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	pr, err := s.SubmitPR(t.Context(), agent, localPRRequest("open"))
	if err != nil || len(pr.Files) != 1 {
		t.Fatalf("open PR: %+v, %v", pr, err)
	}
	s.reviewWorkers.Wait()

	// Simulate a crash: the edit hook never got to run endWait.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	stopWaiting()
	<-edit
	reopened, err := OpenService(store, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })

	expect := func(id, status string, detached bool) {
		t.Helper()
		item, err := reopened.Review(id)
		if err != nil || item.Status != status || item.Detached != detached {
			t.Fatalf("review %s after restart: %+v, %v", id, item.Summary, err)
		}
		if !detached && item.Reason == detachedReviewReason {
			t.Fatalf("review %s gained the edit waiter reason: %+v", id, item.Summary)
		}
	}
	expect(pendingEdit.ID, Pending, true)
	expect(markdown.ID, Open, false)
	expect(change.ID, Pending, false)
	expect(pr.Files[0].ID, Pending, false)
}
