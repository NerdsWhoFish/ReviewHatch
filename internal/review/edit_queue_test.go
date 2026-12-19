package review

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestEditQueueHoldsNativeProposalsUntilResume(t *testing.T) {
	for _, host := range []string{"codex", "claude"} {
		t.Run(host, func(t *testing.T) {
			var stages []string
			s := newReviewerTestService(t, Operations{
				DefaultMode: NonBlocking, AuthenticateNative: func(Session) bool { return true },
				Check: func(_ context.Context, _ Session, item Review) ([]Finding, error) {
					stages = append(stages, "lint")
					if len(item.Files) != 2 {
						t.Errorf("lint saw %d files, want two", len(item.Files))
					}
					return nil, nil
				},
				CheckLSP: func(context.Context, Session, Review) ([]Finding, error) {
					stages = append(stages, "lsp")
					return nil, nil
				},
				ApplyHeldEdit: func(context.Context, Session, Review) (Application, error) {
					stages = append(stages, "apply")
					return Application{}, nil
				},
			})
			agent := newQueueAgent(t, s, host)
			queue, err := s.holdEditQueue(t.Context(), agent)
			if err != nil || queue.Status != queueHolding {
				t.Fatalf("hold: %+v, %v", queue, err)
			}
			first, second := testProposal(), testProposal()
			first.RequestID, second.RequestID = "first", "second"
			first.Files, second.Files = first.Files[:1], second.Files[1:]
			for i, proposal := range []Proposal{first, second, first} {
				verdict, err := s.Submit(t.Context(), agent, proposal)
				if err != nil || !verdict.Queued || verdict.Released || verdict.ID != queue.ID || verdict.QueuedEdits != min(i+1, 2) {
					t.Fatalf("queue proposal %d: %+v, %v", i, verdict, err)
				}
			}
			view, err := s.Inbox()
			if err != nil || len(view.Sessions) != 1 || view.Sessions[0].EditQueue == nil ||
				view.Sessions[0].EditQueue.Files != 2 || len(view.Reviews) != 0 || len(stages) != 0 {
				t.Fatalf("queue not held before resume: %+v, stages %v, error %v", view, stages, err)
			}
			verdict, err := s.resumeEditQueue(t.Context(), agent)
			if err != nil || verdict.Status != Applied || verdict.ID != queue.ID || strings.Join(stages, ",") != "lint,lsp,apply" {
				t.Fatalf("resume: %+v, stages %v, error %v", verdict, stages, err)
			}
			if _, err := s.Submit(t.Context(), agent, first); !errors.Is(err, errEditQueueClosed) {
				t.Fatalf("completed edit could be replayed: %v", err)
			}
		})
	}
}

