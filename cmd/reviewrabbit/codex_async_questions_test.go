package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestWatchCodexAsyncQuestion(t *testing.T) {
	for _, tc := range []struct {
		name   string
		saved  bool
		idle   bool
		native bool
		secret bool
	}{
		{name: "live question steers the originating turn"},
		{name: "saved question can be answered after the turn", saved: true, idle: true},
		{name: "native reply resolves an open question", native: true},
		{name: "secret question stays in Codex", secret: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			root, err := os.MkdirTemp("/tmp", "rh-async-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			root, err = filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			socket := filepath.Join(root, "codex.sock")
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			session := review.Session{Agent: "codex", NativeID: "source-thread", Root: root}
			call := review.NativeQuestionCall{TurnID: "source-turn", ToolUseID: "source-tool", Async: true}
			item := map[string]any{
				"type": "agentMessage", "id": call.ToolUseID, "delivery": "async",
				"questions": []map[string]any{
					{"title": "Pick a workspace", "options": []string{"A", "B"}, "isSecret": tc.secret},
					{"title": "Why?"},
				},
			}
			replies := asyncReplyStart + "\n" +
				`[{"questionItemId":"[\"request_user_input_async\",\"source-tool\",0]","question":"Pick a workspace","answer":"A"},{"questionItemId":"[\"request_user_input_async\",\"source-tool\",1]","question":"Why?","answer":"Because."}]` +
				"\n" + asyncReplyEnd
			published := make(chan struct{})
			sent := make(chan string, 1)
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer func() { _ = conn.CloseNow() }()
				notifyItem := func(thread, turn string, item any) {
					_ = wsjson.Write(ctx, conn, map[string]any{"method": "item/completed", "params": map[string]any{
						"threadId": thread, "turnId": turn, "item": item,
					}})
				}
				for {
					var request struct {
						ID     int    `json:"id"`
						Method string `json:"method"`
						Params struct {
							ThreadID     string   `json:"threadId"`
							TurnID       string   `json:"turnId"`
							ExpectedTurn string   `json:"expectedTurnId"`
							ItemIDs      []string `json:"itemIds"`
							ClientID     string   `json:"clientUserMessageId"`
							Input        []struct {
								Text string `json:"text"`
							} `json:"input"`
						} `json:"params"`
					}
					if wsjson.Read(ctx, conn, &request) != nil {
						return
					}
					var result any = struct{}{}
					if request.Method != "initialize" && request.Method != "initialized" && request.Params.ThreadID != session.NativeID {
						t.Error("app server request used the wrong thread")
						return
					}
					switch request.Method {
					case "initialize":
					case "initialized":
						continue
					case "thread/read":
						status := "active"
						if tc.idle {
							status = "idle"
						}
						result = map[string]any{"thread": map[string]any{
							"id": session.NativeID, "cwd": root, "status": map[string]string{"type": status},
						}}
					case "thread/resume":
						if !tc.saved {
							notifyItem("other-thread", call.TurnID, item)
							notifyItem(session.NativeID, "other-turn", item)
							notifyItem(session.NativeID, call.TurnID, item)
						}
					case "thread/items/read":
						if !tc.saved || request.Params.TurnID != call.TurnID ||
							len(request.Params.ItemIDs) != 1 || request.Params.ItemIDs[0] != call.ToolUseID {
							t.Error("expected a read of the exact persisted question")
							return
						}
						result = map[string]any{"data": []map[string]any{
							{"turnId": call.TurnID, "completedAtMs": int64(1), "item": item},
						}}
					case "turn/steer", "thread/queue/add":
						if tc.native || tc.secret || tc.idle != (request.Method == "thread/queue/add") ||
							(!tc.idle && request.Params.ExpectedTurn != call.TurnID) || request.Params.ClientID == "" ||
							len(request.Params.Input) != 1 {
							t.Error("unexpected async reply delivery")
							return
						}
						if request.Method == "thread/queue/add" {
							result = map[string]any{"queuedSubmission": map[string]string{
								"id": "queued", "clientUserMessageId": request.Params.ClientID,
							}}
						}
						sent <- request.Params.Input[0].Text
					default:
						t.Errorf("unexpected app server method %q", request.Method)
						return
					}
					if wsjson.Write(ctx, conn, map[string]any{"id": request.ID, "result": result}) != nil {
						return
					}
					if tc.native && request.Method == "thread/resume" {
						select {
						case <-ctx.Done():
							return
						case <-published:
						}
						notifyItem(session.NativeID, "later-turn", map[string]any{
							"type": "userMessage", "id": "reply-item",
							"content": []map[string]string{{"type": "text", "text": replies}},
						})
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
			result, err := watchCodexAsyncQuestion(ctx, socket, session, call, func(prompts []review.QuestionPrompt) <-chan map[string]string {
				if tc.secret {
					t.Error("secret question reached the Inbox")
					return nil
				}
				if len(prompts) != 2 || prompts[0].Question != "Pick a workspace" || len(prompts[0].Options) != 2 ||
					!prompts[0].IsOther || prompts[1].Question != "Why?" {
					t.Errorf("unexpected prompts: %+v", prompts)
					return nil
				}
				answers := make(chan map[string]string, 1)
				if !tc.native {
					answers <- map[string]string{prompts[0].ID: "C", prompts[1].ID: "A custom answer."}
				}
				close(published)
				return answers
			})
			if err != nil || result.Resolved == tc.secret {
				t.Fatalf("unexpected question resolution: %+v %v", result, err)
			}
			if tc.native || tc.secret {
				if len(result.Forwarded) != 0 {
					t.Fatal("reported an answer as forwarded by the Inbox")
				}
				return
			}
			select {
			case input := <-sent:
				raw := strings.TrimSuffix(strings.TrimPrefix(input, asyncReplyStart+"\n"), "\n"+asyncReplyEnd)
				var decoded []codexAsyncReply
				if err := json.Unmarshal([]byte(raw), &decoded); err != nil || len(decoded) != 2 ||
					decoded[0].QuestionItemID != asyncQuestionItemID(call.ToolUseID, 0) || decoded[0].Answer != "C" ||
					result.Forwarded["1"] != "A custom answer." {
					t.Errorf("unexpected reply or receipt: %+v %+v %v", decoded, result, err)
				}
			default:
				t.Fatal("expected a native Codex answer")
			}
		})
	}
}
