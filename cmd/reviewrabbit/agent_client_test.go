package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/agenthook"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/config"
	"github.com/NerdsWhoFish/ReviewRabbit/internal/server"
)

// serveAgent runs handler on a Unix socket under a short relative path, since
// macOS temporary directories exceed the socket path limit.
func serveAgent(t *testing.T, socket string, handler http.HandlerFunc) {
	t.Helper()
	listener, err := server.ListenUnix(socket)
	if err != nil {
		t.Fatal(err)
	}
	api := &http.Server{Handler: handler}
	done := make(chan error, 1)
	go func() { done <- api.Serve(listener) }()
	t.Cleanup(func() {
		_ = api.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
}

func chdirTemp(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	return root
}

func shortRetryWindow(t *testing.T, window time.Duration) {
	t.Helper()
	previous := agentRetryWindow
	agentRetryWindow = window
	t.Cleanup(func() { agentRetryWindow = previous })
}

func TestAgentClientWaitsOutBrokerRestart(t *testing.T) {
	chdirTemp(t)
	var calls atomic.Int32
	serveAgent(t, "sockets/agent.sock", func(w http.ResponseWriter, _ *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	})
	var result struct{ OK bool }
	started := time.Now()
	if err := newAgentClient("sockets/agent.sock", "token").send(t.Context(), "sessions", struct{}{}, &result); err != nil || !result.OK {
		t.Fatalf("send = %+v, %v", result, err)
	}
	if calls.Load() != 3 || time.Since(started) < time.Second {
		t.Fatalf("expected Retry-After to be honored across 3 calls, got %d in %s", calls.Load(), time.Since(started))
	}
}

func TestAgentClientWaitsForTheSocketToReturn(t *testing.T) {
	chdirTemp(t)
	go func() {
		time.Sleep(400 * time.Millisecond)
		serveAgent(t, "sockets/agent.sock", func(w http.ResponseWriter, _ *http.Request) {})
	}()
	if err := newAgentClient("sockets/agent.sock", "token").send(t.Context(), "sessions", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestAgentClientReportsAnUnreachableBrokerDistinctly(t *testing.T) {
	chdirTemp(t)
	shortRetryWindow(t, 600*time.Millisecond)
	err := newAgentClient("sockets/missing.sock", "token").send(t.Context(), "sessions", struct{}{}, nil)
	if _, ok := errors.AsType[agentUnavailable](err); !ok {
		t.Fatalf("missing socket = %v", err)
	}
	message := brokerFailure("session registration", err).Error()
	if !strings.Contains(message, "restarting or unreachable") || !strings.Contains(message, "Retry the tool call") {
		t.Fatalf("unexpected diagnostic %q", message)
	}
	conflict := brokerFailure("review submission", agentStatus(http.StatusConflict)).Error()
	if strings.Contains(conflict, "restarting") {
		t.Fatalf("a broker rejection must not read as a restart: %q", conflict)
	}
}

func TestAgentClientBoundsEveryCallExceptHeldReviews(t *testing.T) {
	chdirTemp(t)
	var calls atomic.Int32
	serveAgent(t, "sockets/agent.sock", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-time.After(400 * time.Millisecond):
		case <-r.Context().Done():
		}
	})
	client := newAgentClient("sockets/agent.sock", "token")
	if client.timeout != agentCallTimeout || client.held().timeout != 0 {
		t.Fatalf("default timeout %s, held timeout %s", client.timeout, client.held().timeout)
	}
	client.timeout = 100 * time.Millisecond
	err := client.send(t.Context(), "sessions", struct{}{}, nil)
	if !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 1 {
		t.Fatalf("hung broker = %v after %d calls; a delivered request must not be retried", err, calls.Load())
	}
	if err := client.held().send(t.Context(), "reviews", struct{}{}, nil); err != nil {
		t.Fatalf("held review = %v", err)
	}
}

func TestRewakeBacksOffWhenClaimsFailImmediately(t *testing.T) {
	root := chdirTemp(t)
	var claims atomic.Int32
	serveAgent(t, "sockets/agent.sock", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/v1/feedback/claim" {
			claims.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	cfg := config.Config{DataDir: filepath.Join(root, "data"), Agent: config.Agent{Socket: "sockets/agent.sock"},
		TrustedProjects: []string{root}}
	event := agenthook.Event{Host: agenthook.Claude, Name: agenthook.Stop, SessionID: "session", CWD: root}
	ctx, cancel := context.WithTimeout(t.Context(), 2500*time.Millisecond)
	defer cancel()
	var output bytes.Buffer
	if err := waitClaudeFeedback(ctx, cfg, event, &output); err != nil {
		t.Fatal(err)
	}
	if count := claims.Load(); count < 2 || count > 3 {
		t.Fatalf("immediate 404s produced %d claims in 2.5s; want backoff of 1s then 2s", count)
	}
}
