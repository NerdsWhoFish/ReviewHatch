package review

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"time"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
)

const maxTurnLintPaths = 256

type turnLintPath struct {
	Scope    string `json:"scope"`
	Path     string `json:"path"`
	ReviewID string `json:"reviewId"`
}

type turnLintQueue struct {
	Paths    map[string]turnLintPath `json:"paths"`
	InFlight map[string]time.Time    `json:"inFlight"`
}

type turnLintWorkspace struct {
	session Session
	queue   turnLintQueue
}

type TurnLintResult struct {
	Findings []Finding `json:"findings,omitempty"`
	Blocked  bool      `json:"blocked,omitempty"`
	Reason   string    `json:"reason,omitempty"`
}

func (s *Service) mayDeferLint(session Session) bool {
	return (session.Agent == "claude" || session.Agent == "codex") && s.sessionAuthorized(session) &&
		s.ops.CheckTurn != nil && s.ops.CaptureDeferredEdit != nil
}

func loadTurnLint(tx *bolt.Tx, session string) (turnLintQueue, error) {
	queue, err := get[turnLintQueue](tx, pendingTurnLint, session)
	if errors.Is(err, errMissing) {
		return turnLintQueue{Paths: make(map[string]turnLintPath), InFlight: make(map[string]time.Time)}, nil
	}
	return queue, err
}

func queueTurnLint(tx *bolt.Tx, item storedReview) error {
	return updateTurnLint(tx, item, false)
}

func updateTurnLint(tx *bolt.Tx, item storedReview, settled bool) error {
	queue, err := loadTurnLint(tx, item.SessionID)
	if err != nil {
		return err
	}
	for _, file := range item.Files {
		queue.Paths[item.Scope+"\x00"+file.Path] = turnLintPath{Scope: item.Scope, Path: file.Path, ReviewID: item.ID}
	}
	if settled {
		delete(queue.InFlight, item.ID)
	} else {
		queue.InFlight[item.ID] = item.HandedOffAt
		if len(queue.InFlight) > maxTurnLintPaths || len(queue.Paths) > maxTurnLintPaths {
			return ErrConflict
		}
	}
	return put(tx, pendingTurnLint, item.SessionID, queue)
}

func (s *Service) turnLintWorkspaces(tx *bolt.Tx, session Session) (map[string]turnLintWorkspace, error) {
	peers, err := s.threadSessions(tx, session)
	if err != nil {
		return nil, err
	}
	pending := make(map[string]turnLintWorkspace)
	for _, peer := range peers {
		queue, err := loadTurnLint(tx, peer.ID)
		if err != nil {
			return nil, err
		}
		if len(queue.Paths) > 0 {
			pending[peer.ID] = turnLintWorkspace{session: peer, queue: queue}
		}
	}
	return pending, nil
}

func (s *Service) turnLintRequest(w http.ResponseWriter, r *http.Request, session Session) {
	var input struct {
		Final bool `json:"final"`
	}
	if decode(w, r, &input) {
		result, err := s.checkTurnLint(r.Context(), session, input.Final)
		reply(w, result, err)
	}
}

func (s *Service) checkTurnLint(ctx context.Context, session Session, final bool) (TurnLintResult, error) {
	if !s.mayDeferLint(session) {
		return TurnLintResult{}, ErrForbidden
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	ctx, span := s.ops.Tracer.Start(ctx, "review.lint.turn")
	defer span.End()
	span.SetAttributes(attribute.Bool("reviewhatch.lint.final", final))

	var pending map[string]turnLintWorkspace
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		pending, err = s.turnLintWorkspaces(tx, session)
		return err
	})
	if err != nil || len(pending) == 0 {
		recordChangeOutcome(span, false, err)
		return TurnLintResult{}, err
	}
	now := time.Now()
	for _, workspace := range pending {
		for _, handedOff := range workspace.queue.InFlight {
			if now.Sub(handedOff) < handoffConfirmTimeout {
				span.SetAttributes(attribute.String("reviewhatch.outcome", "waiting_for_apply"))
				return TurnLintResult{Blocked: final, Reason: "Waiting for recently released edits to finish applying."}, nil
			}
		}
	}
	findings, failure := s.lintTurnWorkspaces(ctx, pending)
	if ctx.Err() != nil {
		return TurnLintResult{}, ctx.Err()
	}
	failed := failure != nil || slices.ContainsFunc(findings, func(f Finding) bool { return f.Blocking })
	slices.SortStableFunc(findings, func(a, b Finding) int {
		switch {
		case a.Blocking == b.Blocking:
			return 0
		case a.Blocking:
			return -1
		default:
			return 1
		}
	})
	result := TurnLintResult{Findings: findings[:min(len(findings), 12)], Blocked: final && failed}
	if failure != nil {
		result.Reason = "A required check could not finish. Check the configured tools and workspace."
		var detail interface{ CheckMessage() string }
		if errors.As(failure, &detail) {
			result.Reason = detail.CheckMessage()
		}
	}
	if failed {
		span.SetAttributes(attribute.String("reviewhatch.outcome", "findings"))
		return result, nil
	}
	if !final {
		span.SetAttributes(attribute.String("reviewhatch.outcome", "clean"))
		return result, nil
	}
	err = s.write(ctx, func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := s.turnLintWorkspaces(tx, session)
		if err != nil {
			return err
		}
		if len(current) == 0 {
			return nil
		}
		if !maps.EqualFunc(current, pending, func(a, b turnLintWorkspace) bool {
			return maps.Equal(a.queue.Paths, b.queue.Paths) && maps.EqualFunc(a.queue.InFlight, b.queue.InFlight, time.Time.Equal)
		}) {
			return ErrConflict
		}
		for id := range pending {
			if err := tx.Bucket(pendingTurnLint).Delete([]byte(id)); err != nil {
				return err
			}
		}
		return nil
	})
	recordChangeOutcome(span, err == nil, err)
	return result, err
}

func (s *Service) lintTurnWorkspaces(ctx context.Context, pending map[string]turnLintWorkspace) ([]Finding, error) {
	var findings []Finding
	for _, id := range slices.Sorted(maps.Keys(pending)) {
		workspace := pending[id]
		scopes := make(map[string][]string)
		for _, target := range workspace.queue.Paths {
			scopes[target.Scope] = append(scopes[target.Scope], target.Path)
		}
		for _, paths := range scopes {
			slices.Sort(paths)
		}
		result, err := s.ops.CheckTurn(ctx, workspace.session, scopes)
		findings = append(findings, result...)
		if err != nil {
			return findings, err
		}
	}
	return findings, nil
}
