package review

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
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
	claimRetries         = 3
)

var (
	errRender        = errors.New("render review feedback")
	errDeliveryMoved = errors.New("delivery changed while rendering")
)

func queueFeedback(tx *bolt.Tx, item *Review, event string, comments []Comment) error {
	delivery := Delivery{ID: rand.Text(), SessionID: item.SessionID, ReviewID: item.ID,
		Event: event, State: deliveryPending, Comments: comments, CreatedAt: time.Now().UTC()}
	item.DeliveryStatus = deliveryPending
	return storeDelivery(tx, delivery)
}

// storeDelivery is the only way to write a delivery record; it keeps the
// open-delivery index in step with the record's state.
func storeDelivery(tx *bolt.Tx, delivery Delivery) error {
	if err := put(tx, deliveries, delivery.ID, delivery); err != nil {
		return err
	}
	return indexDelivery(tx, delivery)
}

// openDelivery reports whether a delivery can still change without an agent
// naming it by ID. Only these records are scanned by the delivery loop.
func openDelivery(d Delivery) bool {
	switch d.State {
	case deliveryPending, deliveryNotified, deliveryWaking, deliveryClaimed:
		return true
	}
	return false
}

// eachOpenDelivery visits indexed open deliveries. It rechecks each record's
// state so a stale index entry can only cost a lookup, never a wrong result.
func eachOpenDelivery(tx *bolt.Tx, visit func(Delivery) error) error {
	var ids []string
	if err := tx.Bucket(openDeliveries).ForEach(func(key, _ []byte) error {
		ids = append(ids, string(key))
		return nil
	}); err != nil {
		return err
	}
	for _, id := range ids {
		item, err := get[Delivery](tx, deliveries, id)
		if errors.Is(err, errMissing) {
			continue
		}
		if err != nil {
			return err
		}
		if openDelivery(item) {
			if err := visit(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// hasWaiter is safe to call inside a storage transaction: s.mu is only ever
// held briefly and never while waiting on storage.
func (s *Service) hasWaiter(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.waiters[id]
	return ok
}

func (s *Service) ClaimFeedback(ctx context.Context, session Session, id string) (Feedback, error) {
	if s.ops.Render == nil {
		return Feedback{}, ErrNotFound
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.feedback.claim")
	defer span.End()
	for range claimRetries {
		feedback, err := s.claimOnce(ctx, session, id)
		if errors.Is(err, errDeliveryMoved) && id == "" {
			continue
		}
		if errors.Is(err, errDeliveryMoved) {
			err = ErrConflict
		}
		if err != nil {
			span.SetStatus(codes.Error, "")
			return Feedback{}, err
		}
		s.changed()
		return feedback, nil
	}
	return Feedback{}, ErrNotFound
}

// claimOnce renders outside any transaction so a slow renderer cannot hold
// the bbolt writer lock. The claim commits only if the delivery is unchanged.
func (s *Service) claimOnce(ctx context.Context, session Session, id string) (Feedback, error) {
	var selected Delivery
	var item storedReview
	now := time.Now()
	err := s.db.View(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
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
			if err := eachOpenDelivery(tx, func(candidate Delivery) error {
				if candidate.SessionID != session.ID || !claimable(candidate) || candidate.expiredApprovalNotice(now) ||
					candidate.ReservedUntil.After(now) || s.hasWaiter(candidate.ReviewID) ||
					(selected.ID != "" && !candidate.CreatedAt.Before(selected.CreatedAt)) {
					return nil
				}
				review, err := get[storedReview](tx, reviews, candidate.ReviewID)
				if err != nil {
					return err
				}
				if s.prReviewAllowed(review.Review) {
					selected = candidate
				}
				return nil
			}); err != nil {
				return err
			}
			if selected.ID == "" {
				return ErrNotFound
			}
		}
		var err error
		item, err = get[storedReview](tx, reviews, selected.ReviewID)
		if err != nil {
			return err
		}
		if !s.prReviewAllowed(item.Review) {
			return ErrForbidden
		}
		return nil
	})
	if err != nil {
		return Feedback{}, err
	}
	rendered, err := s.ops.Render(session, item.Review, selected)
	if err != nil {
		return Feedback{}, fmt.Errorf("%w: %w", errRender, err)
	}
	err = s.write(ctx, func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := get[Delivery](tx, deliveries, selected.ID)
		if err != nil {
			return err
		}
		if !sameDeliveryState(current, selected) {
			return errDeliveryMoved
		}
		current.State, current.ClaimedAt = deliveryClaimed, time.Now().UTC()
		current.ReservedUntil = time.Time{}
		return saveDelivery(tx, current)
	})
	if err != nil {
		return Feedback{}, err
	}
	return Feedback{ID: selected.ID, Text: rendered}, nil
}

func sameDeliveryState(current, observed Delivery) bool {
	return current.State == observed.State && current.Attempt == observed.Attempt &&
		current.ClaimedAt.Equal(observed.ClaimedAt) && current.ReservedUntil.Equal(observed.ReservedUntil)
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
	if err := storeDelivery(tx, delivery); err != nil {
		return err
	}
	review, err := get[storedReview](tx, reviews, delivery.ReviewID)
	if err != nil {
		return err
	}
	review.DeliveryStatus = delivery.State
	if delivery.State == deliveryExpired {
		return storeReview(tx, review)
	}
	return saveReview(tx, review)
}

type WakeFunc func(context.Context, Session, Feedback) string

func (s *Service) Deliver(ctx context.Context, wake WakeFunc) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	pruned, swept := time.Now(), time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.deliverNext(ctx, wake)
			if now.Sub(swept) >= handoffSweepInterval {
				swept = now
				s.flagUnconfirmedHandoffs(ctx, now)
				s.sweepEditQueues(ctx, now)
			}
			if now.Sub(pruned) >= pruneInterval {
				pruned = now
				_, _ = s.PruneHistory(ctx, now)
			}
		}
	}
}

