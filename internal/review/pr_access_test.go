package review

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
	bolt "go.etcd.io/bbolt"
)

func TestPrivateDiscussionStaysOutsideHistoricalPublicReview(t *testing.T) {
	file := prsource.File{Path: "main.go", Identity: "main", Before: new("old\n"), After: new("new\n")}
	var private atomic.Bool
	var allow atomic.Bool
	allow.Store(true)
	s, err := OpenService(filepath.Join(t.TempDir(), "db"), Operations{
		AuthorizeRoot:      filepath.Abs,
		AuthorizePrivatePR: func(string, string) bool { return allow.Load() },
		LoadPR: func(context.Context, string) (prsource.Revision, error) {
			revision := prFixture("a", file)
			revision.Private = private.Load()
			return revision, nil
		},
		LoadPRDiscussion: func(_ context.Context, revision prsource.Revision) ([]prsource.Note, error) {
			body := "public discussion"
			if revision.Private {
				body = "private discussion"
			}
			return []prsource.Note{{ID: "issue", Body: body}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	owner := newTestAgent(t, s, "a")
	first, err := s.SubmitPR(t.Context(), owner, localPRRequest("public"))
	if err != nil || len(first.Files) != 1 {
		t.Fatalf("open public review: %+v, %v", first, err)
	}
	public := awaitPRDetails(t, s, first.Files[0].ID, func(item Review) bool {
		return item.PullRequest.DiscussionStatus == "ready"
	})
	private.Store(true)
	second, err := s.SubmitPR(t.Context(), owner, localPRRequest("private"))
	if err != nil || len(second.Files) != 1 || first.Head != second.Head || first.MergeBase != second.MergeBase {
		t.Fatalf("open private review for the same SHAs: %+v, %v", second, err)
	}
	restricted := awaitPRDetails(t, s, second.Files[0].ID, func(item Review) bool {
		return item.PullRequest.DiscussionStatus == "ready"
	})
	if public.PullRequest.SnapshotKey == restricted.PullRequest.SnapshotKey || len(restricted.Annotations) != 1 ||
		restricted.Annotations[0].Body != "private discussion" {
		t.Fatalf("private discussion did not get its own scope: %+v", restricted.Annotations)
	}
	allow.Store(false)
	if _, err := s.Review(restricted.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected private review access to be revoked, got %v", err)
	}
	public, err = s.Review(public.ID)
	if err != nil || len(public.Annotations) != 1 || public.Annotations[0].Body != "public discussion" {
		t.Fatalf("historical public review must show only its public discussion: %+v, %v", public.Annotations, err)
	}
}

func TestPrivateDecisionDoesNotCarryWithoutAccess(t *testing.T) {
	file := prsource.File{Path: "main.go", Identity: "main", After: new("package main\n")}
	var restricted atomic.Bool
	restricted.Store(true)
	s, err := OpenService(filepath.Join(t.TempDir(), "db"), Operations{
		AuthorizeRoot:      filepath.Abs,
		AuthorizePrivatePR: func(string, string) bool { return restricted.Load() },
		LoadPR: func(context.Context, string) (prsource.Revision, error) {
			revision := prFixture("a", file)
			revision.Private = restricted.Load()
			return revision, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	owner := newTestAgent(t, s, "a")
	private, err := s.SubmitPR(t.Context(), owner, localPRRequest("private"))
	if err != nil || len(private.Files) != 1 {
		t.Fatalf("expected a private file review: %+v, %v", private, err)
	}
	item := private.Files[0]
	if _, err := s.Decide(t.Context(), item.ID, Decision{Revision: item.Revision, Action: "approve"}); err != nil {
		t.Fatal(err)
	}
	restricted.Store(false)
	public, err := s.SubmitPR(t.Context(), owner, localPRRequest("public"))
	if err != nil || len(public.Carried) != 0 || len(public.Files) != 1 || public.Files[0].ID == item.ID {
		t.Fatalf("fresh import reused a decision without access: %+v, %v", public, err)
	}
}

func TestRevokedPRFeedbackDoesNotEnterLocalAgentDelivery(t *testing.T) {
	var allowFork atomic.Bool
	allowFork.Store(true)
	revision := prFixture("a", prsource.File{Path: "main.go", Identity: "main", After: new("new\n")})
	revision.Private = true
	s, err := OpenService(filepath.Join(t.TempDir(), "db"), Operations{
		AuthorizeRoot: filepath.Abs,
		AuthorizePrivatePR: func(owner, repo string) bool {
			return owner == "owner" && repo == "repo" || owner == "contributor" && repo == "fork" && allowFork.Load()
		},
		LoadPR: func(context.Context, string) (prsource.Revision, error) { return revision, nil },
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			if delivery.Event == "wake" {
				return delivery.Rendered, nil
			}
			return delivery.Comments[0].Body, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	owner := newTestAgent(t, s, "a")
	out, err := s.SubmitPR(t.Context(), owner, localPRRequest("pr"))
	if err != nil || len(out.Files) != 1 {
		t.Fatalf("open private PR: %+v, %v", out, err)
	}
	pr := out.Files[0]
	if err := s.db.Update(func(tx *bolt.Tx) error {
		item, err := get[storedReview](tx, reviews, pr.ID)
		if err != nil {
			return err
		}
		item.PullRequest.PrivateHead = &prsource.Ref{Owner: "contributor", Repo: "fork"}
		return saveReview(tx, item)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Decide(t.Context(), pr.ID, Decision{
		Revision: pr.Revision, Action: "approve", Comments: []Comment{{Body: "private feedback"}},
	}); err != nil {
		t.Fatal(err)
	}
	var privateID string
	if err := s.db.View(func(tx *bolt.Tx) error {
		return each(tx, deliveries, func(delivery Delivery) error {
			privateID = delivery.ID
			return nil
		})
	}); err != nil || privateID == "" {
		t.Fatalf("expected private feedback to be queued: %v", err)
	}
	allowFork.Store(false)
	if _, err := s.ClaimFeedback(t.Context(), owner, privateID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected an explicit claim to be rejected, got %v", err)
	}
	doc, err := s.Submit(t.Context(), owner, Proposal{
		RequestID: "document", Kind: "markdown", Title: "Public feedback", Markdown: "document body",
	})
	if err != nil {
		t.Fatal(err)
	}
	feedback := func(body string) {
		t.Helper()
		if _, err := s.Decide(t.Context(), doc.ID, Decision{
			Revision: doc.Revision, Action: "feedback", Comments: []Comment{{Body: body}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	feedback("claimable feedback")
	claimed, err := s.ClaimFeedback(t.Context(), owner, "")
	if err != nil || claimed.Text != "claimable feedback" {
		t.Fatalf("revoked feedback masked an authorized claim: %+v, %v", claimed, err)
	}
	feedback("wakeable feedback")
	woke := false
	s.deliverNext(t.Context(), func(_ context.Context, agent Session, delivered Feedback) string {
		woke = true
		if agent.ID != owner.ID || delivered.Text != "wakeable feedback" {
			t.Errorf("unexpected feedback reached the local agent: %+v", delivered)
		}
		return deliveryAcknowledged
	})
	if !woke {
		t.Fatal("revoked feedback masked an authorized wake")
	}
}
