package review

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestDetachedApprovalNotesCarryToExactRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data")
	ops := Operations{AuthorizeRoot: filepath.Abs}
	s, err := OpenService(path, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	owner := newTestAgent(t, s, "a")
	other := newTestAgent(t, s, "b")

	proposal := testProposal()
	proposal.Files[0].Before = new("before\nsecond line\n")
	agentNote := Comment{Path: "two.go", Side: "new", Line: 1, Body: "Context for the addition"}
	reviewerNote := Comment{Path: "one.go", Side: "old", Line: 1, EndLine: 2, Body: "Keep this explanation"}
	proposal.Comments = []Comment{agentNote}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	submitted := submitAsync(ctx, s, owner, proposal)
	original := awaitReview(t, s, owner.ID, Pending)
	cancel()
	if result := <-submitted; !errors.Is(result.err, context.Canceled) || result.verdict.Released {
		t.Fatalf("detached review released a write: %+v", result)
	}
	decided, err := s.Decide(t.Context(), original.ID, Decision{
		Revision: original.Revision, Action: "approve", Comments: []Comment{reviewerNote},
	})
	if err != nil || decided.Status != Approved {
		t.Fatalf("could not approve detached review: %v (status %s)", err, decided.Status)
	}

	// Reopen as if the review was saved before the detached approval index existed.
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(detachedApprovals) }); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenService(path, ops)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened

	for _, test := range []struct {
		name    string
		session Session
		mutate  func(*Proposal)
	}{
		{name: "another session", session: other, mutate: func(*Proposal) {}},
		{name: "changed baseline", session: owner, mutate: func(p *Proposal) { p.Files[0].Before = new("changed baseline\n") }},
		{name: "changed result", session: owner, mutate: func(p *Proposal) { p.Files[0].After = new("changed result\n") }},
		{name: "changed scope", session: owner, mutate: func(p *Proposal) { p.Scope = "/other" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := proposal
			input.RequestID, input.Comments = test.name, nil
			input.Files = slices.Clone(proposal.Files)
			test.mutate(&input)
			item, _, err := s.begin(t.Context(), test.session, input)
			if err != nil || len(item.Annotations) != 0 {
				t.Fatalf("notes leaked to a different edit: %v (annotations %d)", err, len(item.Annotations))
			}
			s.endWait(t.Context(), item.ID)
		})
	}

	proposal.RequestID = "fresh request"
	slices.Reverse(proposal.Files)
	ctx, cancel = context.WithCancel(t.Context())
	t.Cleanup(cancel)
	submitted = submitAsync(ctx, s, owner, proposal)
	fresh := awaitReview(t, s, owner.ID, Pending)
	item, err := s.Review(fresh.ID)
	if err != nil || fresh.ID == original.ID || fresh.Detached || len(item.Annotations) != 2 {
		t.Fatalf("expected two notes in a fresh pending review: %v (annotations %d)", err, len(item.Annotations))
	}
	if item.Annotations[0].Author != "agent" || item.Annotations[0].Comment != agentNote ||
		item.Annotations[1].Author != "human" || item.Annotations[1].Comment != reviewerNote ||
		item.Annotations[1].ID == decided.Annotations[1].ID {
		t.Fatalf("retry lost annotation authorship, anchors, or fresh identities: %+v", item.Annotations)
	}
	if _, err := s.Decide(t.Context(), fresh.ID, Decision{Revision: fresh.Revision, Action: "approve"}); err != nil {
		t.Fatal(err)
	}
	if result := <-submitted; result.err != nil || !result.verdict.Released {
		t.Fatalf("fresh approval did not allow the retry: %+v", result)
	}
}
