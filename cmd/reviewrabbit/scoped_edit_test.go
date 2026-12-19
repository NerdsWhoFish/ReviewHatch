package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"
)

func TestCrossDirectoryEditStaysWithNativeSession(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	workspace := filepath.Join(home, "work")
	target := filepath.Join(home, ".codex")
	data := filepath.Join(home, "data")
	for _, dir := range []string{workspace, target, filepath.Join(data, "snapshots")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	conf := filepath.Join(target, "config.toml")
	write(conf, "enabled = false\n")
	write(filepath.Join(target, "unrelated.txt"), "private fixture\n")
	write(filepath.Join(workspace, "Brewfile"), "brew 'old'\n")
	cfg := config.Config{DataDir: data, Agent: config.Agent{TrustAllDirectories: true}}
	patch := "*** Begin Patch\n*** Update File: " + conf + "\n@@\n-enabled = false\n+enabled = true\n" +
		"*** Update File: Brewfile\n@@\n-brew 'old'\n+brew 'new'\n*** End Patch"
	input, err := json.Marshal(map[string]string{"command": patch})
	if err != nil {
		t.Fatal(err)
	}
	event := agenthook.Event{Host: agenthook.Codex, Name: agenthook.PreToolUse,
		SessionID: "native-fixture", CWD: workspace, ToolName: "apply_patch", ToolInput: input}
	prepared, err := prepareHookFiles(cfg, event, workspace)
	if err != nil || prepared.scope != homeScope || len(prepared.files) != 2 || prepared.partial {
		t.Fatalf("cross-directory patch: %+v, error %v", prepared, err)
	}
	proposal := review.Proposal{Title: "Edit config and Brewfile", RequestID: "edit-1", Kind: "edit", Scope: prepared.scope}
	for _, file := range prepared.files {
		proposal.Files = append(proposal.Files, review.File(file))
	}
	ops, closeNavigation := reviewOperations(cfg)
	t.Cleanup(closeNavigation)
	service, err := review.OpenService(data, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	registration := review.Registration{Agent: "codex", Name: "Native fixture", Root: workspace, NativeID: event.SessionID}
	impostor := registration
	if _, err := service.Register("ordinary-agent-credential-000000000", impostor); err != review.ErrForbidden {
		t.Fatalf("unverified native registration: %v", err)
	}
	impostor.Agent = "adapter"
	impostor.NativeID = "other-agent"
	unscoped, err := service.Register("ordinary-agent-credential-000000000", impostor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Submit(t.Context(), unscoped, proposal); err != review.ErrForbidden {
		t.Fatalf("unauthenticated scoped edit: %v", err)
	}
	credential, err := sessionToken(cfg, event, workspace)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Register(credential, registration); err != nil {
		t.Fatal(err)
	}
	session, err := service.Agent(credential)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	type submission struct {
		verdict review.Verdict
		err     error
	}
	result := make(chan submission, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		verdict, err := service.Submit(ctx, session, proposal)
		result <- submission{verdict, err}
	}()
	defer func() {
		cancel()
		<-finished
	}()
	var pending review.Summary
	for pending.ID == "" {
		changed := service.Changed()
		inbox, err := service.Inbox()
		if err != nil {
			t.Fatal(err)
		}
		if len(inbox.Reviews) == 1 {
			item := inbox.Reviews[0]
			if len(inbox.Sessions) != 1 || item.SessionID != session.ID || (item.Status != review.Linting && item.Status != review.Pending) {
				t.Fatalf("cross-directory edit did not enter native session review: %+v", inbox)
			}
			if item.Status == review.Pending {
				pending = item
				break
			}
		}
		select {
		case <-changed:
		case submitted := <-result:
			t.Fatalf("edit finished before review: %+v", submitted)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	snapshot, err := reviewtools.OpenSnapshot(filepath.Join(data, "snapshots", pending.ID))
	if err != nil {
		t.Fatal(err)
	}
	if actual, err := snapshot.ReadFile("after", ".codex/config.toml"); err != nil || string(actual) != "enabled = true\n" {
		t.Fatalf("changed config missing from snapshot: %q, %v", actual, err)
	}
	if _, err := snapshot.ReadFile("after", ".codex/unrelated.txt"); !os.IsNotExist(err) {
		t.Fatalf("snapshot included an unrelated file: %v", err)
	}
	if _, err := service.Decide(ctx, pending.ID, review.Decision{Revision: pending.Revision, Action: "approve"}); err != nil {
		t.Fatal(err)
	}
	submitted := <-result
	if submitted.err != nil || !submitted.verdict.Released {
		t.Fatalf("approved patch was not released: %+v", submitted)
	}
}
