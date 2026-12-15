package review

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func TestDetachedReviewPreservesDecisionAndRoutesFeedback(t *testing.T) {
	for _, test := range []struct {
		action, status, event string
	}{
		{"approve", Approved, "approve_with_notes"},
		{"request_changes", Denied, "request_changes"},
	} {
		t.Run(test.action, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			ops := Operations{AuthorizeRoot: filepath.Abs}
			note := Comment{Path: "two.go", Side: "new", Line: 1, Body: "Check this change"}
			ops.Render = func(_ Session, item Review, delivery Delivery) (string, error) {
				if !item.Detached || delivery.Event != test.event || len(delivery.Comments) != 1 || delivery.Comments[0] != note {
					t.Errorf("unexpected feedback: %+v", delivery)
				}
				return delivery.Event, nil
			}
			s, err := OpenService(dir, ops)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			owner, other := newTestAgent(t, s, "a"), newTestAgent(t, s, "b")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			waiting := submitAsync(ctx, s, owner, testProposal())
			item := awaitReview(t, s, owner.ID, Pending)
			cancel()
			if result := <-waiting; !errors.Is(result.err, context.Canceled) || result.verdict.Released {
				t.Fatalf("cancelled caller got a reply: %+v", result)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenService(dir, ops)
			if err != nil {
				t.Fatal(err)
			}
			s = reopened
			pending := awaitReview(t, s, owner.ID, Pending)
			if pending.ID != item.ID || pending.Revision != item.Revision || !pending.Detached {
				t.Fatalf("review changed identity or lost detached state: %+v", pending)
			}
			decision := Decision{Action: test.action, Revision: item.Revision, Comments: []Comment{note}}
			decided, err := s.Decide(t.Context(), item.ID, decision)
			if err != nil || !decided.Detached || decided.Status != test.status || len(decided.Annotations) != 1 {
				t.Fatalf("late decision: %s (detached %t), %v", decided.Status, decided.Detached, err)
			}
			if _, err := s.Decide(t.Context(), item.ID, decision); !errors.Is(err, ErrConflict) {
				t.Fatalf("repeated decision: %v", err)
			}
			if _, err := s.ClaimFeedback(t.Context(), other, ""); !errors.Is(err, ErrNotFound) {
				t.Fatalf("unrelated agent saw feedback: %v", err)
			}
			if feedback, err := s.ClaimFeedback(t.Context(), owner, ""); err != nil || feedback.Text != test.event {
				t.Fatalf("owner feedback: %+v, %v", feedback, err)
			}
			if replay, err := s.Submit(t.Context(), owner, testProposal()); err != nil || replay.Released || replay.ID != item.ID || replay.Status != test.status {
				t.Fatalf("replay: %+v, %v", replay, err)
			}
			if err := s.ReportApply(owner, item.ID, item.Revision, true); !errors.Is(err, ErrConflict) {
				t.Fatalf("detached decision authorized an apply receipt: %v", err)
			}
		})
	}
}

func TestDetachedApprovalRacesAndRecovery(t *testing.T) {
	for _, test := range []struct {
		name                                     string
		cancelBeforeDecision, restart, withNotes bool
	}{
		{name: "cancelled waiter still registered", cancelBeforeDecision: true},
		{name: "approval raced with cancellation"},
		{name: "approval notes queued before cancellation", withNotes: true},
		{name: "server restarted before approval", cancelBeforeDecision: true, restart: true},
		{name: "server restarted after approval", restart: true, withNotes: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "data")
			ops := Operations{AuthorizeRoot: filepath.Abs, Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
				if (len(delivery.Comments) == 1) != test.withNotes {
					t.Error("approval lost its notes")
				}
				return delivery.Event, nil
			}}
			s, err := OpenService(dir, ops)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			owner := newTestAgent(t, s, "a")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			proposal := testProposal()
			item, _, err := s.begin(ctx, owner, proposal)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.check(ctx, owner, item); err != nil {
				t.Fatal(err)
			}
			restart := func() {
				t.Helper()
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				reopened, err := OpenService(dir, ops)
				if err != nil {
					t.Fatal(err)
				}
				s = reopened
			}
			if test.cancelBeforeDecision {
				cancel()
				if test.restart {
					restart()
				}
			}
			decision := Decision{Action: "approve", Revision: item.Revision}
			if test.withNotes {
				decision.Comments = []Comment{{Body: "Check this change"}}
			}
			if _, err := s.Decide(t.Context(), item.ID, decision); err != nil {
				t.Fatal(err)
			}
			cancel()
			if test.restart && !test.cancelBeforeDecision {
				restart()
			} else {
				s.endWait(ctx, item.ID)
			}
			review, err := s.Review(item.ID)
			if err != nil || review.Status != Approved || !review.Detached {
				t.Fatalf("approval after lost waiter: %+v, %v", review.Summary, err)
			}
			if feedback, err := s.ClaimFeedback(t.Context(), owner, ""); err != nil || feedback.Text != "approve_with_notes" {
				t.Fatalf("late feedback: %+v, %v", feedback, err)
			}
			if _, err := s.ClaimFeedback(t.Context(), owner, ""); !errors.Is(err, ErrNotFound) {
				t.Fatalf("duplicate approval feedback: %v", err)
			}
		})
	}
}

