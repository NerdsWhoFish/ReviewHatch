package review

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestLocalChangeNeedsApprovalAndMatchingCommittedContents(t *testing.T) {
	before, after := "old\n", "new\n"
	source := LocalChangeSet{
		Base: "main", MergeBase: "base-commit",
		Files: []File{{Path: "example.go", Before: &before, After: &after}},
	}
	service, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs, DefaultMode: NonBlocking,
		LoadLocalChange: func(_ context.Context, _ Session, _ string) (LocalChangeSet, error) {
			return source, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	owner := newTestAgent(t, service, "a")
	other := newTestAgent(t, service, "b")
	created, err := service.SubmitLocalChange(t.Context(), owner, LocalChangeRequest{})
	if err != nil || created.Status != Pending || !created.Current || created.ReadyToPublish {
		t.Fatalf("unexpected new review: %+v (%v)", created, err)
	}
	if _, err := service.LocalChangeStatus(t.Context(), other, created.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unrelated session accessed the review status: %v", err)
	}
	after = "changed\n"
	approval := Decision{Revision: created.Revision, Action: "approve"}
	if _, err := service.Decide(t.Context(), created.ID, approval); !errors.Is(err, ErrLocalChangeMoved) {
		t.Fatalf("changed worktree did not prevent approval: %v", err)
	}
	after = "new\n"
	if _, err := service.Decide(t.Context(), created.ID, approval); err != nil {
		t.Fatal(err)
	}
	check := func(current, ready bool) {
		t.Helper()
		status, err := service.LocalChangeStatus(t.Context(), owner, created.ID)
		if err != nil || status.Status != Approved || status.Current != current || status.ReadyToPublish != ready {
			t.Fatalf("unexpected approval status: %+v (%v)", status, err)
		}
	}
	check(true, false)
	source.Committed = true
	check(true, true)
	after = "changed again\n"
	check(false, false)
	if err := service.ReportApply(owner, created.ID, created.Revision, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("full-change review released a patch: %v", err)
	}
}

func TestLocalChangeAdvisoryToolsKeepDecisionsAndAcceptFollowup(t *testing.T) {
	finish := make(chan struct{})
	service, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs,
		LoadLocalChange: func(context.Context, Session, string) (LocalChangeSet, error) {
			return LocalChangeSet{Base: "main", MergeBase: "base", Committed: true, Files: testProposal().Files}, nil
		},
		AnalyzeLocalChange: func(ctx context.Context, _ Session, _ Review, report func(AdvisoryToolsResult)) {
			select {
			case <-ctx.Done():
			case <-finish:
				report(AdvisoryToolsResult{NavigationReady: true, Findings: []Finding{{Path: "one.go", Message: "advisory"}}})
			}
		},
		Navigate: func(context.Context, Session, Review, Navigation) (any, error) {
			return "frozen", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	owner := newTestAgent(t, service, "a")
	created, err := service.SubmitLocalChange(t.Context(), owner, LocalChangeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	nav := Navigation{Revision: created.Revision, Path: "one.go", Side: "new", Action: "definition"}
	if _, err := service.Navigation(t.Context(), created.ID, nav); !errors.Is(err, ErrConflict) {
		t.Fatalf("navigation became available before snapshot capture: %v", err)
	}
	if _, err := service.Decide(t.Context(), created.ID, Decision{Revision: created.Revision, Action: "approve"}); err != nil {
		t.Fatal(err)
	}
	close(finish)
	service.reviewWorkers.Wait()
	item, err := service.Review(created.ID)
	if err != nil || item.Status != Approved || !item.LocalChange.ToolsChecked ||
		len(item.Findings) != 1 || item.Findings[0].Message != "advisory" {
		t.Fatalf("advisory tools changed the decision or lost findings: %+v (%v)", item, err)
	}
	if got, err := service.Navigation(t.Context(), created.ID, nav); err != nil || got != "frozen" {
		t.Fatalf("navigation after preparation: %v, %v", got, err)
	}
	followup := Decision{Revision: created.Revision, Action: "feedback", Comments: []Comment{{Body: "Follow-up question"}}}
	item, err = service.Decide(t.Context(), created.ID, followup)
	if err != nil || item.Status != Approved || len(item.Annotations) != 1 || item.Annotations[0].Body != "Follow-up question" {
		t.Fatalf("follow-up changed the approval or lost the comment: %+v (%v)", item, err)
	}
	current, err := service.LocalChangeStatus(t.Context(), owner, created.ID)
	if err != nil || !current.ReadyToPublish {
		t.Fatalf("follow-up invalidated the publication approval: %+v (%v)", current, err)
	}
}
