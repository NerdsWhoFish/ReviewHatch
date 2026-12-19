package review

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestLegacyTurnLintChecksThreadWorkspacesAfterApplyAndRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	firstRoot, secondRoot := t.TempDir(), t.TempDir()
	checked := make(map[string]map[string][]string)
	fail := true
	ops := Operations{
		DefaultMode: NonBlocking, AuthorizeRoot: filepath.Abs, AuthenticateNative: func(Session) bool { return true },
		CaptureDeferredEdit: func(context.Context, Session, Review) error { return nil },
		Check: func(context.Context, Session, Review) ([]Finding, error) {
			t.Error("a deferred edit ran immediate lint")
			return nil, nil
		},
		CheckTurn: func(_ context.Context, agent Session, paths map[string][]string) ([]Finding, error) {
			checked[agent.Root] = paths
			if fail {
				return append(make([]Finding, 12), Finding{Path: "one.go", Message: "Missing refactor companion", Blocking: true}), nil
			}
			return nil, nil
		},
	}
	s, err := OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	register := func(root, key, thread string) Session {
		t.Helper()
		token := strings.Repeat(key, 32)
		if _, err := s.Register(token, Registration{Agent: "claude", Name: "Claude", NativeID: thread, Root: root}); err != nil {
			t.Fatal(err)
		}
		session, err := s.Agent(token)
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	first := register(firstRoot, "a", "shared-thread")
	second := register(secondRoot, "b", "shared-thread")
	foreign := register(firstRoot, "c", "other-thread")
	p := testProposal()
	p.DeferLint = true
	release := func(agent Session, id string) Verdict {
		t.Helper()
		proposal := p
		proposal.RequestID = id
		item, _, err := s.begin(t.Context(), agent, proposal)
		if err != nil {
			t.Fatal(err)
		}
		item.Status, item.LintDeferred = Released, true
		item.CheckStage = ""
		if err := s.db.Update(func(tx *bolt.Tx) error { return saveReview(tx, item) }); err != nil {
			t.Fatal(err)
		}
		verdict, err := s.handoff(t.Context(), agent, item.Review, false)
		if err != nil || !verdict.Released {
			t.Fatalf("deferred edit did not release: %+v, %v", verdict, err)
		}
		return verdict
	}
	one := release(first, "write-1")
	two := release(first, "write-2")
	three := release(second, "write-3")
	for _, applied := range []struct {
		agent   Session
		verdict Verdict
	}{{first, two}, {second, three}} {
		if err := s.ReportApply(applied.agent, applied.verdict.ID, applied.verdict.Revision, true); err != nil {
			t.Fatal(err)
		}
	}
	if result, err := s.checkTurnLint(t.Context(), foreign, true); err != nil || result.Blocked || len(checked) != 0 {
		t.Fatalf("another thread saw pending files: %+v, %v", result, err)
	}
	if result, err := s.checkTurnLint(t.Context(), second, true); err != nil || !result.Blocked || len(checked) != 0 {
		t.Fatalf("Stop bypassed the earlier unconfirmed write: %+v, %v", result, err)
	}
	if err := s.ReportApply(first, one.ID, one.Revision, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenService(dir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	advisory, err := s.checkTurnLint(t.Context(), second, false)
	if err != nil || advisory.Blocked || len(advisory.Findings) == 0 || !advisory.Findings[0].Blocking {
		t.Fatalf("batch did not return an advisory with blocking findings first: %+v, %v", advisory, err)
	}
	result, err := s.checkTurnLint(t.Context(), second, true)
	if err != nil || !result.Blocked {
		t.Fatalf("Stop unexpectedly passed lint: %+v, %v", result, err)
	}
	paths := map[string][]string{"": {"one.go", "two.go"}}
	if want := map[string]map[string][]string{firstRoot: paths, secondRoot: paths}; !reflect.DeepEqual(checked, want) {
		t.Fatalf("checks = %v, want %v", checked, want)
	}
	fail = false
	if result, err := s.checkTurnLint(t.Context(), second, true); err != nil || result.Blocked {
		t.Fatalf("clean Stop did not pass: %+v, %v", result, err)
	}
	clear(checked)
	if result, err := s.checkTurnLint(t.Context(), first, true); err != nil || result.Blocked || len(checked) != 0 {
		t.Fatalf("clean ledger was not cleared for the thread: %+v, %v", result, err)
	}
}

func TestDeferralRequestFromCustomAdapterKeepsItsOwnCheck(t *testing.T) {
	checked := false
	ops := Operations{
		DefaultMode: NonBlocking, AuthorizeRoot: filepath.Abs,
		Check: func(context.Context, Session, Review) ([]Finding, error) {
			checked = true
			return []Finding{{Blocking: true, Path: "one.go", Message: "fixture linter finding"}}, nil
		},
		CaptureDeferredEdit: func(context.Context, Session, Review) error {
			t.Error("a custom adapter deferred its check")
			return nil
		},
		CheckTurn: func(context.Context, Session, map[string][]string) ([]Finding, error) { return nil, nil },
	}
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	token := strings.Repeat("c", 32)
	if _, err := s.Register(token, Registration{Agent: "adapter", Name: "Adapter", NativeID: "adapter-thread", Root: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	session, err := s.Agent(token)
	if err != nil {
		t.Fatal(err)
	}
	p := testProposal()
	p.DeferLint = true
	verdict, err := s.Submit(t.Context(), session, p)
	if err != nil || !checked || verdict.Released || verdict.Status != Denied {
		t.Fatalf("custom adapter skipped its required check: %+v, checked=%v, %v", verdict, checked, err)
	}
}

func TestTurnLintKeepsBlockingProposalChecks(t *testing.T) {
	ops := Operations{
		DefaultMode: Blocking, AuthorizeRoot: filepath.Abs, AuthenticateNative: func(Session) bool { return true },
		Check: func(context.Context, Session, Review) ([]Finding, error) {
			return []Finding{{Blocking: true, Path: "one.go", Message: "fixture linter finding"}}, nil
		},
		CaptureDeferredEdit: func(context.Context, Session, Review) error {
			t.Error("blocking review deferred its check")
			return nil
		},
		CheckTurn: func(context.Context, Session, map[string][]string) ([]Finding, error) { return nil, nil },
	}
	s, err := OpenService(filepath.Join(t.TempDir(), "data"), ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	token := strings.Repeat("a", 32)
	if _, err := s.Register(token, Registration{Agent: "codex", Name: "Codex", NativeID: "blocking-thread", Root: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	session, err := s.Agent(token)
	if err != nil {
		t.Fatal(err)
	}
	p := testProposal()
	p.DeferLint = true
	verdict, err := s.Submit(t.Context(), session, p)
	if err != nil || verdict.Released || verdict.Status != Denied {
		t.Fatalf("blocking proposal did not enforce lint: %+v, %v", verdict, err)
	}
}
