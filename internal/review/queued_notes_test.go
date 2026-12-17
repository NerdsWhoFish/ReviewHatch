package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
)

func noteTestOps() Operations {
	return Operations{
		AuthorizeRoot: filepath.Abs,
		AuthenticateNative: func(session Session) bool {
			return session.Credential == tokenDigest(strings.Repeat("n", 32)) ||
				session.Credential == tokenDigest(strings.Repeat("m", 32))
		},
	}
}

func registerNoteSession(t *testing.T, s *Service, kind, token string) Session {
	t.Helper()
	root := t.TempDir()
	if _, err := s.Register(token, Registration{Agent: kind, NativeID: "note-fixture-" + token[:1], Root: root, Name: "Fixture agent"}); err != nil {
		t.Fatal(err)
	}
	session, err := s.Agent(token)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func postNote(s *Service, token string, note QueuedNote) int {
	body, _ := json.Marshal(note)
	req := httptest.NewRequest(http.MethodPost, "/agent/v1/notes", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	out := httptest.NewRecorder()
	s.AgentAPI().ServeHTTP(out, req)
	return out.Code
}

func TestQueuedNotesAreNativeScopedAndAttachBeforeLint(t *testing.T) {
	ops := noteTestOps()
	ops.DefaultMode = NonBlocking
	var s *Service
	var beforeLint Review
	ops.Check = func(_ context.Context, _ Session, item Review) ([]Finding, error) {
		var err error
		beforeLint, err = s.Review(item.ID)
		return nil, err
	}
	var err error
	s, err = OpenService(filepath.Join(t.TempDir(), "data"), ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	token, otherToken, adapterToken := strings.Repeat("n", 32), strings.Repeat("m", 32), strings.Repeat("a", 32)
	session := registerNoteSession(t, s, "codex", token)
	other := registerNoteSession(t, s, "codex", otherToken)
	adapter := registerNoteSession(t, s, "adapter", adapterToken)
	key := strings.Repeat("a", 64)
	comment := Comment{Path: "one.go", Side: "new", Line: 1, Body: "Explain this edit"}
	note := QueuedNote{PatchKey: key, Comment: comment}
	for _, tcase := range []struct {
		token string
		note  QueuedNote
		want  int
	}{
		{"unregistered", note, http.StatusForbidden},
		{adapterToken, note, http.StatusForbidden},
		{token, QueuedNote{PatchKey: strings.ToUpper(key), Comment: comment}, http.StatusBadRequest},
		{token, QueuedNote{PatchKey: key, Comment: Comment{Path: "../outside", Side: "new", Line: 1, Body: "Invalid path"}}, http.StatusBadRequest},
		{token, note, http.StatusOK},
		{token, QueuedNote{PatchKey: key, Comment: Comment{Path: "one.go", Side: "new", Line: 1, Body: "  Explain this edit  "}}, http.StatusOK},
		{token, QueuedNote{PatchKey: key, Comment: Comment{Path: "one.go", Side: "new", Line: 99, Body: "Skip the unmatched anchor"}}, http.StatusOK},
	} {
		if status := postNote(s, tcase.token, tcase.note); status != tcase.want {
			t.Fatalf("queue response = %d, want %d", status, tcase.want)
		}
	}
	if inbox, err := s.Inbox(); err != nil || len(inbox.Sessions) != 0 || len(inbox.Reviews) != 0 {
		t.Fatalf("queuing a note created Inbox activity: %+v (%v)", inbox, err)
	}
	proposal := testProposal()
	proposal.NoteKey = key
	if _, err := s.Submit(t.Context(), adapter, proposal); !errors.Is(err, ErrForbidden) {
		t.Fatalf("an adapter submitted a native note key: %v", err)
	}
	if _, err := s.Submit(t.Context(), other, proposal); err != nil || len(beforeLint.Annotations) != 0 {
		t.Fatalf("note matched another session: %+v (%v)", beforeLint.Annotations, err)
	}
	mismatch := proposal
	mismatch.RequestID, mismatch.NoteKey = "different-patch", strings.Repeat("b", 64)
	if _, err := s.Submit(t.Context(), session, mismatch); err != nil || len(beforeLint.Annotations) != 0 {
		t.Fatalf("note matched a different patch: %+v (%v)", beforeLint.Annotations, err)
	}
	first, err := s.Submit(t.Context(), session, proposal)
	if err != nil || !first.Released || beforeLint.Status != Linting || len(beforeLint.Annotations) != 1 ||
		beforeLint.Annotations[0].Author != "agent" || beforeLint.Annotations[0].Comment != comment {
		t.Fatalf("matching notes did not attach exactly once before lint: %+v, %+v (%v)", first, beforeLint.Annotations, err)
	}
	legacy := proposal
	legacy.NoteKey = ""
	if proposalDigest(legacy) != first.Revision {
		t.Fatal("the note key changed the existing proposal revision")
	}
	note.Comment.Body = "A later queued explanation"
	if status := postNote(s, token, note); status != http.StatusOK {
		t.Fatalf("queue next note: status %d", status)
	}
	if replay, err := s.Submit(t.Context(), session, proposal); err != nil || replay.ID != first.ID || replay.Released {
		t.Fatalf("review replay received a new release: %+v (%v)", replay, err)
	}
	proposal.RequestID = "another-request"
	if _, err := s.Submit(t.Context(), session, proposal); err != nil || len(beforeLint.Annotations) != 1 ||
		beforeLint.Annotations[0].Body != note.Comment.Body {
		t.Fatalf("replay consumed or duplicated the next queued note: %+v (%v)", beforeLint.Annotations, err)
	}
}

func TestQueuedNoteExpiryAndTransactionalConsumption(t *testing.T) {
	ops := noteTestOps()
	ops.DefaultMode = NonBlocking
	dir := filepath.Join(t.TempDir(), "data")
	initial, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = initial.Close() })
	token := strings.Repeat("n", 32)
	session := registerNoteSession(t, initial, "codex", token)
	key := strings.Repeat("a", 64)
	note := QueuedNote{PatchKey: key, Comment: Comment{Body: "Expired explanation"}}
	if status := postNote(initial, token, note); status != http.StatusOK {
		t.Fatalf("queue expiring note: status %d", status)
	}
	note.Comment.Body = "Explanation survives a restart"
	if status := postNote(initial, token, note); status != http.StatusOK {
		t.Fatalf("queue fresh note: status %d", status)
	}
	queueKey := queuedNoteKey(session.ID, key)
	if err := initial.db.Update(func(tx *bolt.Tx) error {
		notes, err := get[[]storedQueuedNote](tx, queuedNotes, queueKey)
		if err != nil {
			return err
		}
		notes[0].ExpiresAt = time.Now().Add(-time.Second)
		return put(tx, queuedNotes, queueKey, notes)
	}); err != nil {
		t.Fatal(err)
	}
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	proposal := testProposal()
	proposal.NoteKey = key
	requestKey := []byte(session.ID + ":" + proposal.RequestID)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		// A bucket at this key makes the final request write fail.
		_, err := tx.Bucket(requests).CreateBucket(requestKey)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(t.Context(), session, proposal); !errors.Is(err, bolterrors.ErrIncompatibleValue) {
		t.Fatalf("transaction did not fail as expected: %v", err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(requests).DeleteBucket(requestKey)
	}); err != nil {
		t.Fatal(err)
	}
	verdict, err := s.Submit(t.Context(), session, proposal)
	if err != nil || !verdict.Released {
		t.Fatalf("retry: %+v (%v)", verdict, err)
	}
	item, err := s.Review(verdict.ID)
	if err != nil || len(item.Annotations) != 1 || item.Annotations[0].Body != note.Comment.Body {
		t.Fatalf("expiry or transaction rollback lost the eligible note: %+v (%v)", item.Annotations, err)
	}
}

func TestQueuedNotesDoNotEnterReviewerFeedback(t *testing.T) {
	for _, tc := range []struct {
		name      string
		action    string
		humanNote string
		event     string
	}{
		{name: "approval with only agent notes", action: "approve"},
		{name: "approval with reviewer notes", action: "approve", humanNote: "Reviewer approval note", event: "approve_with_notes"},
		{name: "denial with reviewer notes", action: "request_changes", humanNote: "Reviewer requests a fix", event: "request_changes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const queued = "Agent annotation must stay in review"
			ops := noteTestOps()
			ops.Render = func(_ Session, _ Review, delivery Delivery) (string, error) {
				if delivery.Event != tc.event {
					t.Errorf("feedback event = %q, want %q", delivery.Event, tc.event)
				}
				if tc.humanNote == "" && len(delivery.Comments) == 0 {
					return delivery.Event + ": ", nil
				}
				if len(delivery.Comments) != 1 || delivery.Comments[0].Body != tc.humanNote {
					t.Errorf("feedback mixed reviewer and agent annotations: %+v", delivery.Comments)
					return "", ErrInvalid
				}
				return delivery.Event + ": " + delivery.Comments[0].Body, nil
			}
			s, err := OpenService(filepath.Join(t.TempDir(), "data"), ops)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			token := strings.Repeat("n", 32)
			session := registerNoteSession(t, s, "codex", token)
			proposal := testProposal()
			proposal.NoteKey = strings.Repeat("c", 64)
			if status := postNote(s, token, QueuedNote{PatchKey: proposal.NoteKey, Comment: Comment{Body: queued}}); status != http.StatusOK {
				t.Fatalf("queue note: status %d", status)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			result := submitAsync(ctx, s, session, proposal)
			pending := awaitReview(t, s, session.ID, Pending)
			if tc.action == "request_changes" {
				_, err := s.Decide(ctx, pending.ID, Decision{Action: tc.action, Revision: pending.Revision})
				if !errors.Is(err, errRequestChangesNeedsNote) {
					t.Fatalf("agent annotations passed the reviewer note requirement: %v", err)
				}
			}
			decision := Decision{Action: tc.action, Revision: pending.Revision}
			if tc.humanNote != "" {
				decision.Comments = []Comment{{Body: tc.humanNote}}
			}
			item, err := s.Decide(ctx, pending.ID, decision)
			if err != nil || len(item.Annotations) == 0 || item.Annotations[0].Body != queued {
				t.Fatalf("queued note missing from the review: %+v (%v)", item.Annotations, err)
			}
			returned := <-result
			data, _ := json.Marshal(returned.verdict)
			if returned.err != nil || bytes.Contains(data, []byte(queued)) {
				t.Fatalf("unexpected verdict returned for queued note: %+v", returned)
			}
			feedback, err := s.ClaimFeedback(ctx, session, returned.verdict.FeedbackID)
			if tc.event == "" {
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("agent notes alone created approval feedback: %+v (%v)", feedback, err)
				}
				return
			}
			if err != nil || feedback.Text != tc.event+": "+tc.humanNote || strings.Contains(feedback.Text, queued) {
				t.Fatalf("unexpected reviewer feedback: %+v (%v)", feedback, err)
			}
		})
	}
}
