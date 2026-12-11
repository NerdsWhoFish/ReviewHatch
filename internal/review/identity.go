package review

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const maxSessionNameBytes = 160

func (s Session) displayName() string {
	if s.ExplicitName != "" {
		return s.ExplicitName
	}
	if s.NativeTitle != "" {
		return s.NativeTitle
	}
	return s.Name
}

// NormalizeSessionName accepts a single line of display text.
func NormalizeSessionName(name string) (string, error) {
	if !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	}) {
		return "", ErrInvalid
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxSessionNameBytes {
		return "", ErrInvalid
	}
	return name, nil
}

func (s *Service) SetSessionName(ctx context.Context, session Session, update SessionNameUpdate) (Session, error) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.session.name")
	defer span.End()
	var name string
	if (update.Name != nil) == update.Clear {
		span.SetAttributes(attribute.String("reviewhatch.outcome", "invalid"))
		return Session{}, ErrInvalid
	}
	if update.Name != nil {
		var err error
		name, err = NormalizeSessionName(*update.Name)
		if err != nil {
			span.SetAttributes(attribute.String("reviewhatch.outcome", "invalid"))
			return Session{}, err
		}
	}
	current, changed, err := s.updateSessionName(ctx, session, name, false)
	recordChangeOutcome(span, changed, err)
	return current.public(), err
}

func recordChangeOutcome(span trace.Span, changed bool, err error) {
	switch {
	case err != nil:
		span.SetStatus(codes.Error, "")
		span.SetAttributes(attribute.String("reviewhatch.outcome", "failed"))
	case changed:
		span.SetAttributes(attribute.String("reviewhatch.outcome", "changed"))
	default:
		span.SetAttributes(attribute.String("reviewhatch.outcome", "unchanged"))
	}
}

func (s *Service) updateSessionName(ctx context.Context, session Session, name string, native bool) (Session, bool, error) {
	var current Session
	var visibleChange bool
	err := s.write(ctx, func(tx *bolt.Tx) error {
		var err error
		current, err = get[Session](tx, sessions, session.ID)
		if err != nil {
			return err
		}
		if session.Credential == "" || current.Credential != session.Credential {
			return ErrForbidden
		}
		if !native {
			group, err := s.threadSessions(tx, current)
			if err != nil {
				return err
			}
			for _, peer := range group {
				before := peer.displayName()
				peer.ExplicitName = name
				visibleChange = visibleChange || before != peer.displayName()
				if peer.ID == current.ID {
					current = peer
				}
				if err := put(tx, sessions, peer.ID, peer); err != nil {
					return err
				}
			}
			return nil
		}
		if current.NativeTitle == name {
			return nil
		}
		before := current.displayName()
		current.NativeTitle = name
		visibleChange = before != current.displayName()
		return put(tx, sessions, current.ID, current)
	})
	changed := err == nil && visibleChange
	if changed {
		s.changed()
	}
	return current, changed, err
}

func (s *Service) scheduleTitleRefresh(session Session) {
	if s.titleQueue == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.titlePending[session.ID] {
		return
	}
	select {
	case s.titleQueue <- session:
		s.titlePending[session.ID] = true
	default:
	}
}

func (s *Service) RefreshNativeTitles(ctx context.Context) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case session := <-s.titleQueue:
			s.mu.Lock()
			delete(s.titlePending, session.ID)
			s.mu.Unlock()
			s.refreshNativeTitle(ctx, session)
		}
	}
}

func (s *Service) refreshNativeTitle(ctx context.Context, session Session) {
	if session.Agent != "codex" || !s.sessionAuthorized(session) {
		return
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.session.lookup_title")
	defer span.End()
	lookup, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	title, err := s.ops.LookupCodexTitle(lookup, session)
	if err != nil {
		outcome := "unavailable"
		if lookup.Err() == context.DeadlineExceeded {
			outcome = "timeout"
		}
		span.SetAttributes(attribute.String("reviewhatch.outcome", outcome))
		return
	}
	if title != "" {
		title, err = NormalizeSessionName(title)
		if err != nil {
			span.SetAttributes(attribute.String("reviewhatch.outcome", "invalid"))
			return
		}
	}
	_, changed, err := s.updateSessionName(ctx, session, title, true)
	recordChangeOutcome(span, changed, err)
}
