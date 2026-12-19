package main

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/server"
)

func TestConfiguredReviewerMetadataInInbox(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "reviewhatch.yaml")
	const body = `agent:
  trust_all_directories: true
agent_reviews:
  - name: maintainability
    description: '  Evaluate package boundaries and test coverage.  '
    enabled: true
    harness: codex
    model: gpt-6.2-sol
    effort: medium
    prompt: Internal fixture reviewer instructions.
  - name: explicit-off
    enabled: false
    harness: codex
    prompt: Review the frozen change.
  - name: implicit-off
    harness: codex
    prompt: Review the frozen change.
`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	ops, closeRuntime := reviewOperations(cfg)
	t.Cleanup(closeRuntime)
	broker, err := review.OpenService(cfg.DataDir, ops)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = broker.Close() })
	session, err := broker.Register(strings.Repeat("a", 32), review.Registration{
		Agent: "fixture", Name: "Fixture", Root: root, NativeID: "reviewer-metadata",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.StartSession(t.Context(), session.ID); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:41871/api/inbox", nil)
	response := httptest.NewRecorder()
	broker.Browser(http.NotFoundHandler(), review.BrowserAccess{}).ServeHTTP(response, request)
	var inbox struct {
		Sessions []struct {
			AgentReviewers []map[string]any `json:"agentReviewers"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &inbox); response.Code != http.StatusOK || err != nil {
		t.Fatalf("Inbox response %d: %s", response.Code, response.Body.String())
	}
	want := []map[string]any{
		{
			"name": "maintainability", "description": "Evaluate package boundaries and test coverage.",
			"harness": "codex", "model": "gpt-6.2-sol", "effort": "medium", "enabled": true,
		},
		{"name": "explicit-off", "harness": "codex", "enabled": false},
		{"name": "implicit-off", "harness": "codex", "enabled": false},
	}
	if len(inbox.Sessions) != 1 || len(inbox.Sessions[0].AgentReviewers) != len(want) {
		t.Fatalf("expected all configured reviewers in one chat: %+v", inbox.Sessions)
	}
	for index, option := range inbox.Sessions[0].AgentReviewers {
		if !maps.Equal(option, want[index]) {
			t.Fatalf("Inbox reviewer metadata: %+v, want %+v", option, want[index])
		}
	}
}

func TestNativeReviewerBroker(t *testing.T) {
	harness := os.Getenv("REVIEWHATCH_TEST_NATIVE_REVIEWER")
	if harness != "codex" && harness != "claude" {
		t.Skip("set REVIEWHATCH_TEST_NATIVE_REVIEWER to a signed-in harness")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	runDir, err := os.MkdirTemp("", "rh-native-broker-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(runDir) }()
	socket := filepath.Join(runDir, "agent.sock")
	listener, err := server.ListenUnix(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	runtime := newReviewerRuntime(socket)
	defer runtime.shutdown()
	broker, err := review.OpenService(filepath.Join(runDir, "data"), review.Operations{
		AuthorizeRoot: filepath.Abs,
		ReviewerProfiles: func(string) []review.ReviewerProfile {
			return []review.ReviewerProfile{{
				Name: "synthetic", Harness: harness, MaxTurns: 2, TimeoutSeconds: 55,
				Prompt: "This is a synthetic integration check. Approve this trivial fixture using the ReviewRabbit verdict interface.",
			}}
		},
		RunReviewerTurn: runtime.run,
		CloseReviewer:   runtime.close,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = broker.Close() }()
	agentServer := &http.Server{Handler: broker.AgentAPI(), ReadHeaderTimeout: time.Second}
	go func() { _ = agentServer.Serve(listener) }()
	defer func() { _ = agentServer.Close() }()
	token := strings.Repeat("a", 32)
	session, err := broker.Register(token, review.Registration{
		Agent: "fixture", Name: "Fixture", Root: t.TempDir(), NativeID: "native-reviewer-broker",
	})
	if err != nil {
		t.Fatal(err)
	}
	origin := "http://127.0.0.1:41871"
	request := httptest.NewRequest(http.MethodPost, origin+"/api/sessions/"+session.ID+"/agent-reviewers",
		strings.NewReader(`{"name":"synthetic","enabled":true}`))
	request.Header.Set("Origin", origin)
	response := httptest.NewRecorder()
	broker.Browser(http.NotFoundHandler(), review.BrowserAccess{}).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("could not enable native reviewer: %d %s", response.Code, response.Body.String())
	}
	agent, err := broker.Agent(token)
	if err != nil {
		t.Fatal(err)
	}

	var original *reviewerProcess
	for _, id := range []string{"first-batch", "second-batch", "non-blocking-batch"} {
		expected := review.Pending
		if id == "non-blocking-batch" {
			expected = review.Released
			if err := broker.SetMode(ctx, session.ID, review.NonBlocking); err != nil {
				t.Fatal(err)
			}
			agent, err = broker.Agent(token)
			if err != nil {
				t.Fatal(err)
			}
		}
		after := "example is approved\n"
		verdicts, failures := make(chan review.Verdict, 1), make(chan error, 1)
		go func() {
			verdict, err := broker.Submit(ctx, agent, review.Proposal{
				RequestID: id, Title: id, Kind: "edit", Files: []review.File{{Path: "fixture.txt", After: &after}},
			})
			verdicts <- verdict
			failures <- err
		}()
		var result review.Summary
		for result.ID == "" {
			changed := broker.Changed()
			inbox, err := broker.Inbox()
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range inbox.Reviews {
				if item.Title == id && item.CheckStage == "" && !item.AgentReviewPending && len(item.AgentReviews) == 1 {
					result = item
					break
				}
			}
			if result.ID != "" {
				break
			}
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatal("native reviewer did not finish before the integration test deadline")
			}
		}
		if result.Status != expected || result.AgentReviews[0].Status != review.Approved {
			t.Fatalf("native verdict did not pass through the expected gate: %+v", result)
		}
		runtime.mu.Lock()
		var process *reviewerProcess
		for key, candidate := range runtime.sessions {
			if key.name == "synthetic" {
				process = candidate
				break
			}
		}
		runtime.mu.Unlock()
		if process == nil || (original != nil && process != original) {
			t.Fatal("native reviewer process was not reused for the second batch")
		}
		original = process
		if expected == review.Pending {
			if _, err := broker.Decide(ctx, result.ID, review.Decision{Action: "approve", Revision: result.Revision}); err != nil {
				t.Fatal(err)
			}
		}
		if verdict, err := <-verdicts, <-failures; err != nil || !verdict.Released {
			t.Fatalf("review decisions did not release the edit: %+v, %v", verdict, err)
		}
	}
}
