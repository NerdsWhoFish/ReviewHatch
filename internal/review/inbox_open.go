package review

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

const (
	inboxOpenCooldown = 15 * time.Second
	maxBrowserStreams = 32
)

// connectBrowser returns nil when the stream cap is reached, so a LAN peer
// cannot hold an unbounded number of event streams open.
func (s *Service) connectBrowser() func() {
	s.mu.Lock()
	if s.browserStreams >= maxBrowserStreams {
		s.mu.Unlock()
		return nil
	}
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
			s.ops.Logger.WarnContext(ctx, "Could not open the local ReviewRabbit Inbox")
			return
		}
		span.SetAttributes(attribute.String("reviewhatch.outcome", "opened"))
	}()
}
