package review

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestSlowRenderDoesNotBlockWritersOrInbox(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs,
		Render: func(_ Session, _ Review, delivery Delivery) (string, error) {
			close(entered)
			<-release
			return delivery.Event, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	agent := newTestAgent(t, s, "a")
	plan, err := s.Submit(t.Context(), agent, Proposal{RequestID: "plan", Title: "Plan", Kind: "markdown", Markdown: "# Plan\n"})
	if err != nil {
		t.Fatal(err)
	}
	note := []Comment{{Body: "Split this step."}}
	if _, err := s.Decide(t.Context(), plan.ID, Decision{Revision: plan.Revision, Action: "feedback", Comments: note}); err != nil {
		t.Fatal(err)
	}

	claimed := make(chan error, 1)
	go func() {
		feedback, err := s.ClaimFeedback(context.Background(), agent, "")
		if err == nil && feedback.Text != "feedback" {
			t.Errorf("unexpected feedback text %q", feedback.Text)
		}
		claimed <- err
	}()
	<-entered

	done := make(chan error, 1)
	go func() {
		if _, err := s.Inbox(); err != nil {
			done <- err
			return
		}
		done <- s.StartSession(t.Context(), agent.ID)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a rendering claim blocked the Inbox and session writes")
	}
	close(release)
	if err := <-claimed; err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimFeedback(t.Context(), agent, ""); err == nil {
		t.Fatal("a delivery was claimed twice")
	}
}

func TestIdleWakeLoopDoesNotWrite(t *testing.T) {
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), Operations{
		AuthorizeRoot: filepath.Abs,
		Render:        func(Session, Review, Delivery) (string, error) { return "", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	newTestAgent(t, s, "a")
	writes := func() int64 {
		stats := s.db.Stats()
		return stats.TxStats.GetWrite()
	}
	before := writes()
	for range 5 {
		s.deliverNext(t.Context(), func(context.Context, Session, Feedback) string {
			t.Error("an idle Inbox woke an agent")
			return ""
		})
	}
	if after := writes(); after != before {
		t.Fatalf("idle wake loop wrote %d pages", after-before)
	}
}
