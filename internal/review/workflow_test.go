package review

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

type submission struct {
	verdict Verdict
	err     error
}

func submitAsync(ctx context.Context, s *Service, agent Session, proposal Proposal) <-chan submission {
	done := make(chan submission, 1)
	go func() {
		v, err := s.Submit(ctx, agent, proposal)
		done <- submission{v, err}
	}()
	return done
}

func awaitReview(t *testing.T, s *Service, sessionID, status string) Summary {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		changed := s.Changed()
		inbox, err := s.Inbox()
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range inbox.Reviews {
			if item.SessionID == sessionID && item.Status == status {
				return item
			}
		}
		select {
		case <-changed:
		case <-timeout:
			t.Fatalf("session %s did not reach %s: %+v", sessionID, status, inbox.Reviews)
		}
	}
}

func newTestAgent(t *testing.T, s *Service, character string) Session {
	t.Helper()
	token := strings.Repeat(character, 32)
	data := Registration{Agent: "test", Name: character, NativeID: character, Root: "/project", Capabilities: []string{"wake"}}
	created, err := s.Register(token, data)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Register(token, data)
	if err != nil || again.ID != created.ID || created.Root != "" || created.Credential != "" {
		t.Fatalf("inconsistent registration: %+v %+v %v", created, again, err)
	}
	agent, err := s.Agent(token)
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

func testProposal() Proposal {
	before, after := "before\n", "after\n"
	return Proposal{RequestID: "request", Title: "Update two files", Kind: "edit",
		Files: []File{{Path: "one.go", Before: &before, After: &after}, {Path: "two.go", After: &after}}}
}

func TestReviewDecisionsAndDeliveryRecovery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	ops := Operations{
		AuthorizeRoot: func(path string) (string, error) { return path, nil },
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			return delivery.Event + " " + delivery.ID, nil
		},
	}
	s, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	a := newTestAgent(t, s, "a")
	b := newTestAgent(t, s, "b")
	proposal := testProposal()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	attributed := proposal
	attributed.Subagent = "  Katherine  "
	first := submitAsync(ctx, s, a, attributed)
	second := submitAsync(ctx, s, b, proposal)
	one, two := awaitReview(t, s, a.ID, Pending), awaitReview(t, s, b.ID, Pending)
	if one.ID == two.ID || one.Revision != two.Revision {
		t.Fatalf("incorrect proposal identity: %+v %+v", one, two)
	}
	detail, err := s.Review(one.ID)
	if err != nil || one.Subagent != "Katherine" || detail.Subagent != one.Subagent || two.Subagent != "" {
		t.Fatalf("wrong subagent attribution: %q, %q, %q (%v)", one.Subagent, detail.Subagent, two.Subagent, err)
	}
	replay, err := s.Submit(ctx, a, proposal)
	if err != nil || replay.ID != one.ID || replay.Released {
		t.Fatalf("unexpected replay: %+v %v", replay, err)
	}
	mutated := proposal
	mutated.Title = "different"
	if _, err := s.Submit(ctx, a, mutated); !errors.Is(err, ErrConflict) {
		t.Fatalf("mismatched replay: %v", err)
	}
	note := Comment{Path: "two.go", Side: "new", Line: 1, Body: "a note"}
	decision := Decision{Revision: one.Revision, Action: "approve", Comments: []Comment{note}}
	decisions := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := s.Decide(ctx, one.ID, decision)
			decisions <- err
		}()
	}
	winner, loser := <-decisions, <-decisions
	if winner != nil {
		winner, loser = loser, winner
	}
	if winner != nil || !errors.Is(loser, ErrConflict) {
		t.Fatalf("concurrent decision results: %v, %v", winner, loser)
	}
	result := <-first
	if result.err != nil || !result.verdict.Released || result.verdict.Status != Released {
		t.Fatalf("blocking release: %+v", result)
	}
	if err := s.ReportApply(b, one.ID, one.Revision, true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("wrong session reported application: %v", err)
	}
	if err := s.ReportApply(a, one.ID, one.Revision, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Decide(ctx, two.ID, Decision{Revision: two.Revision, Action: "request_changes",
		Comments: []Comment{{Body: "Keep the original behavior."}}}); err != nil {
		t.Fatal(err)
	}
	denied := <-second
	if denied.err != nil || denied.verdict.Released || denied.verdict.Status != Denied || denied.verdict.FeedbackID == "" {
		t.Fatalf("denial: %+v", denied)
	}
	if _, err := s.ClaimFeedback(ctx, a, denied.verdict.FeedbackID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("wrong session claimed feedback: %v", err)
	}
	claimed, err := s.ClaimFeedback(ctx, a, "")
	if err != nil || !strings.HasPrefix(claimed.Text, "approve_with_notes ") {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	confirmed, _ := s.Review(one.ID)
	if confirmed.Status != Applied || confirmed.DeliveryStatus != deliveryUncertain || len(confirmed.Files) != 2 ||
		len(confirmed.Annotations) != 1 || confirmed.Annotations[0].Author != "human" {
		t.Fatalf("incorrect restart state: %+v", confirmed)
	}
	for range 2 {
		if err := s.AckFeedback(a, claimed.ID, deliveryAcknowledged); err != nil {
			t.Fatal(err)
		}
	}
	s.deliverNext(ctx, func(_ context.Context, agent Session, feedback Feedback) string {
		if agent.ID != b.ID || feedback.ID != denied.verdict.FeedbackID || feedback.Text != "wake "+feedback.ID {
			t.Errorf("incorrect wake: %+v %+v", agent, feedback)
		}
		return deliveryNotified
	})
	feedback, err := s.ClaimFeedback(ctx, b, denied.verdict.FeedbackID)
	if err != nil || !strings.HasPrefix(feedback.Text, "request_changes ") {
		t.Fatalf("reconnect: %+v %v", feedback, err)
	}
}

func TestGateNeverReleasesViolationsFailuresOrStaleBaseline(t *testing.T) {
	for _, tc := range []struct {
		name, mode, want string
		findings         []Finding
		checkErr, stale  bool
	}{
		{name: "blocking lint violation", mode: Blocking, want: Denied, findings: []Finding{{Blocking: true}}},
		{name: "non-blocking lint violation", mode: NonBlocking, want: Denied, findings: []Finding{{Blocking: true}}},
		{name: "tool unavailable", mode: NonBlocking, want: CheckFailed, checkErr: true},
		{name: "stale baseline", mode: NonBlocking, want: Stale, stale: true},
		{name: "non-blocking success", mode: NonBlocking, want: Released},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
				DefaultMode: tc.mode, AuthorizeRoot: filepath.Abs,
				Check: func(context.Context, Session, Review) ([]Finding, error) {
					if tc.checkErr {
						return nil, errors.New("check failed")
					}
					return tc.findings, nil
				},
				Baseline: func(Session, Review) error {
					if tc.stale {
						return errors.New("baseline changed")
					}
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			a := newTestAgent(t, s, "a")
			result, err := s.Submit(t.Context(), a, testProposal())
			if err != nil || result.Status != tc.want || result.Released != (tc.want == Released) {
				t.Fatalf("incorrect release: %+v %v", result, err)
			}
		})
	}
}

