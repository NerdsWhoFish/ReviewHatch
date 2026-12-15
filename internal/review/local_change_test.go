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
