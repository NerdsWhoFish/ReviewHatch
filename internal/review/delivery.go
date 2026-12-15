package review

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/codes"
)

const (
	deliveryPending      = "pending"
	deliveryWaking       = "waking"
	deliveryNotified     = "notified"
	deliveryClaimed      = "claimed"
	deliveryAcknowledged = "delivered"
	deliveryUncertain    = "uncertain"
	deliveryFailed       = "failed"
	deliveryExpired      = "expired"
	approvalNoticeTTL    = 5 * time.Minute
)

func queueFeedback(tx *bolt.Tx, item *Review, event string, comments []Comment) error {
	delivery := Delivery{ID: rand.Text(), SessionID: item.SessionID, ReviewID: item.ID,
		Event: event, State: deliveryPending, Comments: comments, CreatedAt: time.Now().UTC()}
	item.DeliveryStatus = deliveryPending
	return put(tx, deliveries, delivery.ID, delivery)
}

func (s *Service) ClaimFeedback(ctx context.Context, session Session, id string) (Feedback, error) {
	if s.ops.Render == nil {
		return Feedback{}, ErrNotFound
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.feedback.claim")
	defer span.End()
	var selected Delivery
	var rendered string
	s.mu.Lock()
	err := s.write(ctx, func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := time.Now()
		if id != "" {
			var err error
			selected, err = get[Delivery](tx, deliveries, id)
			if err != nil {
				return err
			}
			if selected.SessionID != session.ID {
				return ErrForbidden
			}
			if !claimable(selected) || selected.expiredApprovalNotice(now) {
				return ErrConflict
			}
		} else {
			if err := each(tx, deliveries, func(item Delivery) error {
				if item.SessionID == session.ID && s.waiters[item.ReviewID] == nil && claimable(item) && !item.expiredApprovalNotice(now) && !item.ReservedUntil.After(now) &&
					(selected.ID == "" || item.CreatedAt.Before(selected.CreatedAt)) {
					review, err := get[storedReview](tx, reviews, item.ReviewID)
					if err != nil {
						return err
					}
					if s.prReviewAllowed(review.Review) {
						selected = item
					}
				}
				return nil
			}); err != nil {
				return err
			}
			if selected.ID == "" {
				return ErrNotFound
			}
		}
		item, err := get[storedReview](tx, reviews, selected.ReviewID)
		if err != nil {
			return err
		}
		if !s.prReviewAllowed(item.Review) {
			return ErrForbidden
		}
		rendered, err = s.ops.Render(session, item.Review, selected)
		if err != nil {
			return err
		}
		selected.State, selected.ClaimedAt = deliveryClaimed, time.Now().UTC()
		selected.ReservedUntil = time.Time{}
		return saveDelivery(tx, selected)
	})
	s.mu.Unlock()
	if err == nil {
		s.changed()
		return Feedback{ID: selected.ID, Text: rendered}, nil
	}
	span.SetStatus(codes.Error, "")
	return Feedback{}, err
}

func (s *Service) WaitFeedback(ctx context.Context, session Session, wait time.Duration) (Feedback, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		changed := s.Changed()
		item, err := s.ClaimFeedback(ctx, session, "")
		if !errors.Is(err, ErrNotFound) {
			return item, err
		}
		select {
		case <-ctx.Done():
			return Feedback{}, ErrNotFound
		case <-changed:
		}
	}
}

func claimable(d Delivery) bool {
	return d.State == deliveryPending || d.State == deliveryNotified
}

func (d Delivery) approvalNotice() bool {
	return d.Event == "approve_with_notes" && len(d.Comments) == 0
}

func (d Delivery) expiredApprovalNotice(now time.Time) bool {
	return d.approvalNotice() && !now.Before(d.CreatedAt.Add(approvalNoticeTTL))
}

func (s *Service) AckFeedback(session Session, id, state string) error {
	if state != deliveryAcknowledged && state != deliveryUncertain && state != deliveryFailed {
		return ErrInvalid
	}
	err := s.db.Update(func(tx *bolt.Tx) error {
		item, err := get[Delivery](tx, deliveries, id)
		if err != nil {
			return err
		}
		if item.SessionID != session.ID {
			return ErrForbidden
		}
		if item.State == state {
			return nil
		}
		if item.State != deliveryClaimed && item.State != deliveryUncertain {
			return ErrConflict
		}
		item.State = state
		return saveDelivery(tx, item)
	})
	if err == nil {
		s.changed()
	}
	return err
}

