package review

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestHumanDraftsScopeAndRetention(t *testing.T) {
	s := newReviewerTestService(t, Operations{})
	owner := newTestAgent(t, s, "a")
	result := submitAsync(t.Context(), s, owner, testProposal())
	item := awaitReview(t, s, owner.ID, Pending)
	browser := s.Browser(http.NotFoundHandler(), BrowserAccess{})
	const origin = "http://127.0.0.1:41871"
	save := func(revision, id string, comment *Comment, status int) {
		t.Helper()
		payload, err := json.Marshal(map[string]any{"revision": revision, "id": id, "comment": comment})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, origin+"/api/reviews/"+item.ID+"/draft-note", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		res := httptest.NewRecorder()
		browser.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("draft save returned %d, want %d: %s", res.Code, status, res.Body.String())
		}
	}
	note := Comment{Path: "one.go", Side: "new", Line: 1, Body: "Explain this change."}
	save("stale", "draft-1", &note, http.StatusConflict)
	save(item.Revision, "draft-1", &note, http.StatusOK)
	save(item.Revision, "deleted", &note, http.StatusOK)
	save(item.Revision, "deleted", nil, http.StatusOK)
	detail, err := s.Review(item.ID)
	if err != nil || !slices.Equal(humanDraftComments(detail), []Comment{note}) {
		t.Fatalf("saved drafts: %+v (%v)", detail.HumanDrafts, err)
	}
	_, err = s.Decide(t.Context(), item.ID, Decision{
		Action: "request_changes", Revision: item.Revision, Comments: []Comment{{Body: "Fix this."}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if settled := <-result; settled.err != nil || settled.verdict.Status != Denied {
		t.Fatalf("settled result: %+v", settled)
	}
	lateNote := Comment{Body: "A save from while the reviewer was finishing."}
	save(item.Revision, "draft-2", &lateNote, http.StatusOK)
	detail, err = s.Review(item.ID)
	if err != nil || !slices.Equal(humanDraftComments(detail), []Comment{note, lateNote}) {
		t.Fatalf("drafts after denial: %+v (%v)", detail.HumanDrafts, err)
	}
	consumeHumanDrafts(&detail, []Comment{note})
	if !slices.Equal(humanDraftComments(detail), []Comment{lateNote}) {
		t.Fatalf("drafts after selective consumption: %+v", detail.HumanDrafts)
	}
}
