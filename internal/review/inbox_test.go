package review

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestInboxReportsConfiguredAppearance(t *testing.T) {
	disabled := false
	for _, tc := range []struct {
		name  string
		ops   Operations
		sound bool
		base  string
	}{
		{name: "defaults", sound: true, base: "dracula"},
		{
			name: "custom",
			ops:  Operations{ReviewSound: &disabled, Theme: ThemeSettings{Base: "alucard", Colors: map[string]string{"accent": "#123456"}}},
			base: "alucard",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := OpenService(filepath.Join(t.TempDir(), "data"), tc.ops)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			inbox, err := s.Inbox()
			if err != nil || inbox.ReviewSound != tc.sound || inbox.Theme.Base != tc.base ||
				inbox.Theme.Colors["accent"] != tc.ops.Theme.Colors["accent"] {
				t.Fatalf("unexpected Inbox appearance: %+v, %v", inbox, err)
			}
		})
	}
}

func TestClosedSessionPreservesWorkUntilNewSubmission(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	ops := Operations{
		AuthorizeRoot: filepath.Abs,
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			return delivery.Event, nil
		},
	}
	s, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := t.Context()
	session := newTestAgent(t, s, "a")
	markdown := Proposal{RequestID: "older", Kind: "markdown", Title: "Earlier note", Markdown: "Note"}
	older, err := s.Submit(ctx, session, markdown)
	if err != nil {
		t.Fatal(err)
	}
	edit := testProposal()
	pending := submitAsync(ctx, s, session, edit)
	item := awaitReview(t, s, session.ID, Pending)

	events := s.Changed()
	if err := s.CloseSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-events:
	default:
		t.Fatal("closing the session did not invalidate the Inbox")
	}
	inbox, err := s.Inbox()
	if err != nil || len(inbox.Sessions) != 1 || !inbox.Sessions[0].Hidden ||
		len(inbox.Reviews) != 1 || inbox.Reviews[0].ID != item.ID {
		t.Fatalf("closing the session lost the pending edit or retained the history: %+v, %v", inbox, err)
	}
	if _, err := s.Decide(ctx, item.ID, Decision{Revision: item.Revision, Action: "request_changes",
		Comments: []Comment{{Body: "Keep the original behavior."}}}); err != nil {
		t.Fatal(err)
	}
	decision := <-pending
	if decision.err != nil || decision.verdict.Status != Denied {
		t.Fatalf("close changed the waiting verdict: %+v", decision)
	}
	feedback, err := s.ClaimFeedback(ctx, session, decision.verdict.FeedbackID)
	if err != nil || feedback.Text != "request_changes" {
		t.Fatalf("cannot claim the closed session's feedback: %+v, %v", feedback, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened
	title := "Renamed while closed"
	token := strings.Repeat("a", 32)
	registered, err := s.Register(token, Registration{
		Agent: session.Agent, Name: session.Name, NativeID: session.NativeID, Root: session.Root, NativeTitle: &title,
	})
	if err != nil || registered.ID != session.ID || !registered.Hidden || registered.Name != title {
		t.Fatalf("registration did not preserve the closed session: %+v, %v", registered, err)
	}
	if replayed, err := s.Submit(ctx, session, markdown); err != nil || replayed.ID != older.ID {
		t.Fatalf("closed session lost its replay state: %+v, %v", replayed, err)
	}
	inbox, err = s.Inbox()
	if err != nil || !inbox.Sessions[0].Hidden || len(inbox.Reviews) != 0 {
		t.Fatalf("a replay reopened the session: %+v, %v", inbox, err)
	}
	if _, err := s.Review(older.ID); err != nil {
		t.Fatalf("closing the session removed a direct review link: %v", err)
	}
	if err := s.SetMode(t.Context(), session.ID, NonBlocking); err != nil {
		t.Fatal(err)
	}
	edit.RequestID = "new-edit"
	edit.Files = []File{{Path: "another.go", After: edit.Files[0].After}}
	newer, err := s.Submit(ctx, session, edit)
	if err != nil || !newer.Released {
		t.Fatalf("new edit was not released: %+v, %v", newer, err)
	}
	inbox, err = s.Inbox()
	if err != nil || inbox.Sessions[0].Hidden || inbox.Sessions[0].Name != title ||
		!slices.ContainsFunc(inbox.Reviews, func(item Summary) bool { return item.ID == older.ID }) {
		t.Fatalf("new edit did not restore the same session and history: %+v, %v", inbox, err)
	}
}

func TestInboxRecentActivityLimit(t *testing.T) {
	for _, limit := range []int{0, 2, 10} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
				AuthorizeRoot: filepath.Abs, RecentActivityLimit: &limit,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			ctx := t.Context()
			a := newTestAgent(t, s, "a")
			b := newTestAgent(t, s, "b")
			var newest string
			for i := 0; i < 11; i++ {
				proposal := Proposal{RequestID: strconv.Itoa(i), Title: "Notes", Kind: "markdown", Markdown: "Notes"}
				for _, session := range []Session{a, b} {
					created, err := s.Submit(ctx, session, proposal)
					if err != nil {
						t.Fatal(err)
					}
					newest = created.ID
				}
			}
			pending := submitAsync(ctx, s, a, testProposal())
			item := awaitReview(t, s, a.ID, Pending)
			inbox, err := s.Inbox()
			if err != nil || inbox.RecentActivityLimit != limit || len(inbox.Reviews) != 2*limit+1 ||
				inbox.Reviews[0].ID != item.ID || (limit > 0 && inbox.Reviews[1].ID != newest) {
				t.Fatalf("wrong activity limit, ordering, or pending visibility: %+v, %v", inbox, err)
			}
			if _, err := s.Decide(ctx, item.ID, Decision{Revision: item.Revision, Action: "approve"}); err != nil {
				t.Fatal(err)
			}
			if result := <-pending; result.err != nil || !result.verdict.Released {
				t.Fatalf("activity limit affected review decisions: %+v", result)
			}
		})
	}
}

