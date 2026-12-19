package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/cli"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/server"
)

func TestConfiguredDefaultModeForNewSessions(t *testing.T) {
	root := t.TempDir()
	conf := filepath.Join(root, "reviewhatch.yaml")
	open := func(t *testing.T, mode string) *review.Service {
		t.Helper()
		body := "agent:\n  default_mode: " + mode + "\ntrusted_projects: [" + root + "]\n"
		if err := os.WriteFile(conf, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(conf)
		if err != nil {
			t.Fatal(err)
		}
		ops, closeNavigation := reviewOperations(cfg)
		t.Cleanup(closeNavigation)
		service, err := review.OpenService(cfg.DataDir, ops)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := service.Close(); err != nil {
				t.Error(err)
			}
		})
		return service
	}
	checkMode := func(t *testing.T, service *review.Service, session, want string) {
		t.Helper()
		registered, err := service.Register(strings.Repeat(session, 8), review.Registration{
			Agent: "test-adapter", NativeID: session, Name: session, Root: root,
		})
		if err != nil {
			t.Fatal(err)
		}
		if registered.Mode != want {
			t.Fatalf("session %q has mode %q, want %q", session, registered.Mode, want)
		}
	}
	if !t.Run("blocking startup", func(t *testing.T) {
		checkMode(t, open(t, review.Blocking), "first", review.Blocking)
	}) {
		return
	}
	t.Run("non-blocking restart", func(t *testing.T) {
		service := open(t, review.NonBlocking)
		checkMode(t, service, "second", review.NonBlocking)
		checkMode(t, service, "first", review.Blocking)
	})
}

func TestAgentModeBeforeFirstEdit(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "rh-mode-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("CODEX_THREAD_ID", "new-native-thread")
	t.Setenv("REVIEWHATCH_AGENT_TOKEN", "")
	conf := filepath.Join(root, "reviewhatch.yaml")
	if err := os.WriteFile(conf, []byte("trusted_projects: ["+root+"]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(conf)
	if err != nil {
		t.Fatal(err)
	}
	ops, closeNavigation := reviewOperations(cfg)
	t.Cleanup(closeNavigation)
	ops.Check = func(context.Context, review.Session, review.Review) ([]review.Finding, error) { return nil, nil }
	ops.Baseline = nil
	service, err := review.OpenService(cfg.DataDir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	listener, err := server.ListenUnix(cfg.Agent.Socket)
	if err != nil {
		t.Fatal(err)
	}
	api := &http.Server{Handler: service.AgentAPI()}
	stopped := make(chan error, 1)
	go func() { stopped <- api.Serve(listener) }()
	t.Cleanup(func() {
		_ = api.Close()
		if err := <-stopped; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run := func(args ...string) (string, error) {
		app := cli.New(nil, agentCommands())
		var output bytes.Buffer
		app.Writer = &output
		err := app.Run(ctx, append([]string{"reviewhatch", "--config", conf, "agent", "mode"}, args...))
		return strings.TrimSpace(output.String()), err
	}
	if _, err := run("off"); err == nil {
		t.Fatal("accepted an invalid mode")
	}
	if mode, err := run(review.NonBlocking); err != nil || mode != review.NonBlocking {
		t.Fatalf("set mode before SessionStart: %q, %v", mode, err)
	}
	inbox, err := service.Inbox()
	if err != nil || len(inbox.Sessions) != 0 {
		t.Fatalf("registering for a mode change made the session visible before it started: %+v, %v", inbox.Sessions, err)
	}
	event := agenthook.Event{Host: agenthook.Codex, Name: agenthook.SessionStart, Source: "startup", SessionID: "new-native-thread", CWD: root}
	if _, err := handleHook(ctx, cfg, event); err != nil {
		t.Fatal(err)
	}
	inbox, err = service.Inbox()
	if err != nil || len(inbox.Sessions) != 1 || inbox.Sessions[0].Mode != review.NonBlocking || len(inbox.Reviews) != 0 {
		t.Fatalf("SessionStart did not show the session before its first edit: %+v, %v", inbox, err)
	}
	sessionID := inbox.Sessions[0].ID
	if err := service.CloseSession(ctx, sessionID); err != nil {
		t.Fatal(err)
	}
	event.Source = "compact"
	if _, err := handleHook(ctx, cfg, event); err != nil {
		t.Fatal(err)
	}
	inbox, err = service.Inbox()
	if err != nil || len(inbox.Sessions) != 0 {
		t.Fatalf("compaction reopened a closed session: %+v, %v", inbox.Sessions, err)
	}
	event.Source = "resume"
	if _, err := handleHook(ctx, cfg, event); err != nil {
		t.Fatal(err)
	}
	inbox, err = service.Inbox()
	if err != nil || len(inbox.Sessions) != 1 || inbox.Sessions[0].ID != sessionID || inbox.Sessions[0].Mode != review.NonBlocking {
		t.Fatalf("resuming did not reopen the same session with its saved mode: %+v, %v", inbox.Sessions, err)
	}
	modeRequest := httptest.NewRequest(http.MethodPost, "http://localhost/api/sessions/"+sessionID+"/mode", strings.NewReader(`{"mode":"blocking"}`))
	modeRequest.Header.Set("Origin", "http://localhost")
	modeResponse := httptest.NewRecorder()
	service.Browser(http.NotFoundHandler(), review.BrowserAccess{}).ServeHTTP(modeResponse, modeRequest)
	if modeResponse.Code != http.StatusOK {
		t.Fatalf("Inbox could not change the mode before the first edit: %d %s", modeResponse.Code, modeResponse.Body)
	}
	if mode, err := run(review.NonBlocking); err != nil || mode != review.NonBlocking {
		t.Fatalf("restore non-blocking: %q, %v", mode, err)
	}
	token, err := sessionToken(cfg, event, root)
	if err != nil {
		t.Fatal(err)
	}
	client := newAgentClient(cfg.Agent.Socket, token)
	if err := registerHook(ctx, client, event, root); err != nil {
		t.Fatal(err)
	}
	var verdict review.Verdict
	proposal := review.Proposal{RequestID: "first-edit", Kind: "edit", Title: "First edit",
		Files: []review.File{{Path: "example.txt", After: new("example\n")}}}
	if err := client.send(ctx, "reviews", proposal, &verdict); err != nil || !verdict.Released {
		t.Fatalf("first edit did not release after checks: %+v, %v", verdict, err)
	}
	if mode, err := run(review.Blocking); err != nil || mode != review.Blocking {
		t.Fatalf("switch back to blocking: %q, %v", mode, err)
	}
	inbox, err = service.Inbox()
	if err != nil || len(inbox.Sessions) != 1 || inbox.Sessions[0].Mode != review.Blocking {
		t.Fatalf("Inbox did not reflect the mode change: %+v, %v", inbox.Sessions, err)
	}
	first, err := service.Review(verdict.ID)
	if err != nil || first.Mode != review.NonBlocking {
		t.Fatalf("mode of the first edit changed: %q, %v", first.Mode, err)
	}
}
