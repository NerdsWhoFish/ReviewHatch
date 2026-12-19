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

	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type codexRPC struct {
	ctx     context.Context
	conn    *websocket.Conn
	next    int
	observe func(questionRPCMessage)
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
			questionRPCMessage
			Result json.RawMessage `json:"result"`
			Error  *codexRPCError  `json:"error"`
		}
		if err := wsjson.Read(c.ctx, c.conn, &response); err != nil {
			return err
		}
		if response.Method != "" && c.observe != nil {
			c.observe(response.questionRPCMessage)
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
	client, err := connectCodex(deadline, socket)
	if err != nil {
		return "pending"
	}
	defer func() { _ = client.conn.CloseNow() }()
	return queueCodexFeedback(client, session, feedback)
}

func connectCodex(ctx context.Context, socket string) (*codexRPC, error) {
	if socket == "" {
		base := os.Getenv("CODEX_HOME")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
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
	conn, _, err := websocket.Dial(ctx, "ws://localhost/", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(2 << 20)
	rpc := &codexRPC{ctx: ctx, conn: conn}
	hello := map[string]any{
		"clientInfo":   map[string]string{"name": "reviewhatch", "version": appVersion()},
		"capabilities": map[string]bool{"experimentalApi": true},
	}
	if err := rpc.call("initialize", hello, nil); err != nil {
		_ = conn.CloseNow()
		return nil, err
	}
	if err := rpc.notify("initialized"); err != nil {
		_ = conn.CloseNow()
		return nil, err
	}
	return rpc, nil
}

var errCodexThreadMismatch = errors.New("codex app server returned a different thread or workspace")

type codexThread struct {
	ID            string          `json:"id"`
	CWD           string          `json:"cwd"`
	Name          json.RawMessage `json:"name"`
	SessionID     string          `json:"sessionId"`
	AgentNickname string          `json:"agentNickname"`
	Source        json.RawMessage `json:"source"`
	Status        struct {
		Type string `json:"type"`
	} `json:"status"`
}

func (c *codexRPC) readThread(session review.Session) (codexThread, error) {
	var lookup struct {
		Thread codexThread `json:"thread"`
	}
	err := c.call("thread/read", map[string]any{"threadId": session.NativeID, "includeTurns": false}, &lookup)
	if err != nil {
		return codexThread{}, err
	}
	root, err := filepath.EvalSymlinks(lookup.Thread.CWD)
	relative, relErr := filepath.Rel(session.Root, root)
	if err != nil || relErr != nil || !filepath.IsLocal(relative) || !filepath.IsAbs(lookup.Thread.CWD) || lookup.Thread.ID != session.NativeID {
		return codexThread{}, errCodexThreadMismatch
	}
	return lookup.Thread, nil
}

func codexTitle(ctx context.Context, socket string, session review.Session) (string, error) {
	client, err := connectCodex(ctx, socket)
	if err != nil {
		return "", err
	}
	defer func() { _ = client.conn.CloseNow() }()
	thread, err := client.readThread(session)
	if err != nil {
		return "", err
	}
	// An absent field can come from an older app server. A null title is unnamed.
	if len(thread.Name) == 0 {
		return "", errors.New("codex app server did not report a thread name")
	}
	var name string
	if err := json.Unmarshal(thread.Name, &name); err != nil {
		return "", err
	}
	return name, nil
}

// resume subscribes to a thread. Codex replays the thread's pending server
// requests before it answers, so observe is the only place to catch them.
func (c *codexRPC) resume(threadID string, observe func(questionRPCMessage)) error {
	c.observe = observe
	defer func() { c.observe = nil }()
	return c.call("thread/resume", map[string]any{"threadId": threadID, "excludeTurns": true}, nil)
}

func queueCodexFeedback(client *codexRPC, session review.Session, feedback review.Feedback) string {
	thread, err := client.readThread(session)
	if errors.Is(err, errCodexThreadMismatch) {
		return "failed"
	}
	if err != nil {
		return "pending"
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
	if thread.Status.Type == "notLoaded" {
		if client.resume(session.NativeID, nil) != nil {
			return "uncertain"
		}
	}
	return "delivered"
}
