package review

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestInboxOpensForNewEditOnlyWhenDisconnected(t *testing.T) {
	opened := make(chan struct{}, 4)
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		DefaultMode:   NonBlocking,
		AuthorizeRoot: filepath.Abs,
		OpenInbox: func(context.Context) error {
			opened <- struct{}{}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	agent := newTestAgent(t, s, "a")
	disconnectFirst := s.connectBrowser()
	disconnectLast := s.connectBrowser()
	disconnectFirst()
	p := testProposal()
	_, err = s.Submit(t.Context(), agent, p)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	openWhileConnected := !s.lastBrowserOpen.IsZero()
	s.mu.Unlock()
	if openWhileConnected {
		t.Fatal("opened a browser with another Inbox stream connected")
	}
	disconnectLast()
	if _, err := s.Submit(t.Context(), agent, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(t.Context(), agent, Proposal{
		RequestID: "note", Kind: "markdown", Title: "Note", Markdown: "A note.",
	}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	openWithoutEdit := !s.lastBrowserOpen.IsZero()
	s.mu.Unlock()
	if openWithoutEdit {
		t.Fatal("a replay or a note opened the Inbox")
	}
	p.RequestID = "new edit"
	if _, err := s.Submit(t.Context(), agent, p); err != nil {
		t.Fatal(err)
	}
	select {
	case <-opened:
	case <-time.After(2 * time.Second):
		t.Fatal("a new edit did not open the Inbox")
	}
	s.mu.Lock()
	first := s.lastBrowserOpen
	s.mu.Unlock()
	p.RequestID = "consecutive edit"
	if _, err := s.Submit(t.Context(), agent, p); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	reopenedDuringCooldown := s.lastBrowserOpen != first
	s.mu.Unlock()
	if reopenedDuringCooldown {
		t.Fatal("a second edit opened a browser before the first could connect")
	}
}
