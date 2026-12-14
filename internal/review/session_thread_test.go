package review

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeThreadSharesInboxAcrossWorkingDirectories(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		DefaultMode: NonBlocking, AuthorizeRoot: filepath.Abs, AuthenticateNative: func(Session) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	register := func(letter, nativeID, path string) Session {
		t.Helper()
		token := strings.Repeat(letter, 32)
		if _, err := s.Register(token, Registration{Agent: "codex", NativeID: nativeID, Root: path, Name: "Same name"}); err != nil {
			t.Fatal(err)
		}
		agent, err := s.Agent(token)
		if err != nil {
			t.Fatal(err)
		}
		return agent
	}
	submit := func(agent Session, request string) string {
		t.Helper()
		verdict, err := s.Submit(t.Context(), agent, Proposal{
			RequestID: request, Kind: "markdown", Title: request, Markdown: "Review text",
		})
		if err != nil {
			t.Fatal(err)
		}
		return verdict.ID
	}
	main := register("a", "same-thread", "/primary")
	side := register("b", "same-thread", "/other")
	independent := register("c", "another-thread", "/primary")
	baseReview := submit(main, "first")
	sideReview := submit(side, "second")
	submit(independent, "third")
	if _, err := s.SetSessionName(t.Context(), side, SessionNameUpdate{Name: new("Shared name")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSessionDescription(t.Context(), side, SessionDescriptionUpdate{Description: new(" Trace the review flow ")}); err != nil {
		t.Fatal(err)
	}
	inbox, err := s.Inbox()
	if err != nil || len(inbox.Sessions) != 2 || inbox.SessionAliases[side.ID] != main.ID {
		t.Fatalf("expected two threads and a working directory alias: %+v, %v", inbox, err)
	}
	for _, session := range inbox.Sessions {
		if session.ID == main.ID && session.Name != "Shared name" {
			t.Fatalf("renaming through an alternate root did not update the group: %+v", session)
		}
		if (session.ID == main.ID && session.Description != "Trace the review flow") ||
			(session.ID == independent.ID && session.Description != "") {
			t.Fatalf("description did not stay with its thread: %+v", session)
		}
	}
	for _, item := range inbox.Reviews {
		switch item.ID {
		case baseReview:
			if item.SessionID != main.ID || item.WorkingDirectory != "" {
				t.Fatalf("unexpected primary root label: %+v", item)
			}
		case sideReview:
			if item.SessionID != main.ID || item.WorkingDirectory != side.Root {
				t.Fatalf("unexpected alternate root label: %+v", item)
			}
		}
	}
	if review, err := s.Review(sideReview); err != nil || review.SessionID != side.ID {
		t.Fatalf("grouping must preserve the original review owner: %+v, %v", review, err)
	}
	if err := s.SetMode(t.Context(), side.ID, Blocking); err != nil {
		t.Fatal(err)
	}
	held, _, err := s.begin(t.Context(), main, testProposal())
	if err != nil || held.Mode != Blocking {
		t.Fatalf("alternate root mode change did not reach the main root: %+v, %v", held, err)
	}
	if err := s.SetMode(t.Context(), main.ID, NonBlocking); err != nil {
		t.Fatal(err)
	}
	moved := register("d", "same-thread", "/future")
	if moved.Mode != NonBlocking || moved.Description != "Trace the review flow" {
		t.Fatalf("new working directory lost the thread mode or description: %+v", moved)
	}
	if _, err := s.SetSessionDescription(t.Context(), moved, SessionDescriptionUpdate{Description: new("Verify the fix")}); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{strings.Repeat("a", 32), strings.Repeat("b", 32)} {
		if agent, err := s.Agent(token); err != nil || agent.Description != "Verify the fix" {
			t.Fatalf("description update did not reach another directory: %+v, %v", agent, err)
		}
	}
	for _, agent := range []Session{side, moved} {
		verdict, err := s.Submit(t.Context(), agent, testProposal())
		if err != nil || !verdict.Released {
			t.Fatalf("thread mode did not apply to %s: %+v, %v", agent.Root, verdict, err)
		}
	}
	if err := s.updateTasks(t.Context(), main, TaskUpdate{
		ToolUseID: "add-tasks", Tasks: []Task{{Step: "Review workspace changes", Status: "pending"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.updateTasks(t.Context(), side, TaskUpdate{ToolUseID: "clear-tasks", Tasks: []Task{}}); err != nil {
		t.Fatal(err)
	}
	inbox, err = s.Inbox()
	if err != nil {
		t.Fatal(err)
	}
	for _, session := range inbox.Sessions {
		if session.ID == main.ID && len(session.Tasks) != 0 {
			t.Fatal("clearing tasks from the alternate root left stale tasks in the inbox")
		}
	}
	if err := s.CloseSession(t.Context(), side.ID); err != nil {
		t.Fatal(err)
	}
	inbox, err = s.Inbox()
	if err != nil {
		t.Fatal(err)
	}
	for _, session := range inbox.Sessions {
		if session.ID == main.ID && !session.Hidden {
			t.Fatal("closing from the alternate root left the group visible")
		}
	}
}
