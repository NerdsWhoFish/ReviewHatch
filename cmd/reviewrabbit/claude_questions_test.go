package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/server"
)

func TestClaudeQuestionHookAndInbox(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	cfg := config.Config{
		DataDir: filepath.Join(root, "data"), TrustedProjects: []string{root}, Agent: config.Agent{Socket: "sockets/agent.sock"},
	}
	ops, closeNavigation := reviewOperations(cfg)
	t.Cleanup(closeNavigation)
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
	stop := make(chan error, 1)
	go func() { stop <- api.Serve(listener) }()
	t.Cleanup(func() {
		_ = api.Close()
		if err := <-stop; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})

	const question = "Which color?"
	const input = `{"questions":[{"header":"Color","question":"Which color?","options":[{"label":"Blue","description":"A cool tone"},{"label":"Amber","description":"A warm tone"}],"multiSelect":false}],"metadata":{"source":"fixture"}}`
	for _, action := range []string{"answer", "dismiss", "cancel"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			event := agenthook.Event{
				Host: agenthook.Claude, Name: agenthook.PreToolUse, ToolName: "AskUserQuestion",
				SessionID: "claude-thread", ToolUseID: action, CWD: root, ToolInput: json.RawMessage(input),
			}
			done := make(chan string, 1)
			go func() {
				var output, diagnostics bytes.Buffer
				if err := runHook(ctx, cfg, event, &output, &diagnostics); err != nil {
					t.Error(err)
				}
				if diagnostics.Len() != 0 {
					t.Error("unexpected diagnostics:", diagnostics.String())
				}
				done <- strings.TrimSpace(output.String())
			}()
			item := awaitClaudeQuestion(t, ctx, service)
			if item.Title != "Claude Code question" {
				t.Fatalf("wrong review title: %q", item.Title)
			}
			if action == "cancel" {
				cancel()
			} else {
				body, err := json.Marshal(map[string]any{
					"revision": item.Revision, "answers": map[string]string{"0": "My own answer"},
				})
				if err != nil {
					t.Fatal(err)
				}
				if action == "dismiss" {
					body = []byte(`{"revision":"` + item.Revision + `"}`)
				}
				request := httptest.NewRequest(http.MethodPost, "http://localhost/api/reviews/"+item.ID+"/"+action, bytes.NewReader(body))
				request.Header.Set("Origin", "http://localhost")
				response := httptest.NewRecorder()
				service.Browser(http.NotFoundHandler(), review.BrowserAccess{}).ServeHTTP(response, request)
				if response.Code != http.StatusOK {
					t.Fatalf("browser action returned %d: %s", response.Code, response.Body)
				}
			}
			output := <-done
			if action != "answer" {
				if output != "{}" {
					t.Fatalf("native prompt did not remain available: %s", output)
				}
				return
			}
			var result struct {
				HookSpecificOutput struct {
					HookEventName      string
					PermissionDecision string
					UpdatedInput       struct {
						Questions json.RawMessage
						Metadata  map[string]string
						Answers   map[string]string
					}
				}
			}
			if err := json.Unmarshal([]byte(output), &result); err != nil {
				t.Fatal(err)
			}
			specific := result.HookSpecificOutput
			var original map[string]json.RawMessage
			if err := json.Unmarshal([]byte(input), &original); err != nil {
				t.Fatal(err)
			}
			if specific.HookEventName != agenthook.PreToolUse || specific.PermissionDecision != "allow" ||
				specific.UpdatedInput.Answers[question] != "My own answer" ||
				specific.UpdatedInput.Metadata["source"] != "fixture" ||
				!bytes.Equal(specific.UpdatedInput.Questions, original["questions"]) {
				t.Fatalf("wrong hook response: %s", output)
			}
		})
	}
}

func awaitClaudeQuestion(t *testing.T, ctx context.Context, service *review.Service) review.Summary {
	t.Helper()
	for {
		changed := service.Changed()
		inbox, err := service.Inbox()
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range inbox.Reviews {
			if item.Kind == "question" && item.Status == review.Pending {
				return item
			}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("question hook did not reach the Inbox")
		}
	}
}
