package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/review"
)

const maxReviewerEventBytes = 2 << 20

type reviewerKey struct {
	session string
	name    string
}

type reviewerRuntime struct {
	socket   string
	mu       sync.Mutex
	closed   bool
	sessions map[reviewerKey]*reviewerProcess
}

func newReviewerRuntime(socket string) *reviewerRuntime {
	return &reviewerRuntime{socket: socket, sessions: make(map[reviewerKey]*reviewerProcess)}
}

type reviewerProcess struct {
	ctx      context.Context
	cancel   context.CancelFunc
	input    io.WriteCloser
	output   chan []byte
	nextID   int
	threadID string
	root     string
	harness  string
	evidence string
	ready    chan struct{}
	startErr error
}

func (r *reviewerRuntime) run(ctx context.Context, turn review.ReviewerTurn) error {
	in := review.ReviewerVerdictInput{AssignmentID: turn.AssignmentID}
	submit := func(decision, reason string) error {
		in.Decision, in.Reason = decision, reason
		return submitReviewerVerdict(ctx, r.socket, turn.Token, in)
	}
	key := reviewerKey{turn.SessionID, turn.Profile.Name}
	session, err := r.acquire(ctx, key, turn)
	if err != nil {
		return err
	}
	if turn.Profile.Harness == "codex" {
		err = session.codexTurn(ctx, turn, submit)
	} else {
		err = session.claudeTurn(ctx, turn, submit)
	}
	if err != nil {
		r.remove(key, session)
	}
	return err
}

func (r *reviewerRuntime) acquire(ctx context.Context, key reviewerKey, turn review.ReviewerTurn) (*reviewerProcess, error) {
	r.mu.Lock()
	if r.closed || ctx.Err() != nil {
		r.mu.Unlock()
		return nil, context.Canceled
	}
	session := r.sessions[key]
	if session != nil && (session.ctx.Err() != nil || session.root != turn.Root || session.harness != turn.Profile.Harness) {
		session.cancel()
		session = nil
	}
	start := session == nil
	if start {
		lifetime, cancel := context.WithCancel(context.Background())
		session = &reviewerProcess{
			ctx: lifetime, cancel: cancel, output: make(chan []byte),
			root: turn.Root, harness: turn.Profile.Harness, ready: make(chan struct{}),
		}
		r.sessions[key] = session
	}
	r.mu.Unlock()

	if start {
		switch session.harness {
		case "codex":
			session.startErr = session.startCodex(ctx, turn)
		case "claude":
			session.startErr = session.startClaude(ctx, turn)
		default:
			session.startErr = errors.New("unsupported reviewer harness")
		}
		close(session.ready)
	}
	select {
	case <-session.ready:
		if session.startErr != nil {
			r.remove(key, session)
			return nil, session.startErr
		}
		if session.ctx.Err() != nil {
			return nil, context.Canceled
		}
		return session, nil
	case <-ctx.Done():
		r.remove(key, session)
		return nil, ctx.Err()
	}
}

func (r *reviewerRuntime) remove(key reviewerKey, session *reviewerProcess) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions[key] == session {
		delete(r.sessions, key)
	}
	session.cancel()
}

func (r *reviewerRuntime) close(sessionID, profile string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, session := range r.sessions {
		if key.session == sessionID && (profile == "" || profile == key.name) {
			delete(r.sessions, key)
			session.cancel()
		}
	}
}

func (r *reviewerRuntime) shutdown() {
	r.mu.Lock()
	r.closed = true
	sessions := make([]*reviewerProcess, 0, len(r.sessions))
	for _, session := range r.sessions {
		sessions = append(sessions, session)
		session.cancel()
	}
	clear(r.sessions)
	r.mu.Unlock()

	for _, session := range sessions {
		<-session.ready
		if session.input != nil {
			for range session.output {
			}
		}
	}
}

func (s *reviewerProcess) start(name, directory string, args []string) error {
	cmd := exec.CommandContext(s.ctx, name, args...)
	cmd.Dir = directory
	cmd.Env = reviewerEnvironment(cmd.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		return errors.New("could not open reviewer input")
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		_ = input.Close()
		return errors.New("could not open reviewer output")
	}
	if err := cmd.Start(); err != nil {
		_ = output.Close()
		_ = input.Close()
		return errors.New("could not start " + name + " reviewer")
	}
	s.input = input
	go s.readProcess(cmd, output)
	return nil
}

func (s *reviewerProcess) readProcess(cmd *exec.Cmd, output io.ReadCloser) {
	defer close(s.output)
	defer func() {
		if s.evidence != "" {
			_ = os.RemoveAll(s.evidence)
		}
	}()
	defer func() { _ = cmd.Wait() }()
	defer s.cancel()
	defer func() { _ = output.Close() }()
	stop := context.AfterFunc(s.ctx, func() { _ = output.Close() })
	defer stop()
	lines := bufio.NewScanner(output)
	lines.Buffer(make([]byte, 32<<10), maxReviewerEventBytes)
	for lines.Scan() {
		select {
		case s.output <- append([]byte(nil), lines.Bytes()...):
		case <-s.ctx.Done():
			return
		}
	}
}

func reviewerEnvironment(environment []string) []string {
	result := make([]string, 0, len(environment))
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "CLAUDECODE", "CODEX_THREAD_ID", "REVIEWRABBIT_AGENT_TOKEN", "REVIEWRABBIT_REVIEWER_TOKEN",
			"REVIEWHATCH_AGENT_TOKEN", "REVIEWHATCH_REVIEWER_TOKEN":
			continue
		}
		result = append(result, entry)
	}
	return result
}

func (s *reviewerProcess) write(ctx context.Context, message any) error {
	done := make(chan error, 1)
	go func() { done <- json.NewEncoder(s.input).Encode(message) }()
	select {
	case err := <-done:
		if err != nil {
			return errors.New("could not write to reviewer process")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return errors.New("reviewer process stopped")
	}
}

func (s *reviewerProcess) read(ctx context.Context, message any) error {
	select {
	case line, ok := <-s.output:
		if !ok {
			return errors.New("reviewer process stopped")
		}
		if err := json.Unmarshal(line, message); err != nil {
			return errors.New("reviewer process sent an invalid event")
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return errors.New("reviewer process stopped")
	}
}
