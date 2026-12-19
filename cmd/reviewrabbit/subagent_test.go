package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
)

func TestNativeEditSubagentLabel(t *testing.T) {
	root := t.TempDir()
	socket := filepath.Join(root, "unavailable.sock")
	for _, host := range []agenthook.Host{agenthook.Codex, agenthook.Claude} {
		t.Run(string(host), func(t *testing.T) {
			label := func(fields string) string {
				t.Helper()
				input := `{"session_id":"main","hook_event_name":"PreToolUse","cwd":"/project"` + fields + "}"
				event, err := agenthook.Decode(host, strings.NewReader(input))
				if err != nil {
					t.Fatal(err)
				}
				return subagentLabel(t.Context(), socket, root, event)
			}
			original := label(`,"agent_id":"child-a","agent_type":"implementer"`)
			other := label(`,"agent_id":"child-b","agent_type":"implementer"`)
			if !strings.HasPrefix(original, "implementer · ") || original == other || strings.Contains(original, "child-a") {
				t.Fatalf("attribution did not identify the child safely: %q and %q", original, other)
			}
			if again := label(`,"agent_id":"child-a","agent_type":"implementer"`); again != original {
				t.Fatalf("attribution changed for the same child: %q", again)
			}
			for _, input := range []string{
				"",
				`,"agent_id":null,"agent_type":"implementer"`,
				`,"agent_id":"main","agent_type":"implementer"`,
				`,"agent_id":["unexpected"],"agent_type":"implementer"`,
			} {
				if label := label(input); label != "" {
					t.Errorf("unexpected attribution %q for %s", label, input)
				}
			}
		})
	}
}

func TestCodexNicknameBelongsToTheEditingSession(t *testing.T) {
	for _, tc := range []struct {
		session string
		source  string
		name    string
		want    string
	}{
		{"main", `{"subAgent":{"thread_spawn":{}}}`, "Katherine", "Katherine"},
		{"main", `{"subAgent":{"thread_spawn":{}}}`, "Bad\nname", ""},
		{"unrelated", `{"subAgent":{"thread_spawn":{}}}`, "Katherine", ""},
		{"main", `"cli"`, "Katherine", ""},
		{"main", `{"subAgent":"review"}`, "Katherine", ""},
	} {
		record := codexThread{SessionID: tc.session, Source: json.RawMessage(tc.source), AgentNickname: tc.name}
		if got := record.subagentNickname("main"); got != tc.want {
			t.Errorf("nickname for %q from %s: got %q, want %q", tc.session, tc.source, got, tc.want)
		}
	}
}
