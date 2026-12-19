package review

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/prsource"
)

func TestPRInboxGroupsFilesAndPersistsDismissal(t *testing.T) {
	files := []prsource.File{
		{Path: "c.bin", Identity: "c", Limitation: "Binary diff unavailable"},
		{Path: "a.go", Identity: "a", After: new("package a\n")},
		{Path: "b.go", Identity: "b", After: new("package b\n")},
	}
	dir := filepath.Join(t.TempDir(), "db")
	ops := Operations{
		AuthorizeRoot: filepath.Abs,
		LoadPR: func(context.Context, string) (prsource.Revision, error) {
			return prFixture("a", files...), nil
		},
		Render: func(_ Session, item Review, _ Delivery) (string, error) {
			return item.ID, nil
		},
	}
	s, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	owner := newTestAgent(t, s, "a")
	request := localPRRequest("open")
	opened, err := s.SubmitPR(t.Context(), owner, request)
	if err != nil || len(opened.Files) != 3 {
		t.Fatalf("open: %+v, %v", opened, err)
	}
	binary, first, second := opened.Files[0], opened.Files[1], opened.Files[2]
	if err := s.Annotate(owner, first.ID, first.Revision, []Comment{{Body: "Walkthrough"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Decide(t.Context(), first.ID, Decision{Revision: first.Revision, Action: "approve"}); err != nil {
		t.Fatal(err)
	}
	feedback, err := s.ClaimFeedback(t.Context(), owner, "")
	if err != nil || feedback.Text != first.ID {
		t.Fatalf("claim approval: %+v, %v", feedback, err)
	}
	if err := s.AckFeedback(owner, feedback.ID, deliveryAcknowledged); err != nil {
		t.Fatal(err)
	}
	inbox, err := s.Inbox()
	if err != nil || len(inbox.Reviews) != 1 {
		t.Fatalf("expected one row: %+v, %v", inbox.Reviews, err)
	}
	row := inbox.Reviews[0]
	group := row.PRGroup
	if row.Title != "owner/repo#7" || row.ID != second.ID || row.Status != Pending || group == nil ||
		group.Pending != 2 || len(group.Files) != 3 ||
		group.Files[0].ID != first.ID || group.Files[0].Status != Approved || group.Files[2].ID != binary.ID {
		t.Fatalf("group lost file progress or IDs: %+v, %+v", row, group)
	}
	review, err := s.Review(second.ID)
	if err != nil || review.PullRequest.DismissalRevision == "" {
		t.Fatalf("open the next file: %+v, %v", review, err)
	}
	revision := review.PullRequest.DismissalRevision
	browser := s.Browser(http.NotFoundHandler(), BrowserAccess{})
	post := func(origin, revision string, want int) {
		t.Helper()
		body, err := json.Marshal(map[string]string{"revision": revision})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://localhost/api/reviews/"+second.ID+"/dismiss-pr", strings.NewReader(string(body)))
		req.Header.Set("Origin", origin)
		result := httptest.NewRecorder()
		browser.ServeHTTP(result, req)
		if result.Code != want {
			t.Fatalf("dismiss status = %d, want %d: %s", result.Code, want, result.Body)
		}
	}
	post("http://other", revision, http.StatusForbidden)
	post("http://localhost", "stale", http.StatusConflict)
	post("http://localhost", revision, http.StatusNoContent)
	post("http://localhost", revision, http.StatusNoContent)

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resumed.Close() })
	if _, err := resumed.SubmitPR(t.Context(), owner, request); err != nil {
		t.Fatal(err)
	}
	if inbox, err := resumed.Inbox(); err != nil || len(inbox.Reviews) != 0 {
		t.Fatalf("restart or replay revived dismissal: %+v, %v", inbox.Reviews, err)
	}
	for _, id := range []string{second.ID, binary.ID} {
		item, err := resumed.Review(id)
		if err != nil || item.Status != Dismissed || item.PullRequest.FeedbackAllowed || item.PullRequest.DismissalRevision != "" {
			t.Fatalf("unfinished file did not retain dismissal: %+v, %v", item, err)
		}
	}
	approved, err := resumed.Review(first.ID)
	if err != nil || approved.Status != Approved || len(approved.Annotations) != 1 ||
		approved.Annotations[0].Body != "Walkthrough" {
		t.Fatalf("dismissal lost the prior decision or note: %+v, %v", approved, err)
	}
	if _, err := resumed.ClaimFeedback(t.Context(), owner, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("dismissal generated feedback: %v", err)
	}
	rerun, err := resumed.SubmitPR(t.Context(), owner, localPRRequest("reopen"))
	if err != nil || len(rerun.Carried) != 1 || rerun.Carried[0].ID != first.ID ||
		len(rerun.Files) != 2 || rerun.Files[0].ID == binary.ID || rerun.Files[1].ID == second.ID {
		t.Fatalf("fresh import did not resume only the unfinished files: %+v, %v", rerun, err)
	}
	if err := resumed.dismissPR(t.Context(), first.ID, revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale tab dismissed the replacement import: %v", err)
	}
	if inbox, err := resumed.Inbox(); err != nil || len(inbox.Reviews) != 1 ||
		inbox.Reviews[0].PRGroup.Pending != 2 || len(inbox.Reviews[0].PRGroup.Files) != 3 {
		t.Fatalf("fresh import was not grouped: %+v, %v", inbox.Reviews, err)
	}
}

func TestDismissPRDiscussion(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "db"), Operations{
		AuthorizeRoot: filepath.Abs,
		LoadPR: func(context.Context, string) (prsource.Revision, error) {
			return prFixture("a"), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	owner := newTestAgent(t, s, "a")
	opened, err := s.SubmitPR(t.Context(), owner, localPRRequest("open"))
	if err != nil || opened.DiscussionID == "" {
		t.Fatalf("open discussion: %+v, %v", opened, err)
	}
	item, err := s.Review(opened.DiscussionID)
	if err != nil || item.PullRequest.DismissalRevision == "" {
		t.Fatalf("discussion cannot be dismissed: %+v, %v", item, err)
	}
	if err := s.dismissPR(t.Context(), item.ID, item.PullRequest.DismissalRevision); err != nil {
		t.Fatal(err)
	}
	if inbox, err := s.Inbox(); err != nil || len(inbox.Reviews) != 0 {
		t.Fatalf("dismissed discussion remains in the Inbox: %+v, %v", inbox.Reviews, err)
	}
}
