package review

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
)

func TestPRDiscussionRemainsVisibleWhenEveryDecisionCarries(t *testing.T) {
	file := prsource.File{Path: "main.go", Identity: "same", After: new("package main\n")}
	var updated atomic.Bool
	s, err := OpenService(filepath.Join(t.TempDir(), "db"), Operations{
		AuthorizeRoot: filepath.Abs,
		LoadPR: func(context.Context, string) (prsource.Revision, error) {
			if updated.Load() {
				return prFixture("b", file), nil
			}
			return prFixture("a", file), nil
		},
		LoadPRDiscussion: func(_ context.Context, revision prsource.Revision) ([]prsource.Note, error) {
			head := revision.Head[:1]
			return []prsource.Note{
				{ID: "global", Author: "reviewer", Body: "Summary " + head},
				{ID: "inline", ThreadID: "thread", Author: "checks[bot]", Path: file.Path, Side: "new", Line: 1, Body: "Thread " + head},
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	first, second := newTestAgent(t, s, "a"), newTestAgent(t, s, "b")
	initial, err := s.SubmitPR(t.Context(), first, localPRRequest("initial"))
	if err != nil || len(initial.Files) != 1 || initial.DiscussionID != "" {
		t.Fatalf("initial import: %+v, %v", initial, err)
	}
	fileReview := initial.Files[0]
	ready := func(item Review) bool { return item.PullRequest.DiscussionStatus == "ready" }
	awaitPRDetails(t, s, fileReview.ID, ready)
	if _, err := s.Decide(t.Context(), fileReview.ID, Decision{Revision: fileReview.Revision, Action: "approve"}); err != nil {
		t.Fatal(err)
	}
	active, err := s.Review(fileReview.ID)
	if err != nil || !active.PullRequest.FeedbackAllowed {
		t.Fatalf("active review should accept feedback: %+v, %v", active.PullRequest, err)
	}

	updated.Store(true)
	refresh := localPRRequest("refresh")
	refreshed, err := s.SubmitPR(t.Context(), second, refresh)
	if err != nil || len(refreshed.Files) != 0 || len(refreshed.Carried) != 1 ||
		refreshed.Carried[0].ID != fileReview.ID || refreshed.DiscussionID == "" {
		t.Fatalf("refresh must carry the decision and open discussion: %+v, %v", refreshed, err)
	}
	discussion := awaitPRDetails(t, s, refreshed.DiscussionID, ready)
	if discussion.SessionID != second.ID || discussion.Status != Open || len(discussion.Files) != 0 ||
		discussion.PullRequest.Head != refreshed.Head || discussion.PullRequest.FeedbackAllowed ||
		!discussion.PullRequest.DiscussionOnly || len(discussion.Annotations) != 2 ||
		discussion.Annotations[0].Body != "Summary b" || discussion.Annotations[1].Body != "Thread b" ||
		discussion.Annotations[1].Line != 0 || discussion.Annotations[1].OriginalLocation != "main.go:1" {
		t.Fatalf("discussion must show current comments without editable anchors: %+v", discussion)
	}
	inbox, err := s.Inbox()
	if err != nil || !slices.ContainsFunc(inbox.Reviews, func(item Summary) bool {
		return item.ID == discussion.ID && item.SessionID == second.ID && item.Status == Open
	}) {
		t.Fatalf("discussion missing from requesting inbox: %v", err)
	}
	historical, err := s.Review(fileReview.ID)
	if err != nil || historical.PullRequest.FeedbackAllowed || historical.Status != Approved ||
		len(historical.Annotations) != 2 || historical.Annotations[0].Body != "Summary a" || historical.Annotations[1].Line != 1 {
		t.Fatalf("history should retain the decision and original comments: %+v, %v", historical, err)
	}
	notes := []Comment{{Body: "Local feedback"}}
	if _, err := s.Decide(t.Context(), fileReview.ID, Decision{
		Revision: fileReview.Revision, Action: "feedback", Comments: notes,
	}); !errors.Is(err, errPRStaleFeedback) {
		t.Fatalf("historical review accepted feedback: %v", err)
	}
	if err := s.Annotate(second, discussion.ID, discussion.Revision, notes); !errors.Is(err, ErrConflict) {
		t.Fatalf("read-only discussion accepted annotations: %v", err)
	}
	for _, request := range []Proposal{refresh, localPRRequest("fresh-refresh")} {
		got, err := s.SubmitPR(t.Context(), second, request)
		if err != nil || got.DiscussionID != discussion.ID {
			t.Fatalf("refresh duplicated the current discussion: %+v, %v", got, err)
		}
	}
}
