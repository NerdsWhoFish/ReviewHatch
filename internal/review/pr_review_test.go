package review

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
)

const pullRequestFixtureURL = "https://github.com/owner/repo/pull/7"

func prFixture(head string, files ...prsource.File) prsource.Revision {
	return prsource.Revision{
		Ref: prsource.Ref{Owner: "owner", Repo: "repo", Number: 7}, RepositoryID: 123,
		Head: strings.Repeat(head, 40), MergeBase: strings.Repeat("b", 40), Files: files,
	}
}

func localPRRequest(id string) Proposal {
	return Proposal{Kind: GitHubPR, URL: pullRequestFixtureURL, RequestID: id}
}

func awaitPRDetails(t *testing.T, s *Service, id string, done func(Review) bool) Review {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		changed := s.Changed()
		item, err := s.Review(id)
		if err != nil {
			t.Fatal(err)
		}
		if done(item) {
			return item
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatal("asynchronous PR update did not appear")
		}
	}
}

func TestPRQuestionKeepsFilePending(t *testing.T) {
	file := prsource.File{Path: "review.go", Identity: "review", After: new("package review\n\nfunc run() {}\n")}
	s, err := OpenService(filepath.Join(t.TempDir(), "db"), Operations{
		AuthorizeRoot: filepath.Abs,
		LoadPR: func(context.Context, string) (prsource.Revision, error) {
			return prFixture("a", file), nil
		},
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			if delivery.Event != PRQuestionEvent || len(delivery.Comments) != 1 {
				return "", errors.New("expected one question and no prior annotations")
			}
			return delivery.Comments[0].Body, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	owner, other := newTestAgent(t, s, "a"), newTestAgent(t, s, "b")
	opened, err := s.SubmitPR(t.Context(), owner, localPRRequest("open"))
	if err != nil || len(opened.Files) != 1 {
		t.Fatalf("open: %+v, %v", opened, err)
	}
	item := opened.Files[0]
	if err := s.Annotate(owner, item.ID, item.Revision, []Comment{{Body: "Agent walkthrough"}}); err != nil {
		t.Fatal(err)
	}
	question := Decision{Revision: item.Revision, Action: "ask_agent", Comments: []Comment{
		{Path: file.Path, Side: "new", Line: 2, EndLine: 3, Body: "When does this run?"},
	}}
	if _, err := s.Decide(t.Context(), item.ID, Decision{Revision: item.Revision, Action: question.Action}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty question: %v", err)
	}
	asked, err := s.Decide(t.Context(), item.ID, question)
	if err != nil || asked.Status != Pending || asked.Reason != "" || asked.DeliveryStatus != deliveryPending ||
		len(asked.Annotations) != 2 || asked.Annotations[1].Author != "human" || asked.Annotations[1].Comment != question.Comments[0] {
		t.Fatalf("question changed file disposition or lost the annotation: %+v, %v", asked, err)
	}
	refreshed, err := s.SubmitPR(t.Context(), owner, localPRRequest("refresh"))
	if err != nil || len(refreshed.Carried) != 0 || len(refreshed.Files) != 1 || refreshed.Files[0].ID != item.ID {
		t.Fatalf("question changed persisted PR progress: %+v, %v", refreshed, err)
	}
	approved, err := s.Decide(t.Context(), item.ID, Decision{Revision: item.Revision, Action: "approve"})
	if err != nil || approved.Status != Approved {
		t.Fatalf("approve after asking: %v, %v", approved.Status, err)
	}
	if _, err := s.Decide(t.Context(), item.ID, question); !errors.Is(err, ErrConflict) {
		t.Fatalf("question after completion: %v", err)
	}
	if _, err := s.ClaimFeedback(t.Context(), other, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("question was claimable by another agent: %v", err)
	}
	feedback, err := s.ClaimFeedback(t.Context(), owner, "")
	if err != nil || feedback.Text != question.Comments[0].Body {
		t.Fatalf("claim question after approval: %+v, %v", feedback, err)
	}
}

func TestPullRequestResumeAndRecoverCheckpoint(t *testing.T) {
	base := t.TempDir()
	progress := filepath.Join(base, "github")
	fileA := prsource.File{Path: "a.go", Identity: "a", Before: new("old\n"), After: new("new\n")}
	fileB := prsource.File{Path: "b.go", Identity: "b", After: new("b\n")}
	var snapshot atomic.Pointer[prsource.Revision]
	snapshot.Store(new(prFixture("c", fileA, fileB)))
	ops := Operations{
		AuthorizeRoot: filepath.Abs, PRProgressDir: progress,
		LoadPR: func(context.Context, string) (prsource.Revision, error) { return *snapshot.Load(), nil },
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			if len(delivery.Comments) != 1 {
				return "", errors.New("expected local feedback only")
			}
			return delivery.Comments[0].Body, nil
		},
	}
	storePath := filepath.Join(base, "db")
	s, err := OpenService(storePath, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	first, second := newTestAgent(t, s, "a"), newTestAgent(t, s, "b")
	initial, err := s.SubmitPR(t.Context(), first, localPRRequest("first"))
	if err != nil || len(initial.Files) != 2 || len(initial.Carried) != 0 {
		t.Fatalf("initial import: %+v, %v", initial, err)
	}
	retry, err := s.SubmitPR(t.Context(), first, localPRRequest("first"))
	if err != nil || len(retry.Files) != 2 || retry.Files[0].ID != initial.Files[0].ID || retry.Files[1].ID != initial.Files[1].ID {
		t.Fatalf("retry created new items: %+v, %v", retry, err)
	}
	checkpoint := filepath.Join(progress, "owner", "repo", "7.JSON")
	info, err := os.Stat(checkpoint)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("checkpoint must be private: %v", err)
	}
	if err := os.Rename(progress, progress+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(progress, []byte("checkpoint blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	approved, err := s.Decide(t.Context(), initial.Files[0].ID, Decision{
		Revision: initial.Files[0].Revision, Action: "approve", Comments: []Comment{{Body: "first decision"}},
	})
	if err != nil || approved.Status != Approved {
		t.Fatalf("decision did not commit: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(progress); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenService(storePath, ops)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened

	fileB.Identity, fileB.After = "b2", new("updated b\n")
	snapshot.Store(new(prFixture("d", fileA, fileB)))
	resumed, err := s.SubmitPR(t.Context(), second, localPRRequest("resume"))
	if err != nil || len(resumed.Files) != 1 || len(resumed.Carried) != 1 || resumed.Carried[0].ID != initial.Files[0].ID ||
		resumed.Files[0].ID == initial.Files[1].ID || resumed.Carried[0].Status != Approved {
		t.Fatalf("resumed import: %+v, %v", resumed, err)
	}
	data, err := os.ReadFile(checkpoint)
	var state prState
	if err != nil || json.Unmarshal(data, &state) != nil || state.Head != resumed.Head || state.Files["a.go"].Status != Approved {
		t.Fatalf("failed to recover latest checkpoint: %v", err)
	}
	history, err := s.Review(initial.Files[1].ID)
	if err != nil || history.Status != Stale || *history.Files[0].After != "b\n" {
		t.Fatalf("history changed: %+v, %v", history.Summary, err)
	}
	if _, err := s.Decide(t.Context(), history.ID, Decision{Revision: history.Revision, Action: "approve"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict for the superseded file: %v", err)
	}
	updated := resumed.Files[0]
	if _, err := s.Decide(t.Context(), updated.ID, Decision{Revision: updated.Revision, Action: "request_changes",
		Comments: []Comment{{Path: "b.go", Side: "new", Line: 1, Body: "second decision"}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, expectation := range []struct {
		session Session
		body string
	}{{first, "first decision"}, {second, "second decision"}} {
		feedback, err := s.ClaimFeedback(t.Context(), expectation.session, "")
		if err != nil || feedback.Text != expectation.body {
			t.Fatalf("feedback reached wrong session: %+v, %v", feedback, err)
		}
	}
}

func TestPullRequestDiscussionAndToolsStayAdvisory(t *testing.T) {
	file := prsource.File{Path: "new.go", PreviousPath: "old.go", Identity: "first", Before: new("old\n"), After: new("new\n")}
	revision := prFixture("a", file)
	allowTools := make(chan struct{})
	var failDiscussion atomic.Bool
	ops := Operations{
		AuthorizeRoot: filepath.Abs,
		LoadPR: func(context.Context, string) (prsource.Revision, error) { return revision, nil },
		LoadPRDiscussion: func(context.Context, prsource.Revision) ([]prsource.Note, error) {
			if failDiscussion.Load() {
				return nil, errors.New("discussion unavailable")
			}
			note := prsource.Note{ID: "inline", ThreadID: "thread", Author: "reviewer[bot]", Path: "old.go", Side: "old",
				Line: 1, Body: "inline discussion", URL: pullRequestFixtureURL + "#discussion_r1"}
			return []prsource.Note{
				note, note,
				{ID: "global", Author: "reviewer", Body: "general discussion"},
				{ID: "outdated", Author: "reviewer", Path: "old.go", Line: 1, Outdated: true, Body: "outdated discussion"},
			}, nil
		},
		AnalyzePR: func(ctx context.Context, _ prsource.Revision, report func(string, AdvisoryToolsResult)) {
			select {
			case <-ctx.Done():
				return
			case <-allowTools:
			}
			report("new.go", AdvisoryToolsResult{NavigationReady: true, Findings: []Finding{{Path: "new.go", Line: 1, Message: "advisory"}},
				Reason: "The configured linter could not finish."})
		},
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			if len(delivery.Comments) != 1 {
				return "", errors.New("imported notes escaped into feedback")
			}
			return delivery.Comments[0].Body, nil
		},
	}
	s, err := OpenService(filepath.Join(t.TempDir(), "db"), ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	owner := newTestAgent(t, s, "a")
	out, err := s.SubmitPR(t.Context(), owner, localPRRequest("review"))
	if err != nil || len(out.Files) != 1 || out.Files[0].Status != Pending {
		t.Fatalf("slow tools delayed the review: %+v, %v", out, err)
	}
	base := out.Files[0]
	detail := awaitPRDetails(t, s, base.ID, func(item Review) bool { return item.PullRequest.DiscussionStatus == "ready" })
	if len(detail.Annotations) != 3 || detail.Annotations[0].Username != "reviewer[bot]" ||
		detail.Annotations[0].Path != "new.go" || detail.Annotations[0].Side != "old" ||
		detail.Annotations[1].Path != "" || detail.Annotations[2].OriginalLocation != "old.go:1" {
		t.Fatalf("unexpected GitHub annotations: %+v", detail.Annotations)
	}
	if _, err := s.Decide(t.Context(), base.ID, Decision{Revision: base.Revision, Action: "approve",
		Comments: []Comment{{Body: "human feedback"}},
	}); err != nil {
		t.Fatal(err)
	}
	close(allowTools)
	detail = awaitPRDetails(t, s, base.ID, func(item Review) bool { return len(item.Findings) != 0 })
	if detail.Status != Approved || !detail.PullRequest.NavigationReady {
		t.Fatalf("analysis changed the disposition: %+v", detail.Summary)
	}
	failDiscussion.Store(true)
	if _, err := s.SubmitPR(t.Context(), owner, localPRRequest("refresh")); err != nil {
		t.Fatal(err)
	}
	detail = awaitPRDetails(t, s, base.ID, func(item Review) bool { return item.PullRequest.DiscussionStatus == "stale" })
	if len(detail.Annotations) != 4 {
		t.Fatalf("failed fetch lost annotations: %+v", detail.Annotations)
	}
	feedback, err := s.ClaimFeedback(t.Context(), owner, "")
	if err != nil || feedback.Text != "human feedback" {
		t.Fatalf("unexpected review feedback: %+v, %v", feedback, err)
	}
}

func TestPullRequestCheckpointWithConcurrentDecisionsAndImport(t *testing.T) {
	base := t.TempDir()
	progress := filepath.Join(base, "github")
	s, err := OpenService(filepath.Join(base, "db"), Operations{
		AuthorizeRoot: filepath.Abs, PRProgressDir: progress,
		LoadPR: func(context.Context, string) (prsource.Revision, error) {
			return prFixture("a",
				prsource.File{Path: "a.go", Identity: "a", After: new("a\n")},
				prsource.File{Path: "b.go", Identity: "b", After: new("b\n")},
			), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	agent := newTestAgent(t, s, "a")
	out, err := s.SubmitPR(t.Context(), agent, localPRRequest("first"))
	if err != nil || len(out.Files) != 2 {
		t.Fatalf("open PR: %+v, %v", out, err)
	}
	results := make(chan error, 3)
	for _, file := range out.Files {
		go func() {
			_, err := s.Decide(t.Context(), file.ID, Decision{Revision: file.Revision, Action: "approve"})
			results <- err
		}()
	}
	go func() {
		_, err := s.SubmitPR(t.Context(), agent, localPRRequest("refresh"))
		results <- err
	}()
	for range 3 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(progress, "owner", "repo", "7.JSON"))
	var state prState
	if err != nil || json.Unmarshal(data, &state) != nil ||
		state.Files["a.go"].Status != Approved || state.Files["b.go"].Status != Approved {
		t.Fatalf("checkpoint lost a concurrent decision: %v", err)
	}
}

func TestPullRequestHistoricalReplay(t *testing.T) {
	fixture := os.Getenv("REVIEWHATCH_TEST_PR_HISTORY")
	if fixture == "" {
		t.Skip("set REVIEWHATCH_TEST_PR_HISTORY to a JSON array of two revisions of the same multi-file PR")
	}
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	var history []prsource.Revision
	if err := json.Unmarshal(raw, &history); err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[0].Head == history[1].Head || len(history[0].Files) < 2 {
		t.Fatal("fixture requires two different revisions and more than one file")
	}
	var current atomic.Pointer[prsource.Revision]
	current.Store(&history[0])
	base := t.TempDir()
	s, err := OpenService(filepath.Join(base, "db"), Operations{
		AuthorizeRoot: filepath.Abs, PRProgressDir: filepath.Join(base, "github"),
		LoadPR: func(context.Context, string) (prsource.Revision, error) { return *current.Load(), nil },
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			return delivery.Comments[0].Body, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	first, second := newTestAgent(t, s, "a"), newTestAgent(t, s, "b")
	proposal := Proposal{Kind: GitHubPR, URL: history[0].URL, RequestID: "historical"}
	previous, err := s.SubmitPR(t.Context(), first, proposal)
	if err != nil || len(previous.Files) != len(history[0].Files) {
		t.Fatalf("first revision: %+v, %v", previous, err)
	}
	for _, file := range previous.Files {
		if _, err := s.Decide(t.Context(), file.ID, Decision{Revision: file.Revision, Action: "approve",
			Comments: []Comment{{Body: "historical approval"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	current.Store(&history[1])
	next, err := s.SubmitPR(t.Context(), second, proposal)
	if err != nil || len(next.Files) == 0 || len(next.Carried) == 0 ||
		len(next.Files)+len(next.Carried) != len(history[1].Files) {
		t.Fatalf("resumed revision: %+v, %v", next, err)
	}
	pathIdentity := make(map[string]string, len(history[0].Files))
	for _, file := range history[0].Files {
		pathIdentity[file.Path] = file.Identity
	}
	for _, carried := range next.Carried {
		for _, file := range history[1].Files {
			if file.Path == carried.Path && file.Identity != pathIdentity[file.Path] {
				t.Fatalf("carried changed file %q", carried.Path)
			}
		}
	}
	revised := next.Files[0]
	if _, err := s.Decide(t.Context(), revised.ID, Decision{Revision: revised.Revision, Action: "request_changes",
		Comments: []Comment{{Body: "feedback on the revised file"}},
	}); err != nil {
		t.Fatal(err)
	}
	feedback, err := s.ClaimFeedback(t.Context(), second, "")
	if err != nil || feedback.Text != "feedback on the revised file" {
		t.Fatalf("resumed feedback: %+v, %v", feedback, err)
	}
	t.Logf("%s moved from %.8s to %.8s: %d files to review, %d decisions carried forward",
		proposal.URL, previous.Head, next.Head, len(next.Files), len(next.Carried))
}
