package agenthook

import (
	"bytes"
	"strings"
	"testing"
)

func TestInputDigestIgnoresLayoutButNotContent(t *testing.T) {
	digest := func(input string) string {
		return Event{Host: Claude, Name: PostToolUse, ToolName: "MultiEdit", ToolInput: []byte(input)}.InputDigest()
	}
	original := digest(`{"file_path":"a.go","edits":[{"old_string":"x","new_string":"y"}]}`)
	if original == "" || digest(`{ "edits":[{"new_string":"y","old_string":"x","replace_all":false}], "file_path":"a.go", "extra":1}`) != original {
		t.Fatal("equivalent inputs must share a digest")
	}
	if digest(`{"file_path":"a.go","edits":[{"old_string":"x","new_string":"z"}]}`) == original {
		t.Fatal("a rewritten replacement must change the digest")
	}
}

func TestTurnLintRunsAtStopAndAfterEditBatches(t *testing.T) {
	batch := func(tools ...string) Event {
		event := Event{Host: Claude, Name: PostToolBatch}
		for _, tool := range tools {
			event.ToolCalls = append(event.ToolCalls, struct {
				ToolName string `json:"tool_name"`
			}{tool})
		}
		return event
	}
	for _, tc := range []struct {
		name  string
		event Event
		want  bool
	}{
		{"claude stop", Event{Host: Claude, Name: Stop}, true},
		{"codex stop", Event{Host: Codex, Name: Stop}, true},
		{"batch with an edit", batch("Read", "Edit"), true},
		{"batch without edits", batch("Read", "Bash"), false},
		{"edit pre-tool", Event{Host: Claude, Name: PreToolUse, ToolName: "Edit"}, false},
	} {
		if got := tc.event.ChecksTurnLint(); got != tc.want {
			t.Errorf("%s: ChecksTurnLint() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestNativeIdentity(t *testing.T) {
	input := `{"session_id":"thread-1","turn_id":"turn-2","tool_use_id":"call-3","cwd":"/tmp/project","hook_event_name":"PreToolUse","tool_name":"apply_patch","tool_input":{"command":"a patch"}}`
	pre, err := Decode(Codex, strings.NewReader(input))
	if err != nil || !pre.IsEdit() || pre.EditKey() == "" {
		t.Fatalf("native edit not recognized: %+v, %v", pre, err)
	}
	post, err := Decode(Codex, strings.NewReader(strings.Replace(input, PreToolUse, PostToolUse, 1)))
	if err != nil || post.EditKey() != pre.EditKey() {
		t.Fatalf("post and pre events did not correlate: %+v, %v", post, err)
	}
	post.SessionID = "second-session"
	if post.EditKey() == pre.EditKey() {
		t.Fatal("two sessions used the same edit ID")
	}
	post.ToolName = "Bash"
	if post.IsEdit() || post.EditKey() != "" {
		t.Fatal("a raw shell command was identified as an edit")
	}
	if _, err := Decode(Codex, strings.NewReader(input+` {}`)); err == nil {
		t.Fatal("extra JSON was accepted")
	}
}

func TestNativeResponses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		event    Event
		response Response
		want     string
	}{
		{name: "approval leaves normal host permissions", event: Event{Host: Codex, Name: PreToolUse}, want: `{}`},
		{name: "deny with feedback", event: Event{Host: Claude, Name: PreToolUse}, response: Response{Deny: true, Feedback: "Please revise"}, want: `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"Please revise"}}`},
		{name: "deny without a rendered template", event: Event{Host: Codex, Name: PreToolUse}, response: Response{Deny: true}, want: `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny"}}`},
		{name: "inject into waking prompt", event: Event{Host: Codex, Name: UserPromptSubmit}, response: Response{Feedback: "Review feedback"}, want: `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"Review feedback"}}`},
		{name: "continue to act on feedback", event: Event{Host: Claude, Name: Stop}, response: Response{Feedback: "Review feedback"}, want: `{"decision":"block","reason":"Review feedback"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			if err := Respond(&output, tc.event, tc.response); err != nil || strings.TrimSpace(output.String()) != tc.want {
				t.Fatalf("response %q, %v", output.String(), err)
			}
		})
	}

	if event := (Event{Host: Claude, Name: Stop, StopHookActive: true}); event.CanDeliver() {
		t.Fatal("Stop would continue an already continued turn")
	}
}