const (
	HandoffUnconfirmed    = "unconfirmed"
	handoffConfirmTimeout = 2 * time.Minute
	handoffSweepInterval  = 15 * time.Second
)

func handoffOverdue(item storedReview, now time.Time) bool {
	return item.Status == Released && item.HandedOff && item.Handoff == "" &&
		!now.Before(item.HandedOffAt.Add(handoffConfirmTimeout))
}

// flagUnconfirmedHandoffs marks released edits whose hook never reported
// applying them, because a lost response otherwise reads as Released forever.
func (s *Service) flagUnconfirmedHandoffs(ctx context.Context, now time.Time) {
	var overdue []string
	if err := s.db.View(func(tx *bolt.Tx) error {
		return eachActiveReview(tx, func(item storedReview) error {
			if handoffOverdue(item, now) {
				overdue = append(overdue, item.ID)
			}
			return nil
		})
	}); err != nil || len(overdue) == 0 {
		if err != nil {
			s.warnFailure(ctx, "Could not check unconfirmed handoffs", err)
		}
		return
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.handoff.unconfirmed")
	defer span.End()
	flagged := 0
	err := s.write(ctx, func(tx *bolt.Tx) error {
		for _, id := range overdue {
			item, err := get[storedReview](tx, reviews, id)
			if err != nil {
				return err
			}
			if !handoffOverdue(item, now) {
				continue
			}
			item.Handoff = HandoffUnconfirmed
			if err := storeReview(tx, item); err != nil {
				return err
			}
			flagged++
		}
		return nil
	})
	span.SetAttributes(attribute.Int("reviewhatch.handoff.unconfirmed", flagged))
	if err != nil {
		span.SetStatus(codes.Error, "")
		s.warnFailure(ctx, "Could not flag unconfirmed handoffs", err)
		return
	}
	if flagged > 0 {
		s.changed()
	}
}

func (s *Service) warnFailure(ctx context.Context, message string, err error) {
	kind := failureKind(err)
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("reviewhatch.failure_kind", kind))
	s.ops.Logger.WarnContext(ctx, message, "reviewhatch.failure_kind", kind)
}

func (s *Service) deliverNext(ctx context.Context, wake WakeFunc) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.feedback.wake")
	defer span.End()
	session, delivery, body, err := s.reserveWake(ctx)
	if err != nil {
		span.SetStatus(codes.Error, "")
		s.warnFailure(ctx, "Could not reserve review feedback", err)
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
		s.warnFailure(ctx, "Could not record feedback wake result", err)
	}
	s.changed()
}

type wakeCandidate struct {
	session Session
	review  storedReview
	chosen  Delivery
	expired []Delivery
}

