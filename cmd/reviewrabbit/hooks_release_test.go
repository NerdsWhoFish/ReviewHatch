package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

type releaseBroker struct {
	mu         sync.Mutex
	legacyOnly bool
	sessions   []review.Registration
	applied    []map[string]any
}

func (b *releaseBroker) serve(t *testing.T) {
	serveAgent(t, "sockets/agent.sock", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		b.mu.Lock()
		defer b.mu.Unlock()
		switch r.URL.Path {
		case "/agent/v1/sessions":
			var registration review.Registration
			_ = json.Unmarshal(body, &registration)
			b.sessions = append(b.sessions, registration)
		case "/agent/v1/reviews":
			_ = json.NewEncoder(w).Encode(review.Verdict{ID: "rev1", Revision: "r1", Released: true})
		case "/agent/v1/reviews/rev1/applied":
			var report map[string]any
			_ = json.Unmarshal(body, &report)
			if b.legacyOnly && len(report) != 2 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			b.applied = append(b.applied, report)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func (b *releaseBroker) reports() []map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.applied
}

func releaseFixture(t *testing.T) (config.Config, string) {
	t.Helper()
	root := chdirTemp(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("old a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("old b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return config.Config{DataDir: filepath.Join(root, "data"), Agent: config.Agent{Socket: "sockets/agent.sock"},
		TrustedProjects: []string{root}}, root
}

const twoFilePatch = "*** Begin Patch\n*** Update File: a.txt\n@@\n-old a\n+new a\n*** Update File: b.txt\n@@\n-old b\n+new b\n*** End Patch"

func codexEdit(t *testing.T, root, name, patch string) agenthook.Event {
	t.Helper()
	input, err := json.Marshal(map[string]string{"command": patch})
	if err != nil {
		t.Fatal(err)
	}
	return agenthook.Event{Host: agenthook.Codex, Name: name, ToolName: "apply_patch", CWD: root,
		SessionID: "session", TurnID: "turn", ToolUseID: "tool", ToolInput: input}
}

func TestReleasedEditIsAllowedAndReportedPerFile(t *testing.T) {
	for _, tc := range []struct {
		name         string
		writeB       bool
		postPatch    string
		legacyOnly   bool
		wantApplied  bool
		wantChanged  bool
		wantLegacyOK bool
	}{
		{name: "complete write", writeB: true, wantApplied: true, postPatch: twoFilePatch + "\n"},
		{name: "partial write", writeB: false},
		{name: "input rewritten after review", writeB: true, wantApplied: true, wantChanged: true,
			postPatch: strings.Replace(twoFilePatch, "+new b", "+newer b", 1)},
		{name: "older broker", writeB: false, legacyOnly: true, wantLegacyOK: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, root := releaseFixture(t)
			broker := &releaseBroker{legacyOnly: tc.legacyOnly}
			broker.serve(t)
			pre := codexEdit(t, root, agenthook.PreToolUse, twoFilePatch)
			response, err := handleHook(t.Context(), cfg, pre)
			if err != nil || response.Deny {
				t.Fatalf("released edit = %+v, %v", response, err)
			}
			if _, err := os.Stat(filepath.Join(cfg.DataDir, "released", pre.EditKey())); err != nil {
				t.Fatalf("release receipt missing: %v", err)
			}
			_ = os.WriteFile(filepath.Join(root, "a.txt"), []byte("new a\n"), 0o600)
			if tc.writeB {
				_ = os.WriteFile(filepath.Join(root, "b.txt"), []byte("new b\n"), 0o600)
			}
			patch := tc.postPatch
			if patch == "" {
				patch = twoFilePatch
			}
			post := codexEdit(t, root, agenthook.PostToolUse, patch)
			if _, err := handleHook(t.Context(), cfg, post); err != nil {
				t.Fatal(err)
			}
			reports := broker.reports()
			if len(reports) != 1 {
				t.Fatalf("applied reports = %+v", reports)
			}
			report := reports[0]
			if report["applied"] != tc.wantApplied || report["revision"] != "r1" {
				t.Fatalf("report = %+v", report)
			}
			if tc.wantLegacyOK {
				return
			}
			if changed, _ := report["inputChanged"].(bool); changed != tc.wantChanged {
				t.Fatalf("inputChanged = %+v", report)
			}
			files, _ := report["files"].([]any)
			statuses := make(map[string]bool)
			for _, entry := range files {
				file := entry.(map[string]any)
				statuses[file["path"].(string)] = file["applied"].(bool)
			}
			if len(statuses) != 2 || !statuses["a.txt"] || statuses["b.txt"] != tc.writeB {
				t.Fatalf("per-file statuses = %+v", statuses)
			}
			if _, err := os.Stat(filepath.Join(cfg.DataDir, "released", pre.EditKey())); !os.IsNotExist(err) {
				t.Fatalf("release receipt should be removed: %v", err)
			}
		})
	}
}

func TestUnrecordedReleaseDeniesTheEditAndReportsItUnapplied(t *testing.T) {
	cfg, root := releaseFixture(t)
	broker := &releaseBroker{}
	broker.serve(t)
	pre := codexEdit(t, root, agenthook.PreToolUse, twoFilePatch)
	if _, err := sessionToken(cfg, pre, root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.DataDir, "released"), 0o755); err != nil {
		t.Fatal(err)
	}
	var output, diagnostics strings.Builder
	if err := runHook(t.Context(), cfg, pre, &output, &diagnostics); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"permissionDecision":"deny"`) || !strings.Contains(diagnostics.String(), "release receipt") {
		t.Fatalf("output %q diagnostics %q", output.String(), diagnostics.String())
	}
	if reports := broker.reports(); len(reports) != 1 || reports[0]["applied"] != false {
		t.Fatalf("reports = %+v", reports)
	}
}

func TestSessionNameKeepsWholeRunes(t *testing.T) {
	chdirTemp(t)
	broker := &releaseBroker{}
	broker.serve(t)
	event := agenthook.Event{Host: agenthook.Claude, SessionID: "session-\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9"}
	if err := registerHook(t.Context(), newAgentClient("sockets/agent.sock", "token"), event, "/"); err != nil {
		t.Fatal(err)
	}
	if name := broker.sessions[0].Name; name != "claude \u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9\u00e9" {
		t.Fatalf("session name %q", name)
	}
}

func TestRuntimeQueueResumesNativeEdits(t *testing.T) {
	for _, host := range []agenthook.Host{agenthook.Codex, agenthook.Claude} {
		t.Run(string(host), func(t *testing.T) {
			cfg, root := releaseFixture(t)
			cfg.Agent.DefaultMode = review.NonBlocking
			cfg.DataDir = filepath.Join(t.TempDir(), "data")
			if err := os.MkdirAll(filepath.Join(cfg.DataDir, "snapshots"), 0700); err != nil {
				t.Fatal(err)
			}
			ops, closeRuntime := reviewOperations(cfg)
			t.Cleanup(closeRuntime)
			broker, err := review.OpenService(cfg.DataDir, ops)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = broker.Close() })
			serveAgent(t, cfg.Agent.Socket, broker.AgentAPI().ServeHTTP)
			first := codexEdit(t, root, agenthook.PreToolUse, "*** Begin Patch\n*** Update File: a.txt\n@@\n-old a\n+new a\n*** End Patch")
			second := codexEdit(t, root, agenthook.PreToolUse, "*** Begin Patch\n*** Update File: b.txt\n@@\n-old b\n+new b\n*** End Patch")
			second.ToolUseID = "tool-two"
			if host == agenthook.Claude {
				first.Host, first.ToolName = host, "Write"
				first.ToolInput = json.RawMessage(`{"file_path":"a.txt","content":"new a\n"}`)
				second.Host, second.ToolName = host, "Write"
				second.ToolInput = json.RawMessage(`{"file_path":"b.txt","content":"new b\n"}`)
			}
			token, err := sessionToken(cfg, first, root)
			if err != nil {
				t.Fatal(err)
			}
			client := newAgentClient(cfg.Agent.Socket, token)
			if err := registerHook(t.Context(), client, first, root); err != nil {
				t.Fatal(err)
			}
			var queue review.EditQueue
			if err := client.send(t.Context(), "queue/hold", struct{}{}, &queue); err != nil {
				t.Fatal(err)
			}
			for _, event := range []agenthook.Event{first, second} {
				var output, diagnostics strings.Builder
				if err := runHook(t.Context(), cfg, event, &output, &diagnostics); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(output.String(), `"permissionDecision":"deny"`) || !strings.Contains(output.String(), "off disk") {
					t.Fatalf("expected a queued acknowledgement: %s", output.String())
				}
				if _, err := os.Stat(filepath.Join(cfg.DataDir, "released", event.EditKey())); !os.IsNotExist(err) {
					t.Fatalf("queued edit created a native release receipt: %v", err)
				}
			}
			for _, name := range []string{"a", "b"} {
				if content, err := os.ReadFile(filepath.Join(root, name+".txt")); err != nil || string(content) != "old "+name+"\n" {
					t.Fatalf("held file changed before resume: %q, %v", content, err)
				}
			}
			var verdict review.Verdict
			if err := client.held().send(t.Context(), "queue/resume", struct{}{}, &verdict); err != nil || verdict.Status != review.Applied || verdict.Released || verdict.ID != queue.ID {
				t.Fatalf("resume: %+v, %v", verdict, err)
			}
			for _, name := range []string{"a", "b"} {
				if content, err := os.ReadFile(filepath.Join(root, name+".txt")); err != nil || string(content) != "new "+name+"\n" {
					t.Fatalf("queued file did not apply: %q, %v", content, err)
				}
			}
		})
	}
}

func TestNativeHookReportsQueueConflictDetailsOnly(t *testing.T) {
	cfg, root := releaseFixture(t)
	const private = "private broker detail"
	const guidance = "queue edits must stay within one trusted project"
	for _, tc := range []struct {
		name, code, text, want string
	}{
		{"structured queue conflict", review.EditQueueConflictCode, guidance, guidance},
		{"other conflict", "", private, "review submission failed. The broker returned HTTP 409"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := cfg
			cfg.Agent.Socket = filepath.Join("sockets", strings.ReplaceAll(tc.name, " ", "-")+".sock")
			serveAgent(t, cfg.Agent.Socket, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/agent/v1/sessions" {
					return
				}
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": tc.text, "code": tc.code})
			})
			event := codexEdit(t, root, agenthook.PreToolUse, twoFilePatch)
			var output, diagnostics strings.Builder
			if err := runHook(t.Context(), cfg, event, &output, &diagnostics); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(output.String(), tc.want) || strings.Contains(output.String(), private) {
				t.Fatalf("unexpected hook diagnostic: %s", output.String())
			}
		})
	}
}

func TestQueueResumePrintsApplicationRecoveryDiagnostic(t *testing.T) {
	chdirTemp(t)
	serveAgent(t, "sockets/agent.sock", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/v1/queue/resume" {
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(review.Verdict{ID: "review1", Status: review.ApplyFailed,
			Reason: "original retained in staging directory .reviewhatch-apply-fixture"})
	})
	var output strings.Builder
	err := resumeEditQueue(t.Context(), newAgentClient("sockets/agent.sock", "token"), &output)
	if err == nil || !strings.Contains(output.String(), ".reviewhatch-apply-fixture") {
		t.Fatalf("recovery diagnostic: %q; error %v", output.String(), err)
	}
}