func TestDetachedApprovalNoticeDelivery(t *testing.T) {
	for _, test := range []struct {
		name    string
		age     time.Duration
		notes   []Comment
		wake    bool
		expires bool
	}{
		{name: "fresh approval stays available to the hook"},
		{name: "old approval notice expires", age: 6 * time.Minute, expires: true},
		{name: "old approval with a note still wakes the agent", age: 30 * time.Minute, notes: []Comment{{Body: "Check the edge case"}}, wake: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
				AuthorizeRoot: filepath.Abs,
				Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
					if delivery.Event == "wake" {
						return delivery.Rendered, nil
					}
					return delivery.Event, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			owner := newTestAgent(t, s, "a")
			ctx := t.Context()
			item, _, err := s.begin(ctx, owner, testProposal())
			if err != nil {
				t.Fatal(err)
			}
			if err := s.check(ctx, owner, item); err != nil {
				t.Fatal(err)
			}
			s.endWait(ctx, item.ID)
			if _, err := s.Decide(ctx, item.ID, Decision{Action: "approve", Revision: item.Revision, Comments: test.notes}); err != nil {
				t.Fatal(err)
			}
			var stored Delivery
			if err := s.db.Update(func(tx *bolt.Tx) error {
				if err := each(tx, deliveries, func(delivery Delivery) error {
					stored = delivery
					return nil
				}); err != nil {
					return err
				}
				stored.CreatedAt = stored.CreatedAt.Add(-test.age)
				return put(tx, deliveries, stored.ID, stored)
			}); err != nil {
				t.Fatal(err)
			}
			before, err := s.Review(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if test.expires {
				if _, err := s.ClaimFeedback(ctx, owner, stored.ID); !errors.Is(err, ErrConflict) {
					t.Fatalf("direct claim of expired notice: %v", err)
				}
				if _, err := s.ClaimFeedback(ctx, owner, ""); !errors.Is(err, ErrNotFound) {
					t.Fatalf("next claim of expired notice: %v", err)
				}
			}
			woken := false
			s.deliverNext(ctx, func(_ context.Context, session Session, feedback Feedback) string {
				woken = true
				if session.ID != owner.ID || feedback.ID != stored.ID || feedback.Text != "approve_with_notes" {
					t.Errorf("unexpected wake: %+v", feedback)
				}
				return deliveryAcknowledged
			})
			if woken != test.wake {
				t.Fatalf("woken=%t, want %t", woken, test.wake)
			}
			after, err := s.Review(item.ID)
			if err != nil || after.Status != Approved || !after.Detached {
				t.Fatalf("approval changed: %+v (%v)", after.Summary, err)
			}
			switch {
			case test.expires:
				if after.DeliveryStatus != deliveryExpired || !after.UpdatedAt.Equal(before.UpdatedAt) {
					t.Fatalf("expiry changed approval history or missed the notice: %+v", after.Summary)
				}
			case test.wake:
				if after.DeliveryStatus != deliveryAcknowledged {
					t.Fatalf("feedback with a note was not acknowledged: %+v", after.Summary)
				}
			default:
				feedback, err := s.ClaimFeedback(ctx, owner, "")
				if err != nil || feedback.ID != stored.ID || feedback.Text != "approve_with_notes" {
					t.Fatalf("fresh approval was unavailable to the hook: %+v (%v)", feedback, err)
				}
			}
		})
	}
}

func TestInterruptedChecksRemainIneligibleForApproval(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	owner := newTestAgent(t, s, "a")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	item, _, err := s.begin(ctx, owner, testProposal())
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	s.endWait(ctx, item.ID)
	review, err := s.Review(item.ID)
	if err != nil || review.Status != Cancelled || review.Detached {
		t.Fatalf("unclean review after cancellation: %+v, %v", review.Summary, err)
	}
	if _, err := s.Decide(t.Context(), item.ID, Decision{Action: "approve", Revision: item.Revision}); !errors.Is(err, ErrConflict) {
		t.Fatalf("approved without completed checks: %v", err)
	}
}
