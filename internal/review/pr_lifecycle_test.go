package review

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
	bolt "go.etcd.io/bbolt"
)

func TestPRRetryPreservesOriginalReceiptAcrossResumeAndRestart(t *testing.T) {
	var loads atomic.Int32
	var source atomic.Pointer[prsource.Revision]
	file := prsource.File{Path: "review.go", Identity: "original", After: new("first\n")}
	source.Store(new(prFixture("c", file)))
	ops := Operations{
		AuthorizeRoot: filepath.Abs,
		LoadPR: func(context.Context, string) (prsource.Revision, error) {
			loads.Add(1)
			return *source.Load(), nil
		},
	}
	store := filepath.Join(t.TempDir(), "store")
	s, err := OpenService(store, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	first := newTestAgent(t, s, "a")
	second := newTestAgent(t, s, "b")
	request := localPRRequest("original")
	original, err := s.SubmitPR(t.Context(), first, request)
	if err != nil {
		t.Fatal(err)
	}
	file.Identity, file.After = "replacement", new("second\n")
	source.Store(new(prFixture("d", file)))
	resumed, err := s.SubmitPR(t.Context(), second, localPRRequest("resume"))
	if err != nil || len(resumed.Files) != 1 {
		t.Fatalf("resume: %+v, %v", resumed, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenService(store, ops)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened
	request.URL = "https://github.com/OWNER/Repo/pull/7/"
	retried, err := s.SubmitPR(t.Context(), first, request)
	if err != nil || !reflect.DeepEqual(retried, original) || loads.Load() != 2 {
		t.Fatalf("retry: %+v, %v, %d source loads", retried, err, loads.Load())
	}
	active, err := s.Review(resumed.Files[0].ID)
	if err != nil || active.Status != Pending || active.SessionID != second.ID || active.Detached {
		t.Fatalf("retry changed the active review: %+v, %v", active.Summary, err)
	}
	request.URL = "https://github.com/owner/repo/pull/8"
	if _, err := s.SubmitPR(t.Context(), first, request); !errors.Is(err, errPRRequestUsed) || loads.Load() != 2 {
		t.Fatalf("request reuse for another PR: %v, %d source loads", err, loads.Load())
	}
}

func TestPRRetryRejectsLegacyBindingAndRechecksSourceAuthorization(t *testing.T) {
	var allowed atomic.Bool
	allowed.Store(true)
	revision := prFixture("c")
	revision.Private = true
	s, err := OpenService(filepath.Join(t.TempDir(), "store"), Operations{
		AuthorizeRoot: filepath.Abs,
		AuthorizePrivatePR: func(owner, repo string) bool {
			return owner == "owner" && repo == "repo" && allowed.Load()
		},
		LoadPR: func(context.Context, string) (prsource.Revision, error) { return revision, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	agent := newTestAgent(t, s, "a")
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return put(tx, requests, "pr:"+agent.ID+":legacy", "123:7")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitPR(t.Context(), agent, localPRRequest("legacy")); !errors.Is(err, errPRRequestUsed) {
		t.Fatalf("replayed a legacy binding without its original response: %v", err)
	}
	request := localPRRequest("current")
	if _, err := s.SubmitPR(t.Context(), agent, request); err != nil {
		t.Fatal(err)
	}
	allowed.Store(false)
	if _, err := s.SubmitPR(t.Context(), agent, request); !errors.Is(err, ErrForbidden) {
		t.Fatalf("returned original private receipt after access was removed: %v", err)
	}
}

func TestPRFeedbackDoesNotReturnToAnEarlierAgent(t *testing.T) {
	file := prsource.File{Path: "review.go", Identity: "unchanged", After: new("content\n")}
	revision := prFixture("c", file)
	s, err := OpenService(filepath.Join(t.TempDir(), "store"), Operations{
		AuthorizeRoot: filepath.Abs,
		LoadPR:        func(context.Context, string) (prsource.Revision, error) { return revision, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	first := newTestAgent(t, s, "a")
	second := newTestAgent(t, s, "b")
	opened, err := s.SubmitPR(t.Context(), first, localPRRequest("open"))
	if err != nil || len(opened.Files) != 1 {
		t.Fatalf("open: %+v, %v", opened, err)
	}
	fileReview := opened.Files[0]
	if _, err := s.Decide(t.Context(), fileReview.ID, Decision{Revision: fileReview.Revision, Action: "approve"}); err != nil {
		t.Fatal(err)
	}
	draft := Decision{Revision: fileReview.Revision, Action: "feedback", Comments: []Comment{{Body: "follow up"}}}
	if _, err := s.Decide(t.Context(), fileReview.ID, draft); err != nil {
		t.Fatalf("feedback to the original agent while active: %v", err)
	}
	resumed, err := s.SubmitPR(t.Context(), second, localPRRequest("resume"))
	if err != nil || len(resumed.Carried) != 1 || resumed.Carried[0].ID != fileReview.ID {
		t.Fatalf("resume: %+v, %v", resumed, err)
	}
	if _, err := s.Decide(t.Context(), fileReview.ID, draft); !errors.Is(err, errPRStaleFeedback) {
		t.Fatalf("accepted new feedback on a carried historical item: %v", err)
	}
	historical, err := s.Review(fileReview.ID)
	if err != nil || historical.Status != Approved || len(historical.Annotations) != 1 {
		t.Fatalf("history changed: %+v, %v", historical, err)
	}
}

func TestPRRecoveryPreservesPendingReviewAndFinishesInterruptedDiscussion(t *testing.T) {
	file := prsource.File{Path: "review.go", Identity: "content", After: new("first\n")}
	revision := prFixture("c", file)
	ops := Operations{
		AuthorizeRoot: filepath.Abs,
		LoadPR:        func(context.Context, string) (prsource.Revision, error) { return revision, nil },
	}
	store := filepath.Join(t.TempDir(), "store")
	s, err := OpenService(store, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	agent := newTestAgent(t, s, "a")
	opened, err := s.SubmitPR(t.Context(), agent, localPRRequest("open"))
	if err != nil || len(opened.Files) != 1 {
		t.Fatalf("open: %+v, %v", opened, err)
	}
	s.reviewWorkers.Wait()
	id := opened.Files[0].ID
	if err := s.db.Update(func(tx *bolt.Tx) error {
		item, err := get[storedReview](tx, reviews, id)
		if err != nil {
			return err
		}
		item.Detached, item.Reason = true, detachedReviewReason
		if err := put(tx, reviews, id, item); err != nil {
			return err
		}
		discussion := prDiscussion{
			Status: "loading", Paths: map[string]string{file.Path: file.Path},
			Notes: []prsource.Note{{ID: "comment", Author: "reviewer", Body: "existing discussion"}},
		}
		return put(tx, prDiscussions, item.PullRequest.SnapshotKey, discussion)
	}); err != nil {
		t.Fatal(err)
	}
	before, err := s.Review(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenService(store, ops)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened
	item, err := s.Review(id)
	if err != nil || item.Status != Pending || item.Detached || item.Reason != "" || !item.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("restart changed the pending review: %+v, %v", item.Summary, err)
	}
	if item.PullRequest.DiscussionStatus != "stale" || len(item.Annotations) != 1 {
		t.Fatalf("restart lost loading discussion: %+v", item)
	}
}