func TestEditQuestionEndsHookAndPreservesPendingReview(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs,
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			return delivery.Event + ": " + delivery.Comments[0].Body, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	owner := newTestAgent(t, s, "a")
	wrongOwner := newTestAgent(t, s, "b")
	proposal := testProposal()
	proposal.ReserveFeedback = true
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	reply := submitAsync(ctx, s, owner, proposal)
	pending := awaitReview(t, s, owner.ID, Pending)
	result, err := s.Decide(ctx, pending.ID, Decision{
		Revision: pending.Revision, Action: "ask_agent", Comments: []Comment{{Body: "Why this approach?"}},
	})
	if err != nil || result.Status != Pending || !result.Detached || len(result.Annotations) != 1 {
		t.Fatalf("question changed review decision: %+v (%v)", result, err)
	}
	select {
	case submitted := <-reply:
		verdict := submitted.verdict
		if submitted.err != nil || verdict.Released || verdict.Status != Pending || verdict.FeedbackID == "" {
			t.Fatalf("question released the patch or lost feedback: %+v", submitted)
		}
		if _, err := s.ClaimFeedback(ctx, wrongOwner, verdict.FeedbackID); !errors.Is(err, ErrForbidden) {
			t.Fatalf("unrelated session could claim the question: %v", err)
		}
		feedback, err := s.ClaimFeedback(ctx, owner, verdict.FeedbackID)
		if err != nil || feedback.Text != "edit_question: Why this approach?" {
			t.Fatalf("edit hook did not receive the question: %+v (%v)", feedback, err)
		}
	case <-ctx.Done():
		t.Fatal("question did not release the waiting hook")
	}
	approval, err := s.Decide(ctx, pending.ID, Decision{Revision: pending.Revision, Action: "approve"})
	if err != nil || approval.Status != Approved {
		t.Fatalf("could not approve after the question: %+v (%v)", approval, err)
	}
}

