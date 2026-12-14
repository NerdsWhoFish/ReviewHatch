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

const (
	maxSessionNameBytes        = 160
	MaxSessionDescriptionBytes = 240
)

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
	return normalizeSessionText(name, maxSessionNameBytes)
}

func NormalizeSessionDescription(description string) (string, error) {
	return normalizeSessionText(description, MaxSessionDescriptionBytes)
}

func normalizeSessionText(value string, maxBytes int) (string, error) {
	if !utf8.ValidString(value) || strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	}) {
		return "", ErrInvalid
	}
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxBytes {
		return "", ErrInvalid
	}
	return value, nil
}

func normalizeSessionUpdate(value *string, clear bool, maxBytes int) (string, error) {
	if (value != nil) == clear {
		return "", ErrInvalid
	}
	if clear {
		return "", nil
	}
	return normalizeSessionText(*value, maxBytes)
}

func (s *Service) SetSessionName(ctx context.Context, session Session, update SessionNameUpdate) (Session, error) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.session.name")
	defer span.End()
	name, err := normalizeSessionUpdate(update.Name, update.Clear, maxSessionNameBytes)
	if err != nil {
		span.SetAttributes(attribute.String("reviewhatch.outcome", "invalid"))
		return Session{}, err
	}
	current, changed, err := s.updateSessionName(ctx, session, name, false)
	recordChangeOutcome(span, changed, err)
	return current.public(), err
}

func (s *Service) SetSessionDescription(ctx context.Context, session Session, update SessionDescriptionUpdate) (Session, error) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.session.description")
	defer span.End()
	description, err := normalizeSessionUpdate(update.Description, update.Clear, MaxSessionDescriptionBytes)
	if err != nil {
		span.SetAttributes(attribute.String("reviewhatch.outcome", "invalid"))
		return Session{}, err
	}
	var current Session
	changed := false
	err = s.write(ctx, func(tx *bolt.Tx) error {
		var err error
		current, err = authorizedSessionRecord(tx, session)
		if err != nil {
			return err
		}
		group, err := s.threadSessions(tx, current)
		if err != nil {
			return err
		}
		for _, peer := range group {
			if peer.Description == description {
				continue
			}
			peer.Description = description
			if err := put(tx, sessions, peer.ID, peer); err != nil {
				return err
			}
			changed = true
		}
		return nil
	})
	recordChangeOutcome(span, changed, err)
	if err != nil {
		return Session{}, err
	}
	if changed {
		s.changed()
	}
	current.Description = description
	return current.public(), nil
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
		current, err = authorizedSessionRecord(tx, session)
		if err != nil {
			return err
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

func authorizedSessionRecord(tx *bolt.Tx, session Session) (Session, error) {
	current, err := get[Session](tx, sessions, session.ID)
	if err != nil {
		return Session{}, err
	}
	if session.Credential == "" || current.Credential != session.Credential {
		return Session{}, ErrForbidden
	}
	return current, nil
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
