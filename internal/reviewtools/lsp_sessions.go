package reviewtools

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	languageServerLimit = 2
	languageServerIdle  = 2 * time.Minute
)

// Navigator owns the isolated language servers for one broker configuration.
type Navigator struct {
	profiles  []LSPProfile
	configErr error

	mu       sync.Mutex
	sessions map[languageWorkspace]*languageSession
	changed  chan struct{}
	idle     time.Duration
	closed   bool
	active   sync.WaitGroup
}

type languageWorkspace struct {
	tree, root, profile, project string
}

type languageSession struct {
	ctx    context.Context
	cancel context.CancelFunc

	client    *lspClient
	stop      func()
	available map[string]bool
	document  string

	busy      bool
	idleTimer *time.Timer
	idleSince time.Time
}

func NewNavigator(profiles []LSPProfile) *Navigator {
	return &Navigator{
		profiles: profiles, configErr: ValidateProfiles(nil, profiles),
		sessions: make(map[languageWorkspace]*languageSession),
		changed:  make(chan struct{}), idle: languageServerIdle,
	}
}

func (n *Navigator) Close() {
	n.mu.Lock()
	if !n.closed {
		n.closed = true
		for workspace, session := range n.sessions {
			session.cancel()
			if !session.busy {
				n.remove(workspace, session)
			}
		}
		n.signal()
	}
	n.mu.Unlock()
	n.active.Wait()
}

func (n *Navigator) run(
	ctx context.Context, workspace languageWorkspace, profile LSPProfile,
	request func(*languageSession) (NavigationResult, error),
) (NavigationResult, error) {
	session, err := n.acquire(ctx, workspace)
	if err != nil {
		return NavigationResult{}, err
	}
	if err := ctx.Err(); err != nil {
		n.release(workspace, session)
		return NavigationResult{}, err
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("reviewhatch.navigation.warm", session.client != nil))

	type reply struct {
		result NavigationResult
		err    error
	}
	finished := make(chan reply, 1)
	// An abandoned browser request stops waiting immediately. Its bounded
	// exchange can finish so a healthy server keeps its workspace state.
	deadline, _ := ctx.Deadline()
	go func() {
		defer n.release(workspace, session)
		timer := time.AfterFunc(time.Until(deadline), session.cancel)
		err := session.start(workspace, profile)
		var result NavigationResult
		if err == nil {
			result, err = request(session)
		}
		if !timer.Stop() {
			session.cancel()
			err = context.DeadlineExceeded
		}
		finished <- reply{result: result, err: err}
	}()
	select {
	case <-ctx.Done():
		return NavigationResult{}, ctx.Err()
	case response := <-finished:
		return response.result, response.err
	}
}

func (n *Navigator) acquire(ctx context.Context, workspace languageWorkspace) (*languageSession, error) {
	for {
		n.mu.Lock()
		if n.closed || ctx.Err() != nil {
			n.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, context.Canceled
		}
		session := n.sessions[workspace]
		if session == nil || !session.busy {
			if session != nil && session.ctx.Err() != nil {
				n.remove(workspace, session)
				session = nil
			}
			if session == nil && len(n.sessions) == languageServerLimit {
				n.evictIdle()
			}
			if session == nil && len(n.sessions) < languageServerLimit {
				lifetime, cancel := context.WithCancel(context.Background())
				session = &languageSession{ctx: lifetime, cancel: cancel}
				n.sessions[workspace] = session
			}
			if session != nil {
				session.busy = true
				if session.idleTimer != nil {
					session.idleTimer.Stop()
					session.idleTimer = nil
				}
				n.active.Add(1)
				n.mu.Unlock()
				return session, nil
			}
		}
		changed := n.changed
		n.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

func (n *Navigator) release(workspace languageWorkspace, session *languageSession) {
	n.mu.Lock()
	defer n.mu.Unlock()
	defer n.active.Done()
	session.busy = false
	if session.ctx.Err() != nil {
		n.remove(workspace, session)
	} else {
		session.idleSince = time.Now()
		var timer *time.Timer
		timer = time.AfterFunc(n.idle, func() {
			n.mu.Lock()
			defer n.mu.Unlock()
			if session.idleTimer == timer {
				n.remove(workspace, session)
				n.signal()
			}
		})
		session.idleTimer = timer
	}
	n.signal()
}

// The following helpers require n.mu.
func (n *Navigator) evictIdle() {
	var oldest languageWorkspace
	var idle *languageSession
	for workspace, session := range n.sessions {
		if !session.busy && (idle == nil || session.idleSince.Before(idle.idleSince)) {
			oldest, idle = workspace, session
		}
	}
	if idle != nil {
		n.remove(oldest, idle)
	}
}

func (n *Navigator) remove(workspace languageWorkspace, session *languageSession) {
	if session.idleTimer != nil {
		session.idleTimer.Stop()
		session.idleTimer = nil
	}
	session.cancel()
	if session.stop != nil {
		session.stop()
	}
	delete(n.sessions, workspace)
}

func (n *Navigator) signal() {
	close(n.changed)
	n.changed = make(chan struct{})
}

func (s *languageSession) start(workspace languageWorkspace, profile LSPProfile) (err error) {
	if s.client != nil {
		return nil
	}
	defer func() {
		if err != nil {
			s.cancel()
		}
	}()
	s.client, s.stop, err = openLanguageServer(s.ctx, s.cancel, workspace.tree, workspace.root, profile)
	if err != nil {
		return err
	}
	s.available, err = s.client.initialize()
	return err
}
