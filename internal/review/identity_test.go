package review

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionNamePrecedenceAndAuthorization(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	ops := Operations{AuthorizeRoot: filepath.Abs}
	s, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	a := newTestAgent(t, s, "a")
	b := newTestAgent(t, s, "b")
	for _, session := range []Session{a, b} {
		if _, err := s.Submit(t.Context(), session, Proposal{
			RequestID: "first", Kind: "markdown", Title: "First note", Markdown: "A note.",
		}); err != nil {
			t.Fatal(err)
		}
	}

	reopen := func() {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s, err = OpenService(dir, ops)
		if err != nil {
			t.Fatal(err)
		}
	}
	expectName := func(want string) {
		t.Helper()
		view, err := s.Inbox()
		if err != nil || len(view.Sessions) != 2 {
			t.Fatalf("inbox: %+v, %v", view, err)
		}
		for _, session := range view.Sessions {
			expected := want
			if session.ID == b.ID {
				expected = "b"
			}
			if session.Name != expected || session.NativeTitle != "" || session.ExplicitName != "" ||
				session.Credential != "" || session.NativeID != "" || session.Root != "" {
				t.Fatalf("public view: %+v, expected name %q", session, expected)
			}
		}
	}
	rename := func(token, body string, status int, changed bool) {
		t.Helper()
		before := s.Changed()
		req := httptest.NewRequest(http.MethodPost, "/agent/v1/session/name", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+strings.Repeat(token, 32))
		resp := httptest.NewRecorder()
		s.AgentAPI().ServeHTTP(resp, req)
		if resp.Code != status || (before != s.Changed()) != changed {
			t.Fatalf("rename status %d, event %t: %s", resp.Code, before != s.Changed(), resp.Body)
		}
	}
	register := func(title *string, expectedName string, changed bool) {
		t.Helper()
		before := s.Changed()
		view, err := s.Register(strings.Repeat("a", 32), Registration{
			Agent: a.Agent, Name: "New fallback to ignore", Root: a.Root, NativeID: a.NativeID, NativeTitle: title,
		})
		if err != nil || view.ID != a.ID || view.Name != expectedName || (before != s.Changed()) != changed {
			t.Fatalf("repeat registration: %+v, event %t, %v", view, before != s.Changed(), err)
		}
	}

	reopen()
	expectName("a")
	native := "First native title"
	register(&native, native, true)
	register(nil, native, false)
	rename("a", `{"name":"  ReviewRabbit name  "}`, http.StatusOK, true)
	rename("a", `{"name":"ReviewRabbit name"}`, http.StatusOK, false)
	rename("x", `{"clear":true}`, http.StatusForbidden, false)
	rename("b", `{"name":"Other","sessionId":"`+a.ID+`"}`, http.StatusBadRequest, false)
	for _, invalid := range []string{"", " \t ", "two\nlines", "two\u2028lines", strings.Repeat("ø", 81)} {
		payload, err := json.Marshal(SessionNameUpdate{Name: &invalid})
		if err != nil {
			t.Fatal(err)
		}
		rename("a", string(payload), http.StatusBadRequest, false)
	}
	rename("a", `{"name":"Ambiguous","clear":true}`, http.StatusBadRequest, false)
	rename("a", `{}`, http.StatusBadRequest, false)
	expectName("ReviewRabbit name")
	updated := "Later native title"
	register(&updated, "ReviewRabbit name", false)
	reopen()
	expectName("ReviewRabbit name")
	rename("a", `{"clear":true}`, http.StatusOK, true)
	rename("a", `{"clear":true}`, http.StatusOK, false)
	reopen()
	expectName(updated)
	unnamed := ""
	register(&unnamed, "a", true)
	expectName("a")
}

func TestSessionDescriptionAuthorizationAndVisibility(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	a := newTestAgent(t, s, "a")
	b := newTestAgent(t, s, "b")
	update := func(token, body string, wantStatus int, wantChanged bool) {
		t.Helper()
		before := s.Changed()
		req := httptest.NewRequest(http.MethodPost, "/agent/v1/session/description", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+strings.Repeat(token, 32))
		resp := httptest.NewRecorder()
		s.AgentAPI().ServeHTTP(resp, req)
		if resp.Code != wantStatus || (before != s.Changed()) != wantChanged {
			t.Fatalf("description update got status %d, changed %t: %s", resp.Code, before != s.Changed(), resp.Body)
		}
	}
	update("x", `{"description":"Unauthenticated"}`, http.StatusForbidden, false)
	update("b", `{"description":"Other","sessionId":"`+a.ID+`"}`, http.StatusBadRequest, false)
	update("a", `{"description":"Line 1\nLine 2"}`, http.StatusBadRequest, false)
	update("a", `{"description":"`+strings.Repeat("界", 81)+`"}`, http.StatusBadRequest, false)
	update("a", `{"description":"Ambiguous","clear":true}`, http.StatusBadRequest, false)
	update("a", `{"description":"Trace a check failure"}`, http.StatusOK, true)
	update("a", `{"description":" Trace a check failure "}`, http.StatusOK, false)
	view, err := s.Inbox()
	if err != nil || len(view.Sessions) != 1 || view.Sessions[0].ID != a.ID || view.Sessions[0].Description != "Trace a check failure" {
		t.Fatalf("unexpected Inbox after describing a session: %+v, %v", view.Sessions, err)
	}
	if other, err := s.Agent(strings.Repeat("b", 32)); err != nil || other.ID != b.ID || other.Description != "" {
		t.Fatalf("the other session received a description: %+v, %v", other, err)
	}
	update("a", `{"clear":true}`, http.StatusOK, true)
	view, err = s.Inbox()
	if err != nil || len(view.Sessions) != 0 {
		t.Fatalf("clearing the description left an idle session visible: %+v, %v", view.Sessions, err)
	}
}
