package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestCodexTitle(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, "c.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	type response struct {
		id, root string
		title    json.RawMessage
	}
	replies := make(chan response, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.CloseNow() }()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		type request struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				ThreadID     string `json:"threadId"`
				IncludeTurns *bool  `json:"includeTurns"`
			} `json:"params"`
		}
		for _, method := range []string{"initialize", "initialized", "thread/read"} {
			var input request
			if err := wsjson.Read(ctx, conn, &input); err != nil || input.Method != method {
				t.Errorf("expected %s: %+v, %v", method, input, err)
				return
			}
			if method == "initialized" {
				continue
			}
			var result any = struct{}{}
			if method == "thread/read" {
				if input.Params.ThreadID != "thread-one" || input.Params.IncludeTurns == nil || *input.Params.IncludeTurns {
					t.Errorf("expected a metadata-only lookup of thread-one: %+v", input)
				}
				var next response
				select {
				case <-ctx.Done():
					return
				case next = <-replies:
				}
				result = map[string]any{"thread": codexThread{ID: next.id, CWD: next.root, Name: next.title}}
			}
			if err := wsjson.Write(ctx, conn, map[string]any{"id": input.ID, "result": result}); err != nil {
				t.Error(err)
				return
			}
		}
	})}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		if err := <-stopped; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	session := review.Session{Agent: "codex", NativeID: "thread-one", Root: root}
	for _, tc := range []struct {
		name       string
		reply      response
		want       string
		mismatched bool
	}{
		{"named", response{"thread-one", root, json.RawMessage(`"Host title"`)}, "Host title", false},
		{"changed", response{"thread-one", root, json.RawMessage(`"New title"`)}, "New title", false},
		{"unnamed", response{"thread-one", root, json.RawMessage("null")}, "", false},
		{"wrong thread", response{"thread-two", root, json.RawMessage(`"Private"`)}, "", true},
		{"wrong workspace", response{"thread-one", filepath.Dir(root), json.RawMessage(`"Private"`)}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies <- tc.reply
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			name, err := codexTitle(ctx, socket, session)
			if name != tc.want || (tc.mismatched && !errors.Is(err, errCodexThreadMismatch)) || (!tc.mismatched && err != nil) {
				t.Fatalf("title %q, error %v", name, err)
			}
		})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := codexTitle(ctx, socket, session); err == nil || ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("expected a timed-out title lookup, got %v", err)
	}
}

func TestClaudeHookSessionTitles(t *testing.T) {
	for _, tc := range []struct {
		event, field, title string
		present             bool
	}{
		{"SessionStart", `,"session_title":"  Native name  "`, "Native name", true},
		{"UserPromptSubmit", `,"session_title":"New native name"`, "New native name", true},
		{"UserPromptSubmit", `,"session_title":""`, "", true},
		{"SessionStart", "", "", false},
		{"SessionStart", `,"session_title":{"unexpected":true}`, "", false},
		{"UserPromptSubmit", `,"session_title":"invalid\nname"`, "", false},
		{"Stop", `,"session_title":"Ignored"`, "", false},
	} {
		text := `{"session_id":"claude-one","cwd":"/project","hook_event_name":"` + tc.event + `"` + tc.field + "}"
		event, err := agenthook.Decode(agenthook.Claude, strings.NewReader(text))
		if err != nil {
			t.Fatal(err)
		}
		got := claudeTitle(event)
		if (got != nil) != tc.present || (got != nil && *got != tc.title) {
			t.Errorf("%s %s: title %v", tc.event, tc.field, got)
		}
	}
}
