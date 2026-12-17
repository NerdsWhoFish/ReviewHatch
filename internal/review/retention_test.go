package review

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func ageReview(t *testing.T, s *Service, id string, age time.Duration) {
	t.Helper()
	if err := s.db.Update(func(tx *bolt.Tx) error {
		item, err := get[storedReview](tx, reviews, id)
		if err != nil {
			return err
		}
		item.UpdatedAt = time.Now().Add(-age)
		return storeReview(tx, item)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPruneHistoryKeepsActiveAndUndeliveredWork(t *testing.T) {
	before, after := "old\n", "new\n"
	days := 7
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs, HistoryRetentionDays: &days,
		LoadLocalChange: func(context.Context, Session, string) (LocalChangeSet, error) {
			return LocalChangeSet{Base: "main", MergeBase: "base", Files: []File{{Path: "change.go", Before: &before, After: &after}}}, nil
		},
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) { return delivery.Event, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	agent := newTestAgent(t, s, "a")
	submit := func(id string) Verdict {
		t.Helper()
		verdict, err := s.Submit(t.Context(), agent, Proposal{RequestID: id, Title: id, Kind: "markdown", Markdown: "# " + id + "\n"})
		if err != nil {
			t.Fatal(err)
		}
		return verdict
	}
	finished, recent, undelivered := submit("finished"), submit("recent"), submit("undelivered")
	note := []Comment{{Body: "Please revise."}}
	if _, err := s.Decide(t.Context(), undelivered.ID, Decision{Revision: undelivered.Revision, Action: "feedback", Comments: note}); err != nil {
		t.Fatal(err)
	}
	pending, err := s.SubmitLocalChange(t.Context(), agent, LocalChangeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	month := 30 * 24 * time.Hour
	for _, id := range []string{finished.ID, undelivered.ID, pending.ID} {
		ageReview(t, s, id, month)
	}
	ageReview(t, s, recent.ID, time.Hour)

	removed, err := s.PruneHistory(t.Context(), time.Now())
	if err != nil || removed != 1 {
		t.Fatalf("pruned %d reviews: %v", removed, err)
	}
	if _, err := s.Review(finished.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired review is still readable: %v", err)
	}
	for _, id := range []string{recent.ID, undelivered.ID, pending.ID} {
		if _, err := s.Review(id); err != nil {
			t.Fatalf("retained review %s is gone: %v", id, err)
		}
	}
	inbox, err := s.Inbox()
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(inbox.Reviews, func(item Summary) bool { return item.ID == finished.ID }) {
		t.Fatal("expired review is still listed")
	}
	replay := submit("finished")
	if replay.ID == finished.ID {
		t.Fatal("a pruned request ID still replays the removed review")
	}

	claimed, err := s.ClaimFeedback(t.Context(), agent, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AckFeedback(agent, claimed.ID, deliveryAcknowledged); err != nil {
		t.Fatal(err)
	}
	if removed, err := s.PruneHistory(t.Context(), time.Now().Add(month)); err != nil || removed != 3 {
		t.Fatalf("second prune removed %d reviews: %v", removed, err)
	}
	if _, err := s.Review(pending.ID); err != nil {
		t.Fatalf("pending local change was pruned: %v", err)
	}
}

func TestOpenServiceBuildsIndexesForExistingHistory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	ops := Operations{AuthorizeRoot: filepath.Abs}
	s, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	agent := newTestAgent(t, s, "a")
	plan, err := s.Submit(t.Context(), agent, Proposal{RequestID: "plan", Title: "Plan", Kind: "markdown", Markdown: "# Plan\n"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		for _, name := range [][]byte{reviewSummaries, activeReviews, openDeliveries} {
			if err := tx.DeleteBucket(name); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	inbox, err := reopened.Inbox()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(inbox.Reviews, func(item Summary) bool { return item.ID == plan.ID && item.Title == "Plan" }) {
		t.Fatalf("upgraded store lost its history: %+v", inbox.Reviews)
	}
}
