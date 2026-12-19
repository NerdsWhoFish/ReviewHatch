package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/prompts"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/server"
)

func TestNativeEditDenialReportsStageWithoutContent(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	shortRetryWindow(t, 500*time.Millisecond)
	const private = "private-fixture-text"
	const socket = "sockets/agent.sock"
	listener, err := server.ListenUnix(socket)
	if err != nil {
		t.Fatal(err)
	}
	api := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/agent/v1/sessions" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Error(w, private, http.StatusConflict)
	})}
	done := make(chan error, 1)
	go func() { done <- api.Serve(listener) }()
	t.Cleanup(func() {
		_ = api.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})

	dir := filepath.Join(root, "prompts")
	if err := (prompts.Library{Dir: dir}).Seed(); err != nil {
		t.Fatal(err)
	}
	const valid = "*** Begin Patch\n*** Add File: " + private + ".txt\n+" + private + "\n*** End Patch"
	for _, tc := range []struct {
		name, patch, socket, prompts, want string
	}{
		{"preview", private, socket, dir, "patch needs canonical begin and end markers"},
		{"broker", valid, socket, dir, "review submission failed. The broker returned HTTP 409"},
		{"socket", valid, private + ".sock", dir, "session registration failed. ReviewRabbit is restarting or unreachable"},
		{"missing template", private, socket, "", "patch needs canonical begin and end markers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input, err := json.Marshal(map[string]string{"command": tc.patch})
			if err != nil {
				t.Fatal(err)
			}
			event := agenthook.Event{Host: agenthook.Codex, Name: agenthook.PreToolUse, ToolName: "apply_patch",
				CWD: root, ToolUseID: "tool-" + private, SessionID: "session-" + private, ToolInput: input}
			cfg := config.Config{DataDir: filepath.Join(root, "data"), Agent: config.Agent{Socket: tc.socket},
				TrustedProjects: []string{root}, PromptsDir: tc.prompts}
			var output, diagnostics bytes.Buffer
			if err := runHook(t.Context(), cfg, event, &output, &diagnostics); err != nil {
				t.Fatal(err)
			}
			var verdict struct {
				HookSpecificOutput struct {
					PermissionDecision       string
					PermissionDecisionReason string
				}
			}
			if err := json.Unmarshal(output.Bytes(), &verdict); err != nil {
				t.Fatal(err)
			}
			if verdict.HookSpecificOutput.PermissionDecision != "deny" {
				t.Fatalf("unexpected verdict %q", verdict.HookSpecificOutput.PermissionDecision)
			}
			for _, message := range []string{verdict.HookSpecificOutput.PermissionDecisionReason, diagnostics.String()} {
				if !strings.Contains(message, tc.want) || strings.Contains(message, private) || strings.Contains(message, root) {
					t.Errorf("unexpected diagnostic %q", message)
				}
			}
		})
	}
}

func TestBrokerFailureRedactsUnderlyingErrors(t *testing.T) {
	const private = "private-fixture"
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&url.Error{Op: private, URL: "http://example.invalid/?" + private, Err: context.DeadlineExceeded}, "hook ended"},
		{&url.Error{Op: private, URL: private, Err: errors.New(private)}, "agent socket"},
		{errors.New(private), "broker response"},
	} {
		message := brokerFailure("review submission", tc.err).Error()
		if !strings.Contains(message, tc.want) || strings.Contains(message, private) {
			t.Errorf("unexpected broker diagnostic %q", message)
		}
	}
}
