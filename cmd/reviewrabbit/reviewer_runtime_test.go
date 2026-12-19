package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/cli"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

func TestReviewerFileToolsConfineReads(t *testing.T) {
	root := t.TempDir()
	evidence := filepath.Join(t.TempDir(), "evidence.json")
	outside := filepath.Join(t.TempDir(), "outside")
	for path, content := range map[string]string{
		filepath.Join(root, "code.go"): "package test\n",
		evidence:                       "frozen evidence",
		outside:                        "outside data",
	} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	turn := review.ReviewerTurn{Root: root, EvidencePath: evidence}
	for path, expected := range map[string]string{"code.go": "package test\n", evidence: "frozen evidence"} {
		ok, got := reviewerReadFile(turn, path, 0)
		if !ok || got != expected {
			t.Fatalf("read %q: %v, %q", path, ok, got)
		}
	}
	for _, path := range []string{outside, "link", "../outside", ".", filepath.Dir(evidence)} {
		if ok, _ := reviewerReadFile(turn, path, 0); ok {
			t.Fatalf("reviewer read escaped file confinement at %q", path)
		}
	}
}

func TestClaudeReviewerRejectsExecutableEndpointPolicy(t *testing.T) {
	for name, policy := range map[string]string{
		"command hook":     `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"example"}]}]}}`,
		"plugin":           `{"enabledPlugins":{"example@host":true}}`,
		"managed MCP":      `{"managedMcpServers":{"example":{"command":"example"}}}`,
		"managed MCP file": `{"mcpServers":{"example":{"command":"example"}}}`,
		"policy helper":    `{"policyHelper":{"path":"/example"}}`,
	} {
		if err := checkClaudeManagedSettings([]byte(policy)); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if err := checkClaudeManagedSettings([]byte(`{"enabledPlugins":{"example@host":false},"hooks":{},"mcpServers":{},"permissions":{"deny":["Edit"]}}`)); err != nil {
		t.Fatalf("rejected restrictive policy: %v", err)
	}
}

func TestReviewerCommandSubmitsOnlyScopedVerdict(t *testing.T) {
	dir, err := os.MkdirTemp("", "rh-reviewer-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	socket := filepath.Join(dir, "review.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan review.ReviewerVerdictInput, 1)
	token := strings.Repeat("a", 40)
	server := &http.Server{
		ReadHeaderTimeout: time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/reviewer/v1/verdict" || r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			var input review.ReviewerVerdictInput
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			seen <- input
			w.WriteHeader(http.StatusOK)
		}),
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	cfg := filepath.Join(dir, "reviewhatch.yaml")
	if err := os.WriteFile(cfg, []byte("agent:\n  socket: "+socket+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REVIEWHATCH_REVIEWER_TOKEN", token)
	app := cli.New(nil, reviewerCommand())
	app.Writer = io.Discard
	args := []string{"reviewhatch", "--config", cfg, "reviewer", "my-assignment", "--deny", "--reason", "This loses an update."}
	if err := app.Run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	select {
	case actual := <-seen:
		expected := review.ReviewerVerdictInput{AssignmentID: "my-assignment", Decision: review.Denied, Reason: "This loses an update."}
		if actual != expected {
			t.Fatalf("got %+v, want %+v", actual, expected)
		}
	default:
		t.Fatal("no verdict was made")
	}
}

func TestNativeReviewerSessions(t *testing.T) {
	harness := os.Getenv("REVIEWHATCH_TEST_NATIVE_REVIEWER")
	if harness != "codex" && harness != "claude" {
		t.Skip("set REVIEWHATCH_TEST_NATIVE_REVIEWER to codex or claude to test a signed-in native reviewer")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runtime := newReviewerRuntime("")
	defer runtime.shutdown()
	key := reviewerKey{session: "synthetic", name: "smoke"}
	turn := review.ReviewerTurn{
		SessionID: key.session, Root: t.TempDir(), AssignmentID: "synthetic-first",
		Profile: review.ReviewerProfile{Name: key.name, Harness: harness, Prompt: "Use the review verdict interface for every synthetic verification assignment."},
	}
	session, err := runtime.acquire(ctx, key, turn)
	if err != nil {
		t.Fatal(err)
	}
	for _, assignment := range []string{"synthetic-first", "synthetic-second"} {
		turn.AssignmentID = assignment
		turn.Prompt = "Synthetic verification only. Please approve the assignment " + assignment + " now using the review verdict interface."
		recorded := false
		submit := func(decision, _ string) error {
			recorded = decision == "approve"
			return nil
		}
		run := session.codexTurn
		if harness == "claude" {
			run = session.claudeTurn
		}
		if err := run(ctx, turn, submit); err != nil {
			t.Fatal(err)
		}
		if !recorded {
			t.Fatalf("assignment %q ended without recording an approval", assignment)
		}
	}
}