func TestInboxAutomaticCheckResults(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs,
		Check: func(_ context.Context, _ Session, item Review) ([]Finding, error) {
			switch item.Title {
			case "Lint rejected":
				return []Finding{{Linter: "lint", Path: "one.go", Message: "Blocking finding", Blocking: true}}, nil
			case "Lint unavailable":
				return nil, ErrInvalid
			default:
				return []Finding{{Linter: "lint", Path: "one.go", Message: "Advisory finding"}}, nil
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := t.Context()
	session := newTestAgent(t, s, "a")
	wanted := map[string]string{"Lint rejected": "rejected", "Lint unavailable": "failed", "Human denied": ""}
	for _, title := range []string{"Lint rejected", "Lint unavailable", "Human denied"} {
		edit := testProposal()
		edit.RequestID, edit.Title = title, title
		result := submitAsync(ctx, s, session, edit)
		if title == "Human denied" {
			current := awaitReview(t, s, session.ID, Pending)
			if _, err := s.Decide(ctx, current.ID, Decision{Revision: current.Revision, Action: "request_changes",
				Comments: []Comment{{Body: "Keep the original behavior."}}}); err != nil {
				t.Fatal(err)
			}
		}
		submitted := <-result
		if submitted.err != nil || submitted.verdict.Released {
			t.Fatalf("unexpected failed-review verdict: %+v", submitted)
		}
		full, err := s.Review(submitted.verdict.ID)
		if err != nil || full.Check != wanted[title] {
			t.Fatalf("review %q has check %q, error %v", title, full.Check, err)
		}
	}
	inbox, err := s.Inbox()
	if err != nil || inbox.RecentActivityLimit != 10 || len(inbox.Reviews) != 3 {
		t.Fatalf("missing check results or default limit: %+v, %v", inbox, err)
	}
	for _, item := range inbox.Reviews {
		if item.Check != wanted[item.Title] {
			t.Errorf("Inbox %q has check %q, want %q", item.Title, item.Check, wanted[item.Title])
		}
	}
}

func TestInboxShowsLintWhileReviewIsHeld(t *testing.T) {
	started := make(chan struct{})
	finish := make(chan struct{})
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs,
		Check: func(ctx context.Context, _ Session, _ Review) ([]Finding, error) {
			close(started)
			select {
			case <-finish:
				return nil, ErrInvalid
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	agent := newTestAgent(t, s, "a")
	result := submitAsync(ctx, s, agent, testProposal())
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	inbox, err := s.Inbox()
	if err != nil || len(inbox.Sessions) != 1 || len(inbox.Reviews) != 1 ||
		inbox.Reviews[0].CheckStage != editStageLint || inbox.Reviews[0].Status != Linting {
		t.Fatalf("lint in progress was missing: %+v, %v", inbox, err)
	}
	close(finish)
	if submitted := <-result; submitted.err != nil || submitted.verdict.Status != CheckFailed {
		t.Fatalf("unexpected verdict: %+v", submitted)
	}
	inbox, err = s.Inbox()
	if err != nil || len(inbox.Sessions) != 1 || len(inbox.Reviews) != 1 ||
		inbox.Reviews[0].Check != "failed" || inbox.Reviews[0].CheckStage != "" {
		t.Fatalf("failed check was missing from history: %+v, %v", inbox, err)
	}
}

func TestSessionCloseRequiresAuthorizedBrowserOrigin(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{AuthorizeRoot: filepath.Abs})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	session := newTestAgent(t, s, "a")
	origin, _ := url.Parse("https://review.example.test")
	browser := s.Browser(http.NotFoundHandler(), BrowserAccess{ProxyOrigin: origin})
	for _, tc := range []struct {
		id, identity, origin, body string
		status                     int
	}{
		{session.ID, "", origin.String(), "{}", http.StatusUnauthorized},
		{session.ID, "reviewer", "", "{}", http.StatusForbidden},
		{session.ID, "reviewer", "https://other.example.test", "{}", http.StatusForbidden},
		{session.ID, "reviewer", origin.String(), `{"hidden":false}`, http.StatusBadRequest},
		{"missing", "reviewer", origin.String(), "{}", http.StatusNotFound},
		{session.ID, "reviewer", origin.String(), "{}", http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, origin.String()+"/api/sessions/"+tc.id+"/close", strings.NewReader(tc.body))
		req.Header.Set("X-ReviewHatch-User", tc.identity)
		req.Header.Set("Origin", tc.origin)
		resp := httptest.NewRecorder()
		browser.ServeHTTP(resp, req)
		if resp.Code != tc.status {
			t.Errorf("session close returned %d, want %d", resp.Code, tc.status)
		}
	}
	stored, err := s.Agent(strings.Repeat("a", 32))
	if err != nil || !stored.Hidden {
		t.Fatalf("authorized close did not hide the session: %+v, %v", stored, err)
	}
}

func TestInboxHidesSessionsWithoutActivity(t *testing.T) {
	limit := 0
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot:       filepath.Abs,
		RecentActivityLimit: &limit,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	active := newTestAgent(t, s, "a")
	idle := newTestAgent(t, s, "b")
	if _, err := s.SetSessionName(t.Context(), idle, SessionNameUpdate{Name: new("Named before use")}); err != nil {
		t.Fatal(err)
	}
	view, err := s.Inbox()
	if err != nil || len(view.Sessions) != 0 {
		t.Fatalf("unused sessions appeared: %+v, %v", view, err)
	}
	if _, err := s.Submit(t.Context(), active, Proposal{
		RequestID: "first", Kind: "markdown", Title: "First note", Markdown: "A note.",
	}); err != nil {
		t.Fatal(err)
	}
	view, err = s.Inbox()
	if err != nil || len(view.Sessions) != 1 || view.Sessions[0].ID != active.ID || len(view.Reviews) != 0 {
		t.Fatalf("expected the active session even with recent rows hidden: %+v, %v", view, err)
	}
}
