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

func TestAgentReviewersHoldBlockingDecisionAndScopeVerdicts(t *testing.T) {
	turns := make(chan ReviewerTurn, 2)
	s := newReviewerTestService(t, Operations{
		ReviewerProfiles: func(string) []ReviewerProfile {
			return []ReviewerProfile{{Name: "adversarial", Harness: "codex"}, {Name: "maintainability", Harness: "claude"}}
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
	for _, name := range []string{"adversarial", "maintainability"} {
		if err := s.setReviewerSelection(t.Context(), agent.ID, reviewerSelection{Name: name, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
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
		!strings.Contains(string(data), `"beforeLines": [`) || !strings.Contains(string(data), `"before\n"`) {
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

func TestNonBlockingAgentReviewerWaitsForApplyAndTurnLint(t *testing.T) {
	turns := make(chan ReviewerTurn, 2)
	var s *Service
	s = newReviewerTestService(t, Operations{
		DefaultMode: NonBlocking, AuthenticateNative: func(Session) bool { return true },
		CaptureDeferredEdit: func(context.Context, Session, Review) error { return nil },
		CheckTurn:           func(context.Context, Session, map[string][]string) ([]Finding, error) { return nil, nil },
		ReviewerProfiles: func(string) []ReviewerProfile {
			return []ReviewerProfile{{Name: "adversarial", Harness: "codex", MaxTurns: 2}}
		},
		RunReviewerTurn: func(ctx context.Context, turn ReviewerTurn) error {
			turns <- turn
			if !strings.Contains(turn.Prompt, "Your last turn ended") {
				return nil
			}
			return s.submitReviewerVerdict(ctx, turn.Token, ReviewerVerdictInput{AssignmentID: turn.AssignmentID, Decision: Denied, Reason: "Missing coverage."})
		},
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			return delivery.Comments[0].Body, nil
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
	proposal := testProposal()
	proposal.DeferLint = true
	verdict, err := s.Submit(t.Context(), agent, proposal)
	if err != nil || !verdict.Released {
		t.Fatalf("non-blocking edit did not release: %+v, %v", verdict, err)
	}
	if err := s.ReportApply(agent, verdict.ID, verdict.Revision, true); err != nil {
		t.Fatal(err)
	}
	if err := s.dispatchReadyReviewers(); err != nil {
		t.Fatal(err)
	}
	if item, err := s.Review(verdict.ID); err != nil || item.AgentReviews[0].Status != reviewerQueued || item.AgentReviewPending {
		t.Fatalf("reviewer started before normal turn lint: %+v, %v", item, err)
	}
	if lint, err := s.checkTurnLint(t.Context(), agent, true); err != nil || lint.Blocked {
		t.Fatalf("normal turn lint did not finish: %+v, %v", lint, err)
	}
	first, retry := receiveReviewerTurn(t, turns), receiveReviewerTurn(t, turns)
	if first.SessionID != retry.SessionID || first.AssignmentID != retry.AssignmentID || first.Token == retry.Token {
		t.Fatal("reviewer retry did not retain its assignment and rotate the turn credential")
	}
	item := waitForReviewerResults(t, s, verdict.ID)
	if item.Status != Applied || item.AgentReviews[0].Status != Denied || item.AgentReviews[0].Turns != 2 {
		t.Fatalf("non-blocking edit was not applied with an asynchronous reviewer denial: %+v", item)
	}
	feedback, err := s.ClaimFeedback(t.Context(), agent, "")
	if err != nil || !strings.Contains(feedback.Text, "Missing coverage.") {
		t.Fatalf("reviewer feedback was not delivered to the originating chat: %+v, %v", feedback, err)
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
