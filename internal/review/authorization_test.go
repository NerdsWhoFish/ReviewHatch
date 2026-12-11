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

func TestVerifiedNativeRegistrationKeepsLegacyFeedbackSeparate(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "data")
	oldToken, nativeToken := strings.Repeat("o", 32), strings.Repeat("n", 32)
	ops := Operations{
		AuthorizeRoot:      filepath.Abs,
		AuthenticateNative: func(Session) bool { return true },
		Render:             func(Session, Review, Delivery) (string, error) { return "fixture", nil },
		LookupCodexTitle: func(context.Context, Session) (string, error) {
			t.Fatal("looked up an unverified native identity")
			return "", nil
		},
	}
	oldService, err := OpenService(directory, ops)
	if err != nil {
		t.Fatal(err)
	}
	registration := Registration{Agent: "codex", Name: "Fixture", Root: t.TempDir(), NativeID: "native", Capabilities: []string{"wake"}}
	if _, err := oldService.Register(oldToken, registration); err != nil {
		t.Fatal(err)
	}
	old, err := oldService.Agent(oldToken)
	if err != nil {
		t.Fatal(err)
	}
	item, err := oldService.Submit(t.Context(), old, Proposal{RequestID: "note", Kind: "markdown", Title: "Legacy note", Markdown: "# Note"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := oldService.Decide(t.Context(), item.ID, Decision{Revision: item.Revision, Action: "feedback", Comments: []Comment{{Body: "Legacy response"}}}); err != nil {
		t.Fatal(err)
	}
	if err := oldService.Close(); err != nil {
		t.Fatal(err)
	}

	ops.AuthenticateNative = func(session Session) bool { return session.Credential == tokenDigest(nativeToken) }
	s, err := OpenService(directory, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.Register(oldToken, registration); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unverified registration: %v", err)
	}
	if _, err := s.Agent(oldToken); !errors.Is(err, ErrForbidden) {
		t.Fatalf("legacy credential: %v", err)
	}
	verified, err := s.Register(nativeToken, registration)
	if err != nil || verified.ID == old.ID {
		t.Fatalf("native session: %+v, %v", verified, err)
	}
	repeated, err := s.Register(nativeToken, registration)
	if err != nil || verified.ID != repeated.ID {
		t.Fatalf("reconnected session: %+v, %v", repeated, err)
	}
	stored, err := s.Review(item.ID)
	if err != nil || stored.SessionID != old.ID {
		t.Fatalf("moved legacy review: %+v, %v", stored, err)
	}
	s.refreshNativeTitle(t.Context(), old)
	s.deliverNext(t.Context(), func(context.Context, Session, Feedback) string {
		t.Fatal("woke a native session for legacy feedback")
		return deliveryFailed
	})
	if _, err := s.ClaimFeedback(t.Context(), verified, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claimed legacy feedback: %v", err)
	}
}

func TestExcludedEditCannotBeStoredOrReadFromLegacyHistory(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	session := newTestAgent(t, s, "f")
	proposal := testProposal()
	proposal.Files[0].Path = "nested/.env.local"
	if _, err := s.Submit(t.Context(), session, proposal); !errors.Is(err, ErrForbidden) {
		t.Fatalf("excluded intake: %v", err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		if tx.Bucket(reviews).Stats().KeyN != 0 || tx.Bucket(requests).Stats().KeyN != 0 {
			t.Fatal("excluded intake created a stored review")
		}
		return saveReview(tx, storedReview{Review: Review{Summary: Summary{ID: "legacy", Kind: "edit", SessionID: session.ID, Status: Applied, Revision: "r"}, Files: proposal.Files}})
	}); err != nil {
		t.Fatal(err)
	}
	if item, err := s.Review("legacy"); !errors.Is(err, ErrForbidden) || len(item.Files) != 0 {
		t.Fatalf("read excluded legacy review: %v", err)
	}
	if _, err := s.Decide(t.Context(), "legacy", Decision{Revision: "r", Action: "feedback", Comments: []Comment{{Body: "comment"}}}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("decision on excluded history: %v", err)
	}
}

func TestReservedDenialFeedbackGoesToTheWaitingCaller(t *testing.T) {
	ops := Operations{
		AuthorizeRoot: filepath.Abs, DefaultMode: NonBlocking,
		Check:  func(context.Context, Session, Review) ([]Finding, error) { return []Finding{{Blocking: true}}, nil },
		Render: func(Session, Review, Delivery) (string, error) { return "required change", nil },
	}
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	session := newTestAgent(t, s, "d")
	for _, expire := range []bool{false, true} {
		p := testProposal()
		if expire {
			p.RequestID = "retry"
		}
		p.ReserveFeedback = true
		v, err := s.Submit(t.Context(), session, p)
		if err != nil || v.FeedbackID == "" {
			t.Fatalf("denial: %+v %v", v, err)
		}
		s.deliverNext(t.Context(), func(context.Context, Session, Feedback) string {
			t.Fatal("reserved feedback woke another turn")
			return deliveryFailed
		})
		if _, err := s.ClaimFeedback(t.Context(), session, ""); !errors.Is(err, ErrNotFound) {
			t.Fatalf("general claim obtained reserved feedback: %v", err)
		}
		id := v.FeedbackID
		if expire {
			if err := s.db.Update(func(tx *bolt.Tx) error {
				d, err := get[Delivery](tx, deliveries, id)
				if err != nil {
					return err
				}
				d.ReservedUntil = time.Now().Add(-time.Second)
				return put(tx, deliveries, id, d)
			}); err != nil {
				t.Fatal(err)
			}
			id = ""
		}
		feedback, err := s.ClaimFeedback(t.Context(), session, id)
		if err != nil || feedback.ID != v.FeedbackID || feedback.Text != "required change" {
			t.Fatalf("feedback: %+v %v", feedback, err)
		}
	}
}
