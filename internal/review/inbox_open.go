package review

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

const inboxOpenCooldown = 15 * time.Second

func (s *Service) connectBrowser() func() {
	s.mu.Lock()
	s.browserStreams++
	s.lastBrowserOpen = time.Time{}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.browserStreams--
		s.mu.Unlock()
	}
}

func (s *Service) notifyInbox(ctx context.Context) {
	if s.ops.OpenInbox == nil {
		return
	}
	s.mu.Lock()
	if s.browserStreams != 0 || time.Since(s.lastBrowserOpen) < inboxOpenCooldown {
		s.mu.Unlock()
		return
	}
	s.lastBrowserOpen = time.Now()
	s.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		ctx, span := s.ops.Tracer.Start(ctx, "review.inbox.open")
		defer span.End()
		if err := s.ops.OpenInbox(ctx); err != nil {
			span.SetStatus(codes.Error, "")
			span.SetAttributes(attribute.String("reviewhatch.outcome", "failed"))
			s.ops.Logger.WarnContext(ctx, "Could not open the local ReviewHatch Inbox")
			return
		}
		span.SetAttributes(attribute.String("reviewhatch.outcome", "opened"))
	}()
}