func saveDelivery(tx *bolt.Tx, delivery Delivery) error {
	if err := put(tx, deliveries, delivery.ID, delivery); err != nil {
		return err
	}
	review, err := get[storedReview](tx, reviews, delivery.ReviewID)
	if err != nil {
		return err
	}
	review.DeliveryStatus = delivery.State
	if delivery.State == deliveryExpired {
		return put(tx, reviews, review.ID, review)
	}
	return saveReview(tx, review)
}

type WakeFunc func(context.Context, Session, Feedback) string

func (s *Service) Deliver(ctx context.Context, wake WakeFunc) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.deliverNext(ctx, wake)
		}
	}
}

func (s *Service) deliverNext(ctx context.Context, wake WakeFunc) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.feedback.wake")
	defer span.End()
	session, delivery, body, err := s.reserveWake(ctx)
	if err != nil {
		s.ops.Logger.WarnContext(ctx, "Could not reserve review feedback")
		return
	}
	if delivery.ID == "" {
		return
	}
	state := wake(ctx, session, Feedback{ID: delivery.ID, Text: body})
	switch state {
	case deliveryAcknowledged, deliveryNotified, deliveryFailed, deliveryUncertain, deliveryPending:
	default:
		state = deliveryUncertain
	}
	if state == deliveryFailed || state == deliveryUncertain {
		span.SetStatus(codes.Error, "")
	}
	if err := s.write(ctx, func(tx *bolt.Tx) error {
		current, err := get[Delivery](tx, deliveries, delivery.ID)
		if err != nil {
			return err
		}
		if current.State != deliveryWaking {
			return nil
		}
		current.State = state
		if state == deliveryPending && current.Attempt >= 6 {
			current.State = deliveryFailed
		}
		return saveDelivery(tx, current)
	}); err != nil {
		s.ops.Logger.WarnContext(ctx, "Could not record feedback wake result")
	}
	s.changed()
}

func (s *Service) reserveWake(ctx context.Context) (Session, Delivery, string, error) {
	var session Session
	var chosen Delivery
	var body string
	var expired []Delivery
	if s.ops.Render == nil {
		return session, chosen, body, nil
	}
	s.mu.Lock()
	err := s.write(ctx, func(tx *bolt.Tx) error {
		now := time.Now()
		var chosenReview storedReview
		if err := each(tx, deliveries, func(item Delivery) error {
			if claimable(item) && item.expiredApprovalNotice(now) {
				expired = append(expired, item)
				return nil
			}
			// Codex can hold queued input behind a long-running turn.
			if item.approvalNotice() {
				return nil
			}
			if item.State != deliveryPending || item.ReservedUntil.After(now) || s.waiters[item.ReviewID] != nil || (chosen.ID != "" && !item.CreatedAt.Before(chosen.CreatedAt)) {
				return nil
			}
			if now.Before(item.ClaimedAt.Add(time.Duration(item.Attempt*item.Attempt) * time.Second)) {
				return nil
			}
			agent, err := get[Session](tx, sessions, item.SessionID)
			if err != nil {
				return err
			}
			if !s.sessionAuthorized(agent) {
				return nil
			}
			for _, capability := range agent.Capabilities {
				if capability == "wake" {
					review, err := get[storedReview](tx, reviews, item.ReviewID)
					if err != nil {
						return err
					}
					if s.prReviewAllowed(review.Review) {
						session, chosen, chosenReview = agent, item, review
					}
					break
				}
			}
			return nil
		}); err != nil {
			return err
		}
		for _, item := range expired {
			item.State = deliveryExpired
			if err := saveDelivery(tx, item); err != nil {
				return err
			}
		}
		if chosen.ID == "" {
			return nil
		}
		event := chosen
		event.Event = "wake"
		var err error
		event.Rendered, err = s.ops.Render(session, chosenReview.Review, chosen)
		if err == nil {
			body, err = s.ops.Render(session, chosenReview.Review, event)
		}
		if err != nil {
			chosen.ClaimedAt = now.UTC().Add(5 * time.Second)
			chosen.Attempt = max(chosen.Attempt, 1)
			if err := put(tx, deliveries, chosen.ID, chosen); err != nil {
				return err
			}
			chosen = Delivery{}
			return nil
		}
		chosen.State, chosen.ClaimedAt = deliveryWaking, now.UTC()
		chosen.Attempt++
		return saveDelivery(tx, chosen)
	})
	s.mu.Unlock()
	if err == nil && len(expired) > 0 {
		s.ops.Logger.InfoContext(ctx, "Expired detached approval notices", "count", len(expired))
		s.changed()
	}
	return session, chosen, body, err
}