func TestAsynchronousMarkdownAnnotations(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	a := newTestAgent(t, s, "a")
	doc, err := s.Submit(t.Context(), a, Proposal{RequestID: "markdown", Kind: "markdown", Title: "Plan",
		Markdown: "# Plan\n", Comments: []Comment{{Path: "document.md", Side: "new", Line: 1, Body: "Check this"}}})
	if err != nil || doc.Status != Open || doc.Released {
		t.Fatalf("annotation blocked or changed permissions: %+v %v", doc, err)
	}
	updated, err := s.Decide(t.Context(), doc.ID, Decision{Revision: doc.Revision, Action: "feedback", Comments: []Comment{{Body: "Reviewed"}}})
	if err != nil || updated.Status != Open || len(updated.Annotations) != 2 ||
		updated.Annotations[0].Author != "agent" || updated.Annotations[1].Author != "human" {
		t.Fatalf("annotation feedback: %+v %v", updated, err)
	}
}

func TestWakeKeepsInvalidTemplatesPendingAndRecordsAnUnavailableSession(t *testing.T) {
	renderFails := true
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs,
		Render: func(_ Session, _ Review, item Delivery) (string, error) {
			if renderFails {
				return "", errors.New("template missing")
			}
			if item.Event == "wake" {
				return "wake: " + item.Rendered, nil
			}
			return "operator template feedback", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	session := newTestAgent(t, s, "a")
	item, err := s.Submit(t.Context(), session, Proposal{RequestID: "note", Kind: "markdown", Title: "Note", Markdown: "# Note"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Decide(t.Context(), item.ID, Decision{Revision: item.Revision, Action: "feedback", Comments: []Comment{{Body: "review"}}})
	if err != nil {
		t.Fatal(err)
	}
	s.deliverNext(t.Context(), func(context.Context, Session, Feedback) string {
		t.Fatal("wake skipped a missing event template")
		return deliveryFailed
	})
	if current, _ := s.Review(item.ID); current.DeliveryStatus != deliveryPending {
		t.Fatalf("missing template changed delivery: %+v", current)
	}
	renderFails = false
	for range 6 {
		var record Delivery
		err = s.db.Update(func(tx *bolt.Tx) error {
			if err := each(tx, deliveries, func(value Delivery) error {
				record = value
				return nil
			}); err != nil {
				return err
			}
			record.ClaimedAt = time.Time{}
			return put(tx, deliveries, record.ID, record)
		})
		if err != nil {
			t.Fatal(err)
		}
		s.deliverNext(t.Context(), func(_ context.Context, agent Session, feedback Feedback) string {
			if agent.ID != session.ID || feedback.ID != record.ID || feedback.Text != "wake: operator template feedback" {
				t.Errorf("unexpected wake: %+v", feedback)
			}
			return deliveryPending
		})
	}
	if current, _ := s.Review(item.ID); current.DeliveryStatus != deliveryFailed {
		t.Fatalf("permanently unavailable session: %+v", current)
	}
}
