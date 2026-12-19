package review

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newReviewerTestService(t *testing.T, ops Operations) *Service {
	t.Helper()
	ops.AuthorizeRoot = filepath.Abs
	s, err := OpenService(filepath.Join(t.TempDir(), "reviews"), ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func receiveReviewerTurn(t *testing.T, turns <-chan ReviewerTurn) ReviewerTurn {
	t.Helper()
	select {
	case turn := <-turns:
		return turn
	case <-time.After(5 * time.Second):
		t.Fatal("agent reviewer never started")
		return ReviewerTurn{}
	}
}

func waitForReviewerResults(t *testing.T, s *Service, id string) Review {
	t.Helper()
	timer := time.After(5 * time.Second)
	for {
		changed := s.Changed()
		item, err := s.Review(id)
		if err != nil {
			t.Fatal(err)
		}
		complete := len(item.AgentReviews) != 0
		for _, result := range item.AgentReviews {
			complete = complete && !result.pending()
		}
		if complete {
			return item
		}
		select {
		case <-changed:
		case <-timer:
			t.Fatalf("agent reviews did not finish: %+v", item.AgentReviews)
		}
	}
}

func postReviewerVerdict(s *Service, token string, input ReviewerVerdictInput) int {
	data, _ := json.Marshal(input)
	request := httptest.NewRequest(http.MethodPost, "/reviewer/v1/verdict", strings.NewReader(string(data)))
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	s.AgentAPI().ServeHTTP(response, request)
	return response.Code
}

func TestReviewerDefaultsInitializeOnlyNewNativeThreads(t *testing.T) {
	db := filepath.Join(t.TempDir(), "reviews")
	firstRoot, secondRoot := t.TempDir(), t.TempDir()
	var s *Service
	closeBroker := func() {
		t.Helper()
		if s != nil {
			err := s.Close()
			s = nil
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(closeBroker)
	open := func(enabled bool) {
		t.Helper()
		closeBroker()
		var err error
		s, err = OpenService(db, Operations{
			AuthorizeRoot:      filepath.Abs,
			AuthenticateNative: func(Session) bool { return true },
			ReviewerProfiles: func(string) []ReviewerProfile {
				return []ReviewerProfile{{Name: "default-on", Harness: "codex", EnabledByDefault: enabled}}
			},
			RunReviewerTurn: func(context.Context, ReviewerTurn) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	register := func(token, thread, root string) Session {
		t.Helper()
		session, err := s.Register(strings.Repeat(token, 32), Registration{
			Agent: "codex", Name: thread, NativeID: thread, Root: root,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.StartSession(t.Context(), session.ID); err != nil {
			t.Fatal(err)
		}
		return session
	}
	check := func(id string, want bool) {
		t.Helper()
		inbox, err := s.Inbox()
		if err != nil {
			t.Fatal(err)
		}
		if primary := inbox.SessionAliases[id]; primary != "" {
			id = primary
		}
		for _, session := range inbox.Sessions {
			if session.ID != id {
				continue
			}
			if len(session.AgentReviewers) != 1 || session.AgentReviewers[0].Enabled != want {
				t.Fatalf("chat %s reviewers %+v, want enabled=%v", session.Name, session.AgentReviewers, want)
			}
			return
		}
		t.Fatal("chat is missing from the Inbox")
	}

	open(false)
	existing := register("a", "existing", firstRoot)
	check(existing.ID, false)

	open(true)
	check(register("a", "existing", firstRoot).ID, false)
	check(register("b", "existing", secondRoot).ID, false)

	session := register("c", "new", firstRoot)
	check(session.ID, true)
	if err := s.setReviewerSelection(t.Context(), session.ID, reviewerSelection{Name: "default-on", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	check(register("d", "new", secondRoot).ID, false)

	open(true)
	check(register("c", "new", firstRoot).ID, false)
}

func TestAgentReviewersHoldBlockingDecisionAndScopeVerdicts(t *testing.T) {
	turns := make(chan ReviewerTurn, 2)
	s := newReviewerTestService(t, Operations{
		ReviewerProfiles: func(string) []ReviewerProfile {
			return []ReviewerProfile{
				{Name: "adversarial", Harness: "codex", EnabledByDefault: true},
				{Name: "maintainability", Harness: "claude", EnabledByDefault: true},
			}
		},
		Check: func(context.Context, Session, Review) ([]Finding, error) {
			return []Finding{{Path: "one.go", Message: "advisory fixture finding"}}, nil
		},
		RunReviewerTurn: func(ctx context.Context, turn ReviewerTurn) error {
			turns <- turn
			<-ctx.Done()
			return ctx.Err()
		},
	})
	agent := newTestAgent(t, s, "a")
	submitted := submitAsync(t.Context(), s, agent, testProposal())
	item := awaitReview(t, s, agent.ID, Pending)
	if !item.AgentReviewPending || len(item.AgentReviews) != 2 {
		t.Fatalf("pending blocking review did not expose its assignments: %+v", item)
	}
	first, second := receiveReviewerTurn(t, turns), receiveReviewerTurn(t, turns)
	if first.AssignmentID == second.AssignmentID || first.Token == second.Token || first.SessionID != second.SessionID {
		t.Fatalf("assignments did not get independent credentials in the same chat")
	}
	data, err := os.ReadFile(first.EvidencePath)
	if err != nil || !strings.Contains(string(data), "advisory fixture finding") ||
		!strings.Contains(string(data), `-before\n+after\n`) {
		t.Fatalf("frozen review evidence did not include lint and proposed files: %v, %s", err, data)
	}
	decision := Decision{Action: "approve", Revision: item.Revision}
	if _, err := s.Decide(t.Context(), item.ID, decision); !errors.Is(err, errAgentReviewPending) {
		t.Fatalf("human approval bypassed pending reviewers: %v", err)
	}
	if status := postReviewerVerdict(s, second.Token, ReviewerVerdictInput{AssignmentID: first.AssignmentID, Decision: Approved}); status != http.StatusForbidden {
		t.Fatalf("cross-assignment token received status %d", status)
	}
	if status := postReviewerVerdict(s, first.Token, ReviewerVerdictInput{AssignmentID: first.AssignmentID, Decision: Denied}); status != http.StatusBadRequest {
		t.Fatalf("denial with omitted reason received status %d", status)
	}
	if status := postReviewerVerdict(s, first.Token, ReviewerVerdictInput{AssignmentID: first.AssignmentID, Decision: Denied, Reason: "The old branch is still reachable."}); status != http.StatusOK {
		t.Fatalf("valid denial received status %d", status)
	}
	if status := postReviewerVerdict(s, second.Token, ReviewerVerdictInput{AssignmentID: second.AssignmentID, Decision: Approved}); status != http.StatusOK {
		t.Fatalf("approval with omitted reason received status %d", status)
	}
	completed := waitForReviewerResults(t, s, item.ID)
	if completed.AgentReviewPending || completed.Status != Pending {
		t.Fatalf("reviewer verdicts overrode human approval: %+v", completed.Summary)
	}
	if _, err := s.Decide(t.Context(), item.ID, decision); err != nil {
		t.Fatal(err)
	}
	if result := <-submitted; result.err != nil || !result.verdict.Released {
		t.Fatalf("human-approved edit did not release: %+v", result)
	}
	if status := postReviewerVerdict(s, first.Token, ReviewerVerdictInput{AssignmentID: first.AssignmentID, Decision: Approved}); status != http.StatusConflict {
		t.Fatalf("duplicate verdict received status %d", status)
	}
}

func TestNonBlockingAgentReviewerDenialRetainsNotesAndPreventsWrite(t *testing.T) {
	turns := make(chan ReviewerTurn, 2)
	deny := make(chan struct{})
	var s *Service
	s = newReviewerTestService(t, Operations{
		DefaultMode: NonBlocking, AuthenticateNative: func(Session) bool { return true },
		ReviewerProfiles: func(string) []ReviewerProfile {
			return []ReviewerProfile{{Name: "adversarial", Harness: "codex", MaxTurns: 2}}
		},
		RunReviewerTurn: func(ctx context.Context, turn ReviewerTurn) error {
			turns <- turn
			if !strings.Contains(turn.Prompt, "Your last turn ended") {
				return nil
			}
			select {
			case <-deny:
			case <-ctx.Done():
				return ctx.Err()
			}
			return s.submitReviewerVerdict(ctx, turn.Token, ReviewerVerdictInput{AssignmentID: turn.AssignmentID, Decision: Denied, Reason: "Missing coverage."})
		},
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			var text strings.Builder
			for _, c := range delivery.Comments {
				text.WriteString(c.Body + "\n")
			}
			return text.String(), nil
		},
	})
	token := strings.Repeat("c", 32)
	_, err := s.Register(token, Registration{Agent: "codex", Name: "codex", NativeID: "thread", Root: "/project"})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := s.Agent(token)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setReviewerSelection(t.Context(), agent.ID, reviewerSelection{Name: "adversarial", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	submitted := submitAsync(t.Context(), s, agent, testProposal())
	pending := awaitReview(t, s, agent.ID, Pending)
	first, retry := receiveReviewerTurn(t, turns), receiveReviewerTurn(t, turns)
	if first.SessionID != retry.SessionID || first.AssignmentID != retry.AssignmentID || first.Token == retry.Token {
		t.Fatal("reviewer retry did not retain its assignment and rotate the turn credential")
	}
	select {
	case result := <-submitted:
		t.Fatalf("the write released before the reviewer decided: %+v", result)
	default:
	}
	note := Comment{Body: "Also check the empty input case."}
	if err := s.saveHumanDraft(t.Context(), pending.ID, pending.Revision, "note", &note); err != nil {
		t.Fatal(err)
	}
	close(deny)
	result := <-submitted
	if result.err != nil || result.verdict.Released || result.verdict.Status != Denied || result.verdict.FeedbackID == "" {
		t.Fatalf("reviewer denial did not stop the write: %+v", result)
	}
	item := waitForReviewerResults(t, s, pending.ID)
	if item.Status != Denied || len(item.HumanDrafts) != 1 || item.HumanDrafts[0].Comment != note ||
		item.AgentReviews[0].Status != Denied || item.AgentReviews[0].Turns != 2 {
		t.Fatalf("reviewer denial lost the notes or verdict: %+v", item)
	}
	feedback, err := s.ClaimFeedback(t.Context(), agent, result.verdict.FeedbackID)
	if err != nil || !strings.Contains(feedback.Text, "Missing coverage.") || !strings.Contains(feedback.Text, note.Body) {
		t.Fatalf("reviewer and human feedback were not delivered together: %+v, %v", feedback, err)
	}
}

func TestAgentReviewerExhaustionLetsHumanContinue(t *testing.T) {
	s := newReviewerTestService(t, Operations{
		ReviewerProfiles: func(string) []ReviewerProfile {
			return []ReviewerProfile{{Name: "adversarial", Harness: "codex", MaxTurns: 2}}
		},
		RunReviewerTurn: func(context.Context, ReviewerTurn) error { return nil },
	})
	agent := newTestAgent(t, s, "a")
	if err := s.setReviewerSelection(t.Context(), agent.ID, reviewerSelection{Name: "adversarial", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	submitted := submitAsync(t.Context(), s, agent, testProposal())
	item := awaitReview(t, s, agent.ID, Pending)
	completed := waitForReviewerResults(t, s, item.ID)
	if completed.AgentReviewPending || completed.AgentReviews[0].Status != reviewerSkipped ||
		completed.AgentReviews[0].Turns != 2 || !strings.Contains(completed.AgentReviews[0].Reason, "turn limit") {
		t.Fatalf("reviewer exhaustion did not clear the gate: %+v", completed.Summary)
	}
	if _, err := s.Decide(t.Context(), item.ID, Decision{Action: "approve", Revision: item.Revision}); err != nil {
		t.Fatal(err)
	}
	if result := <-submitted; result.err != nil || !result.verdict.Released {
		t.Fatalf("human-approved edit did not release after reviewer skipped: %+v", result)
	}
}

func TestAgentReviewerManualSkipRevokesTheActiveAssignment(t *testing.T) {
	turns := make(chan ReviewerTurn, 1)
	stopped := make(chan struct{}, 1)
	s := newReviewerTestService(t, Operations{
		ReviewerProfiles: func(string) []ReviewerProfile {
			return []ReviewerProfile{{Name: "adversarial", Harness: "codex"}}
		},
		RunReviewerTurn: func(ctx context.Context, turn ReviewerTurn) error {
			turns <- turn
			<-ctx.Done()
			stopped <- struct{}{}
			return ctx.Err()
		},
	})
	agent := newTestAgent(t, s, "a")
	if err := s.setReviewerSelection(t.Context(), agent.ID, reviewerSelection{Name: "adversarial", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	submitted := submitAsync(t.Context(), s, agent, testProposal())
	item := awaitReview(t, s, agent.ID, Pending)
	turn := receiveReviewerTurn(t, turns)
	if err := s.skipAgentReview(t.Context(), item.ID, turn.AssignmentID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("manual skip did not cancel the reviewer turn")
	}
	if status := postReviewerVerdict(s, turn.Token, ReviewerVerdictInput{AssignmentID: turn.AssignmentID, Decision: Approved}); status != http.StatusForbidden {
		t.Fatalf("skipped assignment credential received status %d", status)
	}
	completed := waitForReviewerResults(t, s, item.ID)
	if completed.AgentReviewPending || completed.AgentReviews[0].Status != reviewerSkipped {
		t.Fatalf("manual skip did not clear the review gate: %+v", completed.Summary)
	}
	if _, err := s.Decide(t.Context(), item.ID, Decision{Action: "approve", Revision: item.Revision}); err != nil {
		t.Fatal(err)
	}
	if result := <-submitted; result.err != nil || !result.verdict.Released {
		t.Fatalf("human-approved edit did not release after reviewer skipped: %+v", result)
	}
}