// selectWake reads without a write transaction so an idle Inbox does not
// commit (and fsync) once per tick.
func (s *Service) selectWake(now time.Time) (wakeCandidate, error) {
	var found wakeCandidate
	err := s.db.View(func(tx *bolt.Tx) error {
		return eachOpenDelivery(tx, func(item Delivery) error {
			if claimable(item) && item.expiredApprovalNotice(now) {
				found.expired = append(found.expired, item)
				return nil
			}
			// Codex can hold queued input behind a long-running turn.
			if item.approvalNotice() {
				return nil
			}
			if item.State != deliveryPending || item.ReservedUntil.After(now) || s.hasWaiter(item.ReviewID) ||
				(found.chosen.ID != "" && !item.CreatedAt.Before(found.chosen.CreatedAt)) {
				return nil
			}
			if now.Before(item.ClaimedAt.Add(time.Duration(item.Attempt*item.Attempt) * time.Second)) {
				return nil
			}
			agent, err := get[Session](tx, sessions, item.SessionID)
			if err != nil {
				return err
			}
			if !s.sessionAuthorized(agent) || !slices.Contains(agent.Capabilities, "wake") {
				return nil
			}
			review, err := get[storedReview](tx, reviews, item.ReviewID)
			if err != nil {
				return err
			}
			if s.prReviewAllowed(review.Review) {
				found.session, found.chosen, found.review = agent, item, review
			}
			return nil
		})
	})
	return found, err
}

func (s *Service) expireApprovalNotices(ctx context.Context, observed []Delivery, now time.Time) error {
	expired := 0
	err := s.write(ctx, func(tx *bolt.Tx) error {
		for _, notice := range observed {
			item, err := get[Delivery](tx, deliveries, notice.ID)
			if err != nil {
				return err
			}
			if !claimable(item) || !item.expiredApprovalNotice(now) {
				continue
			}
			item.State = deliveryExpired
			if err := saveDelivery(tx, item); err != nil {
				return err
			}
			expired++
		}
		return nil
	})
	if err == nil && expired > 0 {
		s.ops.Logger.InfoContext(ctx, "Expired detached approval notices", "count", expired)
		s.changed()
	}
	return err
}

func (s *Service) reserveWake(ctx context.Context) (Session, Delivery, string, error) {
	if s.ops.Render == nil {
		return Session{}, Delivery{}, "", nil
	}
	now := time.Now()
	found, err := s.selectWake(now)
	if err != nil {
		return Session{}, Delivery{}, "", err
	}
	if len(found.expired) > 0 {
		if err := s.expireApprovalNotices(ctx, found.expired, now); err != nil {
			return Session{}, Delivery{}, "", err
		}
	}
	if found.chosen.ID == "" {
		return Session{}, Delivery{}, "", nil
	}
	chosen := found.chosen
	event := chosen
	event.Event = "wake"
	var body string
	event.Rendered, err = s.ops.Render(found.session, found.review.Review, chosen)
	if err == nil {
		body, err = s.ops.Render(found.session, found.review.Review, event)
	}
	rendered := err == nil
	reserved := false
	err = s.write(ctx, func(tx *bolt.Tx) error {
		current, err := get[Delivery](tx, deliveries, chosen.ID)
		if err != nil {
			return err
		}
		if !sameDeliveryState(current, chosen) || s.hasWaiter(current.ReviewID) {
			return nil
		}
		if !rendered {
			current.ClaimedAt = now.UTC().Add(5 * time.Second)
			current.Attempt = max(current.Attempt, 1)
			return storeDelivery(tx, current)
		}
		current.State, current.ClaimedAt = deliveryWaking, now.UTC()
		current.Attempt++
		chosen = current
		reserved = true
		return saveDelivery(tx, current)
	})
	if err != nil || !reserved {
		return Session{}, Delivery{}, "", err
	}
	return found.session, chosen, body, nil
}

// failureKind maps an internal error to a bounded label that is safe to log
// and attach to spans without exposing paths, identifiers, or content.
func failureKind(err error) string {
	var syntax *json.SyntaxError
	var typed *json.UnmarshalTypeError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errMissing):
		return "missing"
	case errors.Is(err, errRender):
		return "render"
	case errors.As(err, &syntax), errors.As(err, &typed):
		return "decode"
	case errors.Is(err, bolterrors.ErrDatabaseNotOpen), errors.Is(err, bolterrors.ErrTimeout):
		return "unavailable"
	case errors.Is(err, bolterrors.ErrTxClosed), errors.Is(err, bolterrors.ErrDatabaseReadOnly),
		errors.Is(err, bolterrors.ErrMaxSizeReached), errors.Is(err, bolterrors.ErrBucketNotFound):
		return "storage"
	default:
		return "unknown"
	}
}
