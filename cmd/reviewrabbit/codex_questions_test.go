package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestAsyncRepliesBeyondEightQuestionsComplete(t *testing.T) {
	question := codexAsyncQuestion{call: review.NativeQuestionCall{ToolUseID: "tool"}, replies: make(map[string]string)}
	replies := []codexAsyncReply{
		{QuestionItemID: asyncQuestionItemID("tool", 9), Answer: "tenth"},
		{QuestionItemID: asyncQuestionItemID("other", 1), Answer: "foreign"},
		{QuestionItemID: `["request_user_input_async","tool",-1]`, Answer: "invalid"},
	}
	raw, err := json.Marshal(replies)
	if err != nil {
		t.Fatal(err)
	}
	question.collectReplies(asyncReplyStart + string(raw) + asyncReplyEnd)
	if len(question.replies) != 1 || question.replies["9"] != "tenth" {
		t.Fatalf("collected %+v", question.replies)
	}
}

func TestWatchCodexSyncQuestion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		replay   bool
		answered bool
		secret   bool
	}{
		{name: "request replayed during resume", replay: true},
		{name: "request arrives after resume"},
		{name: "question answered before the watcher attached", answered: true},
		{name: "secret question stays in Codex", replay: true, secret: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			root, err := os.MkdirTemp("/tmp", "rh-sync-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			if root, err = filepath.EvalSymlinks(root); err != nil {
				t.Fatal(err)
			}
			socket := filepath.Join(root, "codex.sock")
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			session := review.Session{Agent: "codex", NativeID: "thread", Root: root}
			call := review.NativeQuestionCall{TurnID: "turn", ToolUseID: "tool"}
			answered := make(chan map[string]any, 1)
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer func() { _ = conn.CloseNow() }()
				question := func() {
					_ = wsjson.Write(ctx, conn, map[string]any{"id": "ask-1", "method": "item/tool/requestUserInput", "params": map[string]any{
						"threadId": session.NativeID, "turnId": call.TurnID, "itemId": call.ToolUseID,
						"questions": []map[string]any{{"id": "q", "header": "Pick", "question": "Which?", "isSecret": tc.secret}},
					}})
				}
				for {
					var request struct {
						ID     json.RawMessage `json:"id"`
						Method string          `json:"method"`
						Result json.RawMessage `json:"result"`
					}
					if wsjson.Read(ctx, conn, &request) != nil {
						return
					}
					var result any = struct{}{}
					switch request.Method {
					case "initialize":
					case "initialized":
						continue
					case "thread/read":
						result = map[string]any{"thread": map[string]any{"id": session.NativeID, "cwd": root, "status": map[string]string{"type": "active"}}}
					case "thread/resume":
						if tc.replay {
							question()
						}
					case "thread/items/read":
						var data []map[string]any
						if tc.answered {
							data = append(data, map[string]any{"turnId": call.TurnID, "completedAtMs": 1, "item": map[string]any{"id": call.ToolUseID}})
						}
						result = map[string]any{"data": data}
					case "":
						var answer map[string]any
						_ = json.Unmarshal(request.Result, &answer)
						answered <- answer
						_ = wsjson.Write(ctx, conn, map[string]any{"method": "serverRequest/resolved",
							"params": map[string]any{"threadId": session.NativeID, "requestId": "ask-1"}})
						continue
					default:
						t.Errorf("unexpected app server method %q", request.Method)
						return
					}
					if wsjson.Write(ctx, conn, map[string]any{"id": request.ID, "result": result}) != nil {
						return
					}
					if request.Method == "thread/items/read" && !tc.replay && !tc.answered {
						question()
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
			published := false
			result, err := watchCodexSyncQuestion(ctx, socket, session, call, func(prompts []review.QuestionPrompt) <-chan map[string]string {
				published = true
				if len(prompts) != 1 || prompts[0].Question != "Which?" {
					t.Errorf("unexpected prompts %+v", prompts)
				}
				answers := make(chan map[string]string, 1)
				answers <- map[string]string{"q": "This one"}
				return answers
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.answered || tc.secret {
				if published || result.Resolved {
					t.Fatalf("question should stay in Codex: published=%v result=%+v", published, result)
				}
				return
			}
			if !published || !result.Resolved || result.Forwarded["q"] != "This one" {
				t.Fatalf("unexpected resolution %+v", result)
			}
			select {
			case answer := <-answered:
				if answers, ok := answer["answers"].(map[string]any); !ok || answers["q"] == nil {
					t.Fatalf("unexpected native answer %+v", answer)
				}
			default:
				t.Fatal("expected the answer on the original request")
			}
		})
	}
}