func TestBlockingQueueResumeWaitsForHumanDenial(t *testing.T) {
	var applied atomic.Bool
	s := newReviewerTestService(t, Operations{
		DefaultMode: Blocking, AuthenticateNative: func(Session) bool { return true },
		ApplyHeldEdit: func(context.Context, Session, Review) (Application, error) {
			applied.Store(true)
			return Application{}, nil
		},
	})
	agent := newQueueAgent(t, s, "claude")
	if _, err := s.holdEditQueue(t.Context(), agent); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(t.Context(), agent, testProposal()); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/agent/v1/queue/resume", strings.NewReader("{}"))
	request.Header.Set("Authorization", "Bearer "+queueTestToken)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.AgentAPI().ServeHTTP(response, request)
	}()
	item := awaitReview(t, s, agent.ID, Pending)
	if item.Mode != Blocking || applied.Load() {
		t.Fatalf("the blocking queue reached application before human review: %+v", item)
	}
	if _, err := s.Decide(t.Context(), item.ID, Decision{Revision: item.Revision, Action: "request_changes",
		Comments: []Comment{{Body: "Leave the existing workspace intact."}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("queue resumed request did not receive the human verdict")
	}
	var verdict Verdict
	if err := json.Unmarshal(response.Body.Bytes(), &verdict); err != nil ||
		response.Code != http.StatusOK || verdict.Status != Denied || verdict.Released || applied.Load() {
		t.Fatalf("queue denial: %d %s; application started: %t", response.Code, response.Body, applied.Load())
	}
}

func TestEditQueueRejectsOverlapsAndCanCancel(t *testing.T) {
	s := newReviewerTestService(t, Operations{
		AuthenticateNative: func(Session) bool { return true },
		ApplyHeldEdit:      func(context.Context, Session, Review) (Application, error) { panic("unexpected application") },
	})
	agent := newQueueAgent(t, s, "claude")
	if _, err := s.holdEditQueue(t.Context(), agent); err != nil {
		t.Fatal(err)
	}
	first := testProposal()
	if _, err := s.Submit(t.Context(), agent, first); err != nil {
		t.Fatal(err)
	}
	second := first
	second.RequestID = "overlapping"
	if _, err := s.Submit(t.Context(), agent, second); !errors.Is(err, errEditQueueOverlap) {
		t.Fatalf("overlap: %v", err)
	}
	if _, err := s.cancelEditQueue(t.Context(), agent); err != nil {
		t.Fatal(err)
	}
	if _, err := s.editQueueStatus(agent); !errors.Is(err, ErrNotFound) {
		t.Fatalf("queue still visible: %v", err)
	}
	if _, err := s.Submit(t.Context(), agent, first); !errors.Is(err, errEditQueueClosed) {
		t.Fatalf("cancelled edit could be replayed: %v", err)
	}
}

const queueTestToken = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"

func TestEditQueueConflictCodeOnAgentAPI(t *testing.T) {
	s := newReviewerTestService(t, Operations{
		AuthenticateNative: func(Session) bool { return true },
		ApplyHeldEdit:      func(context.Context, Session, Review) (Application, error) { panic("unexpected application") },
	})
	agent := newQueueAgent(t, s, "claude")
	if _, err := s.holdEditQueue(t.Context(), agent); err != nil {
		t.Fatal(err)
	}
	first := testProposal()
	if _, err := s.Submit(t.Context(), agent, first); err != nil {
		t.Fatal(err)
	}
	overlap, replay := first, first
	overlap.RequestID = "overlap"
	replay.Title = "Changed proposal for the same request"
	for _, tc := range []struct {
		proposal Proposal
		code     string
	}{
		{proposal: overlap, code: EditQueueConflictCode},
		{proposal: replay},
	} {
		data, err := json.Marshal(tc.proposal)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/agent/v1/reviews", strings.NewReader(string(data)))
		request.Header.Set("Authorization", "Bearer "+queueTestToken)
		response := httptest.NewRecorder()
		s.AgentAPI().ServeHTTP(response, request)
		var body map[string]string
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusConflict || body["code"] != tc.code {
			t.Fatalf("edit %q returned %d %s, want HTTP 409 with code %q", tc.proposal.Title, response.Code, response.Body, tc.code)
		}
	}
}

func newQueueAgent(t *testing.T, s *Service, host string) Session {
	t.Helper()
	if _, err := s.Register(queueTestToken, Registration{Agent: host, NativeID: "queue-thread", Name: "Queue", Root: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	agent, err := s.Agent(queueTestToken)
	if err != nil {
		t.Fatal(err)
	}
	return agent
}

func TestEditQueueRejectsIncompleteNativeToolCall(t *testing.T) {
	s := newReviewerTestService(t, Operations{
		AuthenticateNative: func(Session) bool { return true },
		ApplyHeldEdit:      func(context.Context, Session, Review) (Application, error) { panic("unexpected application") },
	})
	agent := newQueueAgent(t, s, "claude")
	if _, err := s.holdEditQueue(t.Context(), agent); err != nil {
		t.Fatal(err)
	}
	proposal := testProposal()
	proposal.NativePartial = true
	if verdict, err := s.Submit(t.Context(), agent, proposal); !errors.Is(err, errEditQueueScope) || verdict.Queued || verdict.Released {
		t.Fatalf("mixed edit got verdict %+v, error %v", verdict, err)
	}
	queue, err := s.editQueueStatus(agent)
	if err != nil || queue.Edits != 0 || queue.Files != 0 {
		t.Fatalf("mixed edit populated the queue: %+v, %v", queue, err)
	}
}

func TestEditQueueReviewerDenialPreventsApplication(t *testing.T) {
	turns := make(chan ReviewerTurn, 1)
	var applied atomic.Bool
	s := newReviewerTestService(t, Operations{
		DefaultMode: NonBlocking, AuthenticateNative: func(Session) bool { return true },
		ReviewerProfiles: func(string) []ReviewerProfile {
			return []ReviewerProfile{{Name: "gate", Harness: "codex"}}
		},
		RunReviewerTurn: func(ctx context.Context, turn ReviewerTurn) error {
			turns <- turn
			<-ctx.Done()
			return ctx.Err()
		},
		ApplyHeldEdit: func(context.Context, Session, Review) (Application, error) {
			applied.Store(true)
			return Application{}, nil
		},
	})
	agent := newQueueAgent(t, s, "claude")
	if err := s.setReviewerSelection(t.Context(), agent.ID, reviewerSelection{Name: "gate", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	queue, err := s.holdEditQueue(t.Context(), agent)
	if err != nil {
		t.Fatal(err)
	}
	note := Comment{Body: "The companion edit covers the retry regression."}
	if status := postNote(s, queueTestToken, QueuedNote{Queue: true, Comment: note}); status != http.StatusOK {
		t.Fatalf("queue note returned %d", status)
	}
	if _, err := s.Submit(t.Context(), agent, testProposal()); err != nil {
		t.Fatal(err)
	}
	result := make(chan submission, 1)
	go func() {
		verdict, err := s.resumeEditQueue(t.Context(), agent)
		result <- submission{verdict: verdict, err: err}
	}()
	turn := receiveReviewerTurn(t, turns)
	data, err := os.ReadFile(turn.EvidencePath)
	if err != nil {
		t.Fatal(err)
	}
	var evidence struct {
		AuthorNotes []Comment `json:"authorNotes"`
	}
	if err := json.Unmarshal(data, &evidence); err != nil || len(evidence.AuthorNotes) != 1 || evidence.AuthorNotes[0] != note {
		t.Fatalf("reviewer evidence omitted the queue note: %+v, %v", evidence, err)
	}
	item, err := s.Review(queue.ID)
	if err != nil || len(item.Annotations) != 1 || item.Annotations[0].Author != "agent" || item.Annotations[0].Comment != note {
		t.Fatalf("Inbox review omitted the queue note: %+v, %v", item.Annotations, err)
	}
	if status := postNote(s, queueTestToken, QueuedNote{Queue: true, Comment: Comment{Body: "This note is too late."}}); status != http.StatusConflict {
		t.Fatalf("late queue note returned %d, want 409", status)
	}
	if applied.Load() {
		t.Fatal("the batch applied before the reviewer verdict")
	}
	if code := postReviewerVerdict(s, turn.Token, ReviewerVerdictInput{
		AssignmentID: turn.AssignmentID, Decision: Denied, Reason: "The old behavior still regresses.",
	}); code != http.StatusOK {
		t.Fatalf("reviewer verdict returned HTTP %d", code)
	}
	select {
	case got := <-result:
		if got.err != nil || got.verdict.Status != Denied || got.verdict.Released || applied.Load() {
			t.Fatalf("denied queue resumed: %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queue did not return after the reviewer denial")
	}
}

func TestEditQueueApplyFailurePersists(t *testing.T) {
	s := newReviewerTestService(t, Operations{
		DefaultMode: NonBlocking, AuthenticateNative: func(Session) bool { return true },
		ApplyHeldEdit: func(context.Context, Session, Review) (Application, error) {
			return Application{}, errors.New("workspace write failed")
		},
	})
	agent := newQueueAgent(t, s, "codex")
	queue, err := s.holdEditQueue(t.Context(), agent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(t.Context(), agent, testProposal()); err != nil {
		t.Fatal(err)
	}
	verdict, err := s.resumeEditQueue(t.Context(), agent)
	if err != nil || verdict.Status != ApplyFailed || verdict.Released || verdict.Reason != "workspace write failed" {
		t.Fatalf("failed write sent verdict %+v, error %v", verdict, err)
	}
	item, err := s.Review(queue.ID)
	if err != nil || item.Status != ApplyFailed || item.Reason != verdict.Reason {
		t.Fatalf("stored application outcome: %s (%s), %v", item.Status, item.Reason, err)
	}
}

func TestCancellingResumingQueueUnblocksHTTPCall(t *testing.T) {
	var applied atomic.Bool
	s := newReviewerTestService(t, Operations{
		DefaultMode: Blocking, AuthenticateNative: func(Session) bool { return true },
		ApplyHeldEdit: func(context.Context, Session, Review) (Application, error) {
			applied.Store(true)
			return Application{}, nil
		},
	})
	agent := newQueueAgent(t, s, "claude")
	if _, err := s.holdEditQueue(t.Context(), agent); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(t.Context(), agent, testProposal()); err != nil {
		t.Fatal(err)
	}
	request := func(action string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/agent/v1/queue/"+action, strings.NewReader("{}"))
		r.Header.Set("Authorization", "Bearer "+queueTestToken)
		return r
	}
	response, done := httptest.NewRecorder(), make(chan struct{})
	go func() {
		defer close(done)
		s.AgentAPI().ServeHTTP(response, request("resume"))
	}()
	item := awaitReview(t, s, agent.ID, Pending)
	cancelled := httptest.NewRecorder()
	s.AgentAPI().ServeHTTP(cancelled, request("cancel"))
	if cancelled.Code != http.StatusOK {
		t.Fatalf("cancel response: %d %s", cancelled.Code, cancelled.Body)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("resume did not return after cancellation")
	}
	var verdict Verdict
	if err := json.Unmarshal(response.Body.Bytes(), &verdict); err != nil || response.Code != http.StatusOK || verdict.Status != Cancelled || applied.Load() {
		t.Fatalf("cancelled resume response: %d %s; application started: %t", response.Code, response.Body, applied.Load())
	}
	stored, err := s.Review(item.ID)
	if err != nil || stored.Status != Cancelled {
		t.Fatalf("stored cancellation: %q, %v", stored.Status, err)
	}
}

func TestEditQueuePreservesAcceptedEditsWhenCommentsOverflow(t *testing.T) {
	s := newReviewerTestService(t, Operations{
		DefaultMode: NonBlocking, AuthenticateNative: func(Session) bool { return true },
		ApplyHeldEdit: func(_ context.Context, _ Session, item Review) (Application, error) {
			if len(item.Files) != 1 || len(item.Annotations) != maxReviewComments/2+1 {
				t.Errorf("unexpected approved file or comment count: %d files, %d comments", len(item.Files), len(item.Annotations))
			}
			return Application{}, nil
		},
	})
	agent := newQueueAgent(t, s, "codex")
	if _, err := s.holdEditQueue(t.Context(), agent); err != nil {
		t.Fatal(err)
	}
	first, second := testProposal(), testProposal()
	first.RequestID, second.RequestID = "first-commented", "second-commented"
	first.Files, second.Files = first.Files[:1], second.Files[1:]
	first.Comments = make([]Comment, maxReviewComments/2+1)
	for i := range first.Comments {
		first.Comments[i].Body = "Explain the staged change."
	}
	second.Comments = first.Comments
	if _, err := s.Submit(t.Context(), agent, first); err != nil {
		t.Fatal(err)
	}
	if verdict, err := s.Submit(t.Context(), agent, second); !errors.Is(err, errEditQueueLimit) || verdict.Queued {
		t.Fatalf("expected comment limit, got %+v, %v", verdict, err)
	}
	if verdict, err := s.resumeEditQueue(t.Context(), agent); err != nil || verdict.Status != Applied {
		t.Fatalf("accepted proposal did not resume: %+v, %v", verdict, err)
	}
}

func TestEditQueueCleanupWarningPreservesApplication(t *testing.T) {
	s := newReviewerTestService(t, Operations{
		DefaultMode: NonBlocking, AuthenticateNative: func(Session) bool { return true },
		ApplyHeldEdit: func(_ context.Context, _ Session, item Review) (Application, error) {
			report := Application{}
			for _, file := range item.Files {
				report.Files = append(report.Files, FileApplication{Path: file.Path, Applied: true})
			}
			return report, errors.New("could not remove private staging directory")
		},
	})
	agent := newQueueAgent(t, s, "codex")
	queue, err := s.holdEditQueue(t.Context(), agent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(t.Context(), agent, testProposal()); err != nil {
		t.Fatal(err)
	}
	verdict, err := s.resumeEditQueue(t.Context(), agent)
	if err != nil || verdict.Status != Applied || verdict.Released || verdict.Reason != "could not remove private staging directory" {
		t.Fatalf("cleanup warning verdict: %+v, %v", verdict, err)
	}
	item, err := s.Review(queue.ID)
	if err != nil || item.Status != Applied || item.Reason != verdict.Reason {
		t.Fatalf("stored cleanup warning: %s (%s), %v", item.Status, item.Reason, err)
	}
}
