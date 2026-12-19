package review

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func nativeBatchFixture(t *testing.T, ops Operations) (*Service, Session, Proposal, Proposal) {
	t.Helper()
	ops.AuthorizeRoot = filepath.Abs
	ops.AuthenticateNative = func(Session) bool { return true }
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	token := strings.Repeat("c", 32)
	_, err = s.Register(token, Registration{Agent: "codex", Name: "Batch", NativeID: "native-session", Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := s.Agent(token)
	if err != nil {
		t.Fatal(err)
	}
	first, second := testProposal(), testProposal()
	first.NativeTurnID, second.NativeTurnID = "same-turn", "same-turn"
	first.RequestID, second.RequestID = "first-tool", "second-tool"
	first.Files, second.Files = first.Files[:1], second.Files[1:]
	return s, agent, first, second
}

func TestNativeEditBatchUsesOneGateAndSeparateApplicationReceipts(t *testing.T) {
	checked := make(chan Review, 2)
	s, agent, first, second := nativeBatchFixture(t, Operations{
		Check: func(_ context.Context, _ Session, item Review) ([]Finding, error) {
			checked <- item
			return nil, nil
		},
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	first.NoteKey, second.NoteKey = strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, note := range []QueuedNote{
		{PatchKey: first.NoteKey, Comment: Comment{Path: "one.go", Side: "new", Line: 1, Body: "First note"}},
		{PatchKey: second.NoteKey, Comment: Comment{Path: "two.go", Side: "new", Line: 1, Body: "Second note"}},
		{PatchKey: second.NoteKey, Comment: Comment{Path: "one.go", Side: "new", Line: 1, Body: "Wrong patch"}},
	} {
		if err := s.queueNote(ctx, agent, note); err != nil {
			t.Fatal(err)
		}
	}
	a := submitAsync(ctx, s, agent, first)
	b := submitAsync(ctx, s, agent, second)
	queued := awaitReview(t, s, agent.ID, Linting)
	if queued.CheckStage != editStageQueued || queued.Revision != "" {
		t.Fatalf("batch collection was missing from the Inbox: %+v", queued)
	}
	preview, err := s.Review(queued.ID)
	if err != nil || len(preview.Files) == 0 {
		t.Fatalf("queued batch preview was unavailable: %+v, %v", preview, err)
	}
	item := awaitReview(t, s, agent.ID, Pending)
	frozen := <-checked
	if queued.ID != item.ID || item.ID != frozen.ID || len(frozen.Files) != 2 || len(frozen.Annotations) != 2 {
		t.Fatalf("batch freeze lost a member or its notes: %+v", frozen)
	}
	digests := []Proposal{first, second}
	for _, p := range digests {
		replay, err := s.Submit(ctx, agent, p)
		if err != nil || replay.ID != item.ID || replay.Released {
			t.Fatalf("unexpected member replay: %+v, %v", replay, err)
		}
	}
	mutated := second
	mutated.Title = "Different tool"
	if _, err := s.Submit(ctx, agent, mutated); !errors.Is(err, ErrConflict) {
		t.Fatalf("mismatched member replay: %v", err)
	}
	if _, err := s.Decide(ctx, item.ID, Decision{Revision: item.Revision, Action: "approve"}); err != nil {
		t.Fatal(err)
	}
	one, two := <-a, <-b
	if one.err != nil || two.err != nil || !one.verdict.Released || !two.verdict.Released ||
		one.verdict.ID != item.ID || two.verdict.ID != item.ID ||
		one.verdict.ApplyMember == "" || two.verdict.ApplyMember == "" || one.verdict.ApplyMember == two.verdict.ApplyMember {
		t.Fatalf("batch results do not share a gate and identify each tool: %+v, %+v", one, two)
	}
	report := func(v Verdict, path string, applied bool) error {
		return s.reportApplication(ctx, agent, v.ID, v.Revision, applied, Application{
			ApplyMember: v.ApplyMember,
			Files:       []FileApplication{{Path: path, Applied: applied}},
		})
	}
	if err := report(one.verdict, "two.go", true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("receipt authorized another member's path: %v", err)
	}
	for range 2 {
		if err := report(two.verdict, "two.go", false); err != nil {
			t.Fatal(err)
		}
	}
	released, err := s.Review(item.ID)
	if err != nil || released.Status != Released || released.Application == nil || !released.Application.Failed {
		t.Fatalf("the first receipt must expose the failure without resolving the batch: %+v, %v", released, err)
	}
	if err := report(one.verdict, "one.go", true); err != nil {
		t.Fatal(err)
	}
	final, err := s.Review(item.ID)
	if err != nil || final.Status != ApplyFailed || final.Application == nil || len(final.Application.Files) != 2 ||
		!slices.Contains(final.Application.Files, FileApplication{Path: "one.go", Applied: true}) ||
		!slices.Contains(final.Application.Files, FileApplication{Path: "two.go"}) {
		t.Fatalf("the partial write outcome was lost: %+v, %v", final, err)
	}
}

func TestNativeEditBatchCancelsSharedGateWhenMemberDisconnects(t *testing.T) {
	checking := make(chan struct{}, 2)
	s, agent, first, second := nativeBatchFixture(t, Operations{
		Check: func(ctx context.Context, _ Session, item Review) ([]Finding, error) {
			if len(item.Files) != 2 {
				t.Error("both native edits must be present before checks run")
			}
			checking <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	firstCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	a := submitAsync(firstCtx, s, agent, first)
	b := submitAsync(ctx, s, agent, second)
	select {
	case <-checking:
	case <-ctx.Done():
		t.Fatal("batch did not reach the checks")
	}
	cancel()
	for _, result := range []submission{<-a, <-b} {
		if !errors.Is(result.err, context.Canceled) || result.verdict.Released {
			t.Fatalf("a disconnected batch released a tool: %+v", result)
		}
	}
}

func TestNativeEditBatchRejectsPathAliases(t *testing.T) {
	s, agent, first, second := nativeBatchFixture(t, Operations{})
	first.Files[0].Path, second.Files[0].Path = "Café.go", "CAFE\u0301.go"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a := submitAsync(ctx, s, agent, first)
	b := submitAsync(ctx, s, agent, second)
	var rejected submission
	var survivor <-chan submission
	select {
	case rejected = <-a:
		survivor = b
	case rejected = <-b:
		survivor = a
	case <-ctx.Done():
		t.Fatal("neither aliased submission was rejected")
	}
	if !errors.Is(rejected.err, ErrConflict) || rejected.verdict.Released {
		t.Fatalf("aliased path reached the same gate: %+v", rejected)
	}
	item := awaitReview(t, s, agent.ID, Pending)
	full, err := s.Review(item.ID)
	if err != nil || len(full.Files) != 1 {
		t.Fatalf("expected one disjoint edit, got %v, %v", full.Files, err)
	}
	if _, err := s.Decide(ctx, item.ID, Decision{Revision: item.Revision, Action: "approve"}); err != nil {
		t.Fatal(err)
	}
	result := <-survivor
	if result.err != nil || !result.verdict.Released || result.verdict.ApplyMember != "" {
		t.Fatalf("single-tool fallback did not release: %+v", result)
	}
}

func TestNativeEditBatchKeepsTurnsSeparate(t *testing.T) {
	s, agent, first, second := nativeBatchFixture(t, Operations{DefaultMode: NonBlocking})
	second.NativeTurnID = "different-turn"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a := submitAsync(ctx, s, agent, first)
	b := submitAsync(ctx, s, agent, second)
	one, two := <-a, <-b
	if one.err != nil || two.err != nil || !one.verdict.Released || !two.verdict.Released ||
		one.verdict.ID == two.verdict.ID || one.verdict.ApplyMember != "" || two.verdict.ApplyMember != "" {
		t.Fatalf("different turns used the same release: %+v, %+v", one, two)
	}
}
