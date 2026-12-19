package review

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestNonBlockingEditStagesRunInOrderBeforeRelease(t *testing.T) {
	linting, checkLSP := make(chan struct{}), make(chan struct{})
	finishLint, finishLSP := make(chan struct{}), make(chan struct{})
	turns := make(chan ReviewerTurn, 1)
	s := newReviewerTestService(t, Operations{
		DefaultMode: NonBlocking,
		Check: func(ctx context.Context, _ Session, _ Review) ([]Finding, error) {
			close(linting)
			select {
			case <-finishLint:
				return nil, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		CheckLSP: func(ctx context.Context, _ Session, _ Review) ([]Finding, error) {
			close(checkLSP)
			select {
			case <-finishLSP:
				return []Finding{{Linter: "gopls", Message: "language-server warning"}}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		ReviewerProfiles: func(string) []ReviewerProfile {
			return []ReviewerProfile{{Name: "adversarial", Harness: "codex"}}
		},
		RunReviewerTurn: func(ctx context.Context, turn ReviewerTurn) error {
			turns <- turn
			<-ctx.Done()
			return ctx.Err()
		},
	})
	agent := newTestAgent(t, s, "a")
	if err := s.setReviewerSelection(t.Context(), agent.ID, reviewerSelection{Name: "adversarial", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	submitted := submitAsync(t.Context(), s, agent, testProposal())
	<-linting
	if item := awaitReview(t, s, agent.ID, Linting); item.CheckStage != editStageLint {
		t.Fatalf("lint stage was missing from the Inbox: %+v", item)
	}
	close(finishLint)
	<-checkLSP
	if item := awaitReview(t, s, agent.ID, Linting); item.CheckStage != editStageLSP {
		t.Fatalf("language-server stage was missing from the Inbox: %+v", item)
	}
	select {
	case turn := <-turns:
		t.Fatalf("AI review started before the language-server stage finished: %s", turn.AssignmentID)
	default:
	}
	close(finishLSP)
	turn := receiveReviewerTurn(t, turns)
	item := awaitReview(t, s, agent.ID, Pending)
	if item.CheckStage != editStageReview || !item.AgentReviewPending || !strings.Contains(turn.Prompt, "language-server warning") {
		t.Fatalf("reviewer stage did not receive completed checks: %+v", item)
	}
	select {
	case result := <-submitted:
		t.Fatalf("the write released while the reviewer was running: %+v", result)
	default:
	}
	if err := s.submitReviewerVerdict(t.Context(), turn.Token, ReviewerVerdictInput{AssignmentID: turn.AssignmentID, Decision: Approved}); err != nil {
		t.Fatal(err)
	}
	if result := <-submitted; result.err != nil || !result.verdict.Released {
		t.Fatalf("non-blocking edit did not release after the pipeline passed: %+v", result)
	}
}

func TestCheckFailuresAreReturnedBeforeReviewerStarts(t *testing.T) {
	for _, stage := range []string{editStageLint, editStageLSP} {
		for _, mode := range []string{Blocking, NonBlocking} {
			t.Run(stage+"/"+mode, func(t *testing.T) {
				checkRan := false
				finding := []Finding{{Linter: "fixture", Message: "required check failure", Path: "one.go", Blocking: true}}
				s := newReviewerTestService(t, Operations{
					DefaultMode: mode,
					Check: func(context.Context, Session, Review) ([]Finding, error) {
						if stage == editStageLint {
							return finding, nil
						}
						return nil, nil
					},
					CheckLSP: func(context.Context, Session, Review) ([]Finding, error) {
						checkRan = true
						return finding, nil
					},
					ReviewerProfiles: func(string) []ReviewerProfile {
						return []ReviewerProfile{{Name: "adversarial", Harness: "codex"}}
					},
					RunReviewerTurn: func(context.Context, ReviewerTurn) error {
						t.Error("a reviewer started after required checks failed")
						return nil
					},
				})
				agent := newTestAgent(t, s, "a")
				if err := s.setReviewerSelection(t.Context(), agent.ID, reviewerSelection{Name: "adversarial", Enabled: true}); err != nil {
					t.Fatal(err)
				}
				verdict, err := s.Submit(t.Context(), agent, testProposal())
				if err != nil || verdict.Released || verdict.Status != Denied || verdict.FeedbackID == "" {
					t.Fatalf("required failure was not returned to the coding agent: %+v, %v", verdict, err)
				}
				item, err := s.Review(verdict.ID)
				if err != nil || len(item.AgentReviews) != 1 || item.AgentReviews[0].Status != reviewerSkipped ||
					item.AgentReviews[0].Turns != 0 || item.CheckStage != "" || checkRan != (stage == editStageLSP) {
					t.Fatalf("failed stage did not stop later stages: %+v, %v", item.Summary, err)
				}
			})
		}
	}
}

func TestNonBlockingEditReleasesWhenReviewerExhaustsItsTurns(t *testing.T) {
	s := newReviewerTestService(t, Operations{
		DefaultMode: NonBlocking,
		ReviewerProfiles: func(string) []ReviewerProfile {
			return []ReviewerProfile{{Name: "adversarial", Harness: "codex", MaxTurns: 1}}
		},
		RunReviewerTurn: func(context.Context, ReviewerTurn) error { return nil },
	})
	agent := newTestAgent(t, s, "a")
	if err := s.setReviewerSelection(t.Context(), agent.ID, reviewerSelection{Name: "adversarial", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	verdict, err := s.Submit(t.Context(), agent, testProposal())
	if err != nil || !verdict.Released {
		t.Fatalf("a skipped reviewer did not settle the pre-write pipeline: %+v, %v", verdict, err)
	}
	item, err := s.Review(verdict.ID)
	if err != nil || len(item.AgentReviews) != 1 || item.AgentReviews[0].Status != reviewerSkipped || item.CheckStage != "" {
		t.Fatalf("the skipped reviewer was missing from the completed review: %+v, %v", item.Summary, err)
	}
}

func TestReviewerEvidenceKeepsTurnFindingsAndUsesDiffs(t *testing.T) {
	before := "unchanged line outside the patch\nsecond\nthird\nfourth\nbefore\nlast\n"
	after := "unchanged line outside the patch\nsecond\nthird\nfourth\nafter\nlast\n"
	note := Comment{Path: "one.go", Side: "new", Line: 5, Body: "This change preserves the existing retry contract."}
	item := storedReview{
		Review: Review{
			Files:       []File{{Path: "one.go", Before: &before, After: &after}},
			Annotations: []Annotation{{Author: "agent", Comment: note}, {Author: "human", Comment: Comment{Body: "Human note."}}},
		},
		ReviewerBatch: &reviewerBatch{TurnFindings: []Finding{{Linter: "fixture", Message: "legacy diagnostic", Blocking: true}}},
	}
	markAgentReviewReady(&item)
	item.Annotations[0].Body = "Edited after reviewers started."
	item.Annotations = append(item.Annotations, Annotation{Author: "agent", Comment: Comment{Body: "Added after reviewers started."}})
	path, _, err := writeReviewerEvidence(t.Context(), item)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(path) }()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var evidence struct {
		Files        []reviewerFileDiff `json:"files"`
		Findings     []Finding          `json:"findings"`
		TurnFindings []Finding          `json:"liveTurnLintFindings"`
		AuthorNotes  []Comment          `json:"authorNotes"`
	}
	if err := json.Unmarshal(raw, &evidence); err != nil {
		t.Fatal(err)
	}
	if len(evidence.Findings) != 0 || len(evidence.TurnFindings) != 1 || evidence.TurnFindings[0].Message != "legacy diagnostic" {
		t.Fatalf("the evidence lost existing turn diagnostics: %+v", evidence)
	}
	if len(evidence.AuthorNotes) != 1 || evidence.AuthorNotes[0] != note {
		t.Fatalf("the reviewer did not receive the frozen author notes: %+v", evidence.AuthorNotes)
	}
	if len(evidence.Files) != 1 || !strings.Contains(evidence.Files[0].Diff, "-before\n+after") ||
		strings.Contains(evidence.Files[0].Diff, "unchanged line outside the patch") {
		t.Fatalf("the reviewer did not receive a bounded unified diff: %+v", evidence.Files)
	}
}
