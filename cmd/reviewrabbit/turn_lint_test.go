package main

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
)

func TestStopHookFailuresNeverHoldTheTurn(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	shortRetryWindow(t, 200*time.Millisecond)
	for _, tc := range []struct {
		name    string
		trusted []string
	}{
		{"untrusted directory", nil},
		{"unreachable broker", []string{root}},
	} {
		for _, host := range []agenthook.Host{agenthook.Claude, agenthook.Codex} {
			t.Run(tc.name+"/"+string(host), func(t *testing.T) {
				event := agenthook.Event{Host: host, Name: agenthook.Stop, CWD: root, SessionID: "session-" + tc.name}
				cfg := config.Config{DataDir: filepath.Join(root, "data"), Agent: config.Agent{Socket: "missing/agent.sock"},
					TrustedProjects: tc.trusted}
				var output, diagnostics bytes.Buffer
				if err := runHook(t.Context(), cfg, event, &output, &diagnostics); err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(output.Bytes(), []byte(`"block"`)) {
					t.Fatalf("a hook failure held the turn open: %s", output.String())
				}
			})
		}
	}
}
