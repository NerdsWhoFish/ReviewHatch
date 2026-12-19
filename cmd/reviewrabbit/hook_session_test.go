package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
)

func TestClaudeHookReadsGeneratedTitleFromTranscript(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, lines ...string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const (
		first   = `{"type":"ai-title","aiTitle":"Fix login","sessionId":"claude-one"}`
		latest  = `{"type":"ai-title","aiTitle":"Fix login redirect","sessionId":"claude-one"}`
		foreign = `{"type":"ai-title","aiTitle":"Other session","sessionId":"claude-two"}`
		renamed = `{"type":"custom-title","customTitle":"My rename","sessionId":"claude-one"}`
		turn    = `{"type":"user","message":{"content":"mentions \"ai-title\" in passing"},"sessionId":"claude-one"}`
	)
	generated := write("generated.jsonl", first, turn, latest, foreign)
	custom := write("custom.jsonl", renamed, latest)
	cleared := write("cleared.jsonl", latest, `{"type":"custom-title","customTitle":"","sessionId":"claude-one"}`)
	untitled := write("untitled.jsonl", turn, foreign)
	// The window keeps only the newest title once older lines fall out of it.
	padded := write("padded.jsonl", renamed, strings.Repeat("x", transcriptTitleWindow), first)

	for _, tc := range []struct {
		name, event, extra, transcript, want string
		present                              bool
	}{
		{"latest generated title", "UserPromptSubmit", "", generated, "Fix login redirect", true},
		{"stop reads it too", "Stop", "", generated, "Fix login redirect", true},
		{"start reads it too", "SessionStart", "", generated, "Fix login redirect", true},
		{"rename beats a later generated title", "Stop", "", custom, "My rename", true},
		{"cleared rename falls back", "Stop", "", cleared, "Fix login redirect", true},
		{"hook field wins", "UserPromptSubmit", `,"session_title":"From hook"`, generated, "From hook", true},
		{"only the tail is read", "Stop", "", padded, "Fix login", true},
		{"no title for this session", "Stop", "", untitled, "", false},
		{"missing transcript", "Stop", "", filepath.Join(dir, "missing.jsonl"), "", false},
		{"relative transcript", "Stop", "", "generated.jsonl", "", false},
		{"directory", "Stop", "", dir, "", false},
		{"edit events ignore it", "PreToolUse", "", generated, "", false},
	} {
		path, _ := json.Marshal(tc.transcript)
		text := `{"session_id":"claude-one","cwd":"/project","hook_event_name":"` + tc.event + `","transcript_path":` + string(path) + tc.extra + "}"
		event, err := agenthook.Decode(agenthook.Claude, strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}
		got := claudeTitle(event)
		if (got != nil) != tc.present || (got != nil && *got != tc.want) {
			t.Errorf("%s: title %v, want %q", tc.name, got, tc.want)
		}
	}

	path, _ := json.Marshal(generated)
	event, err := agenthook.Decode(agenthook.Codex, strings.NewReader(`{"session_id":"claude-one","cwd":"/project","hook_event_name":"Stop","transcript_path":`+string(path)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := claudeTitle(event); got != nil {
		t.Errorf("Codex event read a Claude title: %q", *got)
	}
}
