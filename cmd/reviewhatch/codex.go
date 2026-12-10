package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/NerdsWhoFish/ReviewHatch/internal/review"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type codexRPC struct {
	ctx  context.Context
	conn *websocket.Conn
	next int
}

type codexRPCError struct {
	Code int `json:"code"`
}

func (*codexRPCError) Error() string {
	return "codex app server rejected the request"
}

func (c *codexRPC) notify(method string) error {
	return wsjson.Write(c.ctx, c.conn, map[string]string{"method": method})
}

func (c *codexRPC) call(method string, params any, result any) error {
	c.next++
	if err := wsjson.Write(c.ctx, c.conn, struct {
		ID     int    `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params"`
	}{c.next, method, params}); err != nil {
		return err
	}
	for {
		var response struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *codexRPCError  `json:"error"`
		}
		if err := wsjson.Read(c.ctx, c.conn, &response); err != nil {
			return err
		}
		var id int
		if response.Method != "" || json.Unmarshal(response.ID, &id) != nil || id != c.next {
			continue
		}
		if response.Error != nil {
			return response.Error
		}
		if len(response.Result) == 0 {
			return errors.New("codex app server response has no result")
		}
		if result != nil {
			return json.Unmarshal(response.Result, result)
		}
		return nil
	}
}

func wakeAgent(ctx context.Context, socket string, session review.Session, feedback review.Feedback) string {
	if session.Agent != "codex" {
		return "failed"
	}
	deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if socket == "" {
		base := os.Getenv("CODEX_HOME")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "failed"
			}
			base = filepath.Join(home, ".codex")
		}
		socket = filepath.Join(base, "app-server-control", "app-server-control.sock")
	}
	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, "unix", socket)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	conn, _, err := websocket.Dial(deadline, "ws://localhost/", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return "pending"
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(2 << 20)
	return queueCodexFeedback(&codexRPC{ctx: deadline, conn: conn}, session, feedback)
}

func queueCodexFeedback(client *codexRPC, session review.Session, feedback review.Feedback) string {
	hello := map[string]any{
		"clientInfo":   map[string]string{"name": "reviewhatch", "version": appVersion()},
		"capabilities": map[string]bool{"experimentalApi": true},
	}
	if client.call("initialize", hello, nil) != nil || client.notify("initialized") != nil {
		return "pending"
	}
	var lookup struct {
		Thread struct {
			ID     string `json:"id"`
			CWD    string `json:"cwd"`
			Status struct {
				Type string `json:"type"`
			} `json:"status"`
		} `json:"thread"`
	}
	err := client.call("thread/read", map[string]any{"threadId": session.NativeID, "includeTurns": false}, &lookup)
	if err != nil {
		return "pending"
	}
	root, err := filepath.EvalSymlinks(lookup.Thread.CWD)
	relative, relErr := filepath.Rel(session.Root, root)
	if err != nil || relErr != nil || !filepath.IsLocal(relative) || lookup.Thread.ID != session.NativeID {
		return "failed"
	}
	request := map[string]any{
		"threadId": session.NativeID, "clientUserMessageId": feedback.ID,
		"input": []map[string]any{{"type": "text", "text": feedback.Text, "text_elements": []any{}}},
	}
	var queued struct {
		Submission struct {
			ID              string `json:"id"`
			ClientMessageID string `json:"clientUserMessageId"`
		} `json:"queuedSubmission"`
	}
	if err := client.call("thread/queue/add", request, &queued); err != nil {
		var rejected *codexRPCError
		if errors.As(err, &rejected) {
			return "pending"
		}
		return "uncertain"
	}
	if queued.Submission.ID == "" || queued.Submission.ClientMessageID != feedback.ID {
		return "uncertain"
	}
	if lookup.Thread.Status.Type == "notLoaded" {
		if client.call("thread/resume", map[string]any{"threadId": session.NativeID, "excludeTurns": true}, nil) != nil {
			return "uncertain"
		}
	}
	return "delivered"
}
