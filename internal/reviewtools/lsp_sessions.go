package reviewtools

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	languageServerLimit = 2
	languageServerIdle  = 2 * time.Minute
	languageServerWait  = 30 * time.Second
	// A request past its deadline is cancelled through LSP first. Only a
	// server that has not answered by the end of this grace period is
	// discarded, so a slow first load is not thrown away and restarted.
	languageServerGrace = 5 * time.Second
)

var ErrNavigationBusy = errors.New("language servers are busy with other reviews")

// Navigator owns the isolated language servers for one broker configuration.
type Navigator struct {
	profiles  []LSPProfile
	configErr error

	mu       sync.Mutex
	sessions map[languageWorkspace]*languageSession
	changed  chan struct{}
	idle     time.Duration
	wait     time.Duration
	grace    time.Duration
	closed   bool
	active   sync.WaitGroup
	stopping sync.WaitGroup
}

type languageWorkspace struct {
	tree, root, profile, project, cache string
}

type languageSession struct {
	ctx    context.Context
	cancel context.CancelFunc

	client          *lspClient
	stop            func()
	available       map[string]bool
	document        string
	documentVersion int

	busy      bool
	idleTimer *time.Timer
	idleSince time.Time
}

func NewNavigator(profiles []LSPProfile) *Navigator {
	return &Navigator{
		profiles: profiles, configErr: ValidateProfiles(nil, profiles),
		sessions: make(map[languageWorkspace]*languageSession),
		changed:  make(chan struct{}), idle: languageServerIdle, wait: languageServerWait, grace: languageServerGrace,
	}
}

// Close stops idle sessions, cancels busy ones, and waits for every server
// process to exit.
func (n *Navigator) Close() {
	n.mu.Lock()
	if !n.closed {
		n.closed = true
		for workspace, session := range n.sessions {
			session.cancel()
			if !session.busy {
				n.detach(workspace, session)
			}
		}
		n.signal()
	}
	n.mu.Unlock()
	n.active.Wait()
	n.stopping.Wait()
}

func (n *Navigator) dispatch(
	parent context.Context, workspace languageWorkspace, profile LSPProfile, action string,
	request func(context.Context, *languageSession) (NavigationResult, error),
) (NavigationResult, error) {
	span := trace.SpanFromContext(parent)
	tracer := span.TracerProvider().Tracer(telemetryScope)
	waitCtx, waitSpan := tracer.Start(parent, "review.navigation.wait")
	waitCtx, cancelWait := context.WithTimeout(waitCtx, n.wait)
	waitStart := time.Now()
	session, err := n.acquire(waitCtx, workspace)
	cancelWait()
	span.SetAttributes(attribute.Int64("reviewhatch.navigation.wait_ms", time.Since(waitStart).Milliseconds()))
	if err != nil && parent.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		err = ErrNavigationBusy
	}
	endPhase(waitSpan, err)
	if err != nil {
		return NavigationResult{}, err
	}
	span.SetAttributes(attribute.Bool("reviewhatch.navigation.warm", session.client != nil))

	// The deadline starts once this request owns the session, so waiting
	// behind other reviews does not shorten a cold start.
	ctx, cancel := boundedContext(parent, profile.TimeoutSeconds)
	defer cancel()
	type reply struct {
		result NavigationResult
		err    error
	}
	finished := make(chan reply, 1)
	// An abandoned or expired request is cancelled through LSP and stops
	// waiting immediately. Its bounded exchange can finish so a healthy server
	// keeps its workspace state.
	go func() {
		defer n.release(workspace, session)
		discard := time.AfterFunc(toolTimeout(profile.TimeoutSeconds)+n.grace, session.cancel)
		err := session.start(ctx, workspace, profile)
		var result NavigationResult
		if err == nil {
			requestCtx, requestSpan := tracer.Start(ctx, "review.lsp.request",
				trace.WithAttributes(attribute.String("reviewhatch.navigation.action", action)))
			result, err = request(requestCtx, session)
			endPhase(requestSpan, err)
		}
		if !discard.Stop() {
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
				n.detach(workspace, session)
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
		n.detach(workspace, session)
	} else {
		session.idleSince = time.Now()
		var timer *time.Timer
		timer = time.AfterFunc(n.idle, func() {
			n.mu.Lock()
			defer n.mu.Unlock()
			if session.idleTimer == timer {
				n.detach(workspace, session)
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
		n.detach(oldest, idle)
	}
}

// detach removes a session and stops its process without holding n.mu:
// teardown waits for the process and removes its scratch files, and one slow
// teardown must not block every other review's navigation.
func (n *Navigator) detach(workspace languageWorkspace, session *languageSession) {
	if session.idleTimer != nil {
		session.idleTimer.Stop()
		session.idleTimer = nil
	}
	session.cancel()
	if n.sessions[workspace] == session {
		delete(n.sessions, workspace)
	}
	if stop := session.stop; stop != nil {
		session.stop = nil
		n.stopping.Add(1)
		go func() {
			defer n.stopping.Done()
			stop()
		}()
	}
}

func (n *Navigator) signal() {
	close(n.changed)
	n.changed = make(chan struct{})
}

func (s *languageSession) start(ctx context.Context, workspace languageWorkspace, profile LSPProfile) (err error) {
	if s.client != nil {
		return nil
	}
	defer func() {
		if err != nil {
			s.cancel()
		}
	}()
	tracer := trace.SpanFromContext(ctx).TracerProvider().Tracer(telemetryScope)
	_, span := tracer.Start(ctx, "review.lsp.start")
	s.client, s.stop, err = openLanguageServer(trace.ContextWithSpan(s.ctx, span), s.cancel, workspace.tree, workspace.root, workspace.cache, profile)
	endPhase(span, err)
	if err != nil {
		return err
	}
	_, span = tracer.Start(ctx, "review.lsp.initialize")
	s.available, err = s.client.initialize()
	endPhase(span, err)
	return err
}

const telemetryScope = "github.com/NerdsWhoFish/ReviewRabbit/internal/reviewtools"

func endPhase(span trace.Span, err error) {
	if err != nil {
		span.SetStatus(codes.Error, "phase failed")
	}
	span.End()
}
