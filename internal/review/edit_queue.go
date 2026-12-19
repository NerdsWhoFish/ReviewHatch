package review

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"
	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
)

const (
	queueHolding        = "holding"
	queueResuming       = "resuming"
	queueExpired        = "expired"
	editQueueLifetime   = 15 * time.Minute
	editQueueReplayTime = 24 * time.Hour
)

const EditQueueConflictCode = "edit_queue_conflict"

type editQueueError string

func (err editQueueError) Error() string { return string(err) }

const (
	errEditQueueClosed   = editQueueError("the edit queue ended; submit a fresh edit")
	errEditQueueExpired  = editQueueError("the edit queue expired; run reviewrabbit queue cancel or hold before editing again")
	errEditQueueProject  = editQueueError("the edit queue belongs to another project in this chat; return to that project")
	errEditQueueBusy     = editQueueError("the edit queue is already in review")
	errEditQueueApplying = editQueueError("the edit queue is already applying")
	errEditQueueEmpty    = editQueueError("the edit queue has no proposed edits")
	errEditQueueScope    = editQueueError("queue edits must stay within one trusted project and include every target")
	errEditQueueOverlap  = editQueueError("edit queue targets overlap; cancel and use one combined tool call for those targets")
	errEditQueueLimit    = editQueueError("the edit queue reached its proposal size or file limit")
)

type storedEditQueue struct {
	EditQueue
	OwnerID  string `json:"ownerId"`
	Bytes    int    `json:"bytes"`
	Comments int    `json:"comments"`
}

type editQueueReceipt struct {
	QueueID   string    `json:"queueId"`
	Digest    string    `json:"digest"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (queue storedEditQueue) visible(now time.Time) bool {
	return queue.Status == queueResuming || (queue.Status == queueHolding && now.Before(queue.ExpiresAt))
}

func (s *Service) editQueueRequest(w http.ResponseWriter, r *http.Request, session Session) {
	var input struct{}
	if !decode(w, r, &input) {
		return
	}
	ctx := r.Context()
	switch r.PathValue("action") {
	case "hold":
		value, err := s.holdEditQueue(ctx, session)
		reply(w, value, err)
	case "status":
		value, err := s.editQueueStatus(session)
		reply(w, value, err)
	case "cancel":
		value, err := s.cancelEditQueue(ctx, session)
		reply(w, value, err)
	case "resume":
		value, err := s.resumeEditQueue(ctx, session)
		reply(w, value, err)
	default:
		reply(w, nil, ErrNotFound)
	}
}

func (s *Service) editQueueOwner(tx *bolt.Tx, session Session) (Session, error) {
	if s.ops.ApplyHeldEdit == nil || (session.Agent != "codex" && session.Agent != "claude") {
		return Session{}, ErrForbidden
	}
	owner, err := authorizedSessionRecord(tx, session)
	if err == nil && !s.sessionAuthorized(owner) {
		return Session{}, ErrForbidden
	}
	return owner, err
}

func (s *Service) holdEditQueue(ctx context.Context, session Session) (EditQueue, error) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.edit_queue.hold")
	defer span.End()
	var queue storedEditQueue
	changed := false
	err := s.write(ctx, func(tx *bolt.Tx) error {
		owner, err := s.editQueueOwner(tx, session)
		if err != nil {
			return err
		}
		thread := s.sessionThreadKey(owner)
		now := time.Now().UTC()
		queue, err = get[storedEditQueue](tx, editQueues, thread)
		if err == nil && queue.visible(now) {
			if queue.OwnerID != owner.ID {
				return errEditQueueProject
			}
			if queue.Status == queueResuming {
				return errEditQueueBusy
			}
			return nil
		}
		if err != nil && !errors.Is(err, errMissing) {
			return err
		}
		if queue.ID != "" {
			if err := discardEditQueue(tx, thread, queue); err != nil {
				return err
			}
		}
		queue = storedEditQueue{
			EditQueue: EditQueue{ID: rand.Text(), Status: queueHolding, ExpiresAt: now.Add(editQueueLifetime)},
			OwnerID:   owner.ID,
		}
		owner.Started, owner.Hidden = true, false
		if err := put(tx, sessions, owner.ID, owner); err != nil {
			return err
		}
		changed = true
		return put(tx, editQueues, thread, queue)
	})
	recordChangeOutcome(span, changed, err)
	if err == nil && changed {
		s.changed()
	}
	return queue.EditQueue, err
}

func (s *Service) editQueueStatus(session Session) (EditQueue, error) {
	var queue storedEditQueue
	err := s.db.View(func(tx *bolt.Tx) error {
		owner, err := s.editQueueOwner(tx, session)
		if err != nil {
			return err
		}
		queue, err = get[storedEditQueue](tx, editQueues, s.sessionThreadKey(owner))
		if err == nil && queue.OwnerID != owner.ID {
			return errEditQueueProject
		}
		if err == nil && !queue.visible(time.Now()) {
			return errEditQueueExpired
		}
		return err
	})
	return queue.EditQueue, err
}

func queuedEditVerdict(queue storedEditQueue) Verdict {
	return Verdict{ID: queue.ID, Status: queue.Status, Queued: true, QueuedEdits: queue.Edits}
}

func (s *Service) collectQueuedEdit(ctx context.Context, session Session, proposal Proposal) (Verdict, error) {
	if proposal.Kind != "edit" || s.ops.ApplyHeldEdit == nil ||
		(session.Agent != "codex" && session.Agent != "claude") || !s.sessionAuthorized(session) {
		return Verdict{}, nil
	}
	thread, request := s.sessionThreadKey(session), session.ID+":"+proposal.RequestID
	var relevant bool
	if err := s.db.View(func(tx *bolt.Tx) error {
		relevant = tx.Bucket(editQueues).Get([]byte(thread)) != nil ||
			tx.Bucket(editQueueReceipts).Get([]byte(request)) != nil
		return nil
	}); err != nil || !relevant {
		return Verdict{}, err
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.edit_queue.collect")
	defer span.End()
	var verdict Verdict
	changed := false
	err := s.write(ctx, func(tx *bolt.Tx) error {
		owner, err := s.editQueueOwner(tx, session)
		if err != nil {
			return err
		}
		queue, queueErr := get[storedEditQueue](tx, editQueues, thread)
		if queueErr != nil && !errors.Is(queueErr, errMissing) {
			return queueErr
		}
		now := time.Now().UTC()
		receipt, err := get[editQueueReceipt](tx, editQueueReceipts, request)
		if err != nil && !errors.Is(err, errMissing) {
			return err
		}
		if err == nil && now.Before(receipt.ExpiresAt) {
			if receipt.Digest != proposalDigest(proposal) {
				return ErrConflict
			}
			if queue.ID != receipt.QueueID || !queue.visible(now) {
				return errEditQueueClosed
			}
			verdict = queuedEditVerdict(queue)
			return nil
		}
		if errors.Is(queueErr, errMissing) || tx.Bucket(requests).Get([]byte(request)) != nil {
			return nil
		}
		switch {
		case queue.OwnerID != owner.ID:
			return errEditQueueProject
		case !queue.visible(now):
			return errEditQueueExpired
		case queue.Status == queueResuming:
			return errEditQueueBusy
		case proposal.Scope != "" || proposal.NativePartial:
			return errEditQueueScope
		}
		if err := queue.add(proposal); err != nil {
			return err
		}
		entries, err := get[[]Proposal](tx, editQueuePayloads, queue.ID)
		if err != nil && !errors.Is(err, errMissing) {
			return err
		}
		if err := put(tx, editQueuePayloads, queue.ID, append(entries, proposal)); err != nil {
			return err
		}
		receipt = editQueueReceipt{QueueID: queue.ID, Digest: proposalDigest(proposal), ExpiresAt: now.Add(editQueueReplayTime)}
		if err := put(tx, editQueueReceipts, request, receipt); err != nil {
			return err
		}
		verdict = queuedEditVerdict(queue)
		changed = true
		return put(tx, editQueues, thread, queue)
	})
	recordChangeOutcome(span, changed, err)
	if err == nil && changed {
		s.changed()
	}
	return verdict, err
}

func (queue *storedEditQueue) add(proposal Proposal) error {
	size := nativeProposalBytes(proposal)
	if queue.Edits >= maxNativeBatchMembers || queue.Files+len(proposal.Files) > maxNativeBatchFiles ||
		queue.Bytes+size > maxNativeBatchBytes || queue.Comments+len(proposal.Comments) > maxReviewComments {
		return errEditQueueLimit
	}
	for _, comment := range proposal.Comments {
		if !ValidComment(Review{Files: proposal.Files}, comment) {
			return ErrInvalid
		}
	}
	for _, file := range proposal.Files {
		key := reviewpath.PortableKey(file.Path)
		for _, path := range queue.Paths {
			other := reviewpath.PortableKey(path)
			if key == other || strings.HasPrefix(key, other+"/") || strings.HasPrefix(other, key+"/") {
				return errEditQueueOverlap
			}
		}
		queue.Paths = append(queue.Paths, file.Path)
	}
	queue.Edits++
	queue.Files = len(queue.Paths)
	queue.Bytes += size
	queue.Comments += len(proposal.Comments)
	return nil
}

func (s *Service) freezeEditQueue(ctx context.Context, session Session) (storedEditQueue, []Proposal, error) {
	var queue storedEditQueue
	var entries []Proposal
	err := s.write(ctx, func(tx *bolt.Tx) error {
		owner, err := s.editQueueOwner(tx, session)
		if err != nil {
			return err
		}
		thread := s.sessionThreadKey(owner)
		queue, err = get[storedEditQueue](tx, editQueues, thread)
		if err != nil {
			return err
		}
		switch {
		case queue.OwnerID != owner.ID:
			return errEditQueueProject
		case !queue.visible(time.Now()):
			return errEditQueueExpired
		case queue.Status == queueResuming:
			return errEditQueueBusy
		case queue.Edits == 0:
			return errEditQueueEmpty
		}
		entries, err = get[[]Proposal](tx, editQueuePayloads, queue.ID)
		if err != nil {
			return err
		}
		queue.Status = queueResuming
		return put(tx, editQueues, thread, queue)
	})
	return queue, entries, err
}

func (s *Service) resumeEditQueue(ctx context.Context, session Session) (Verdict, error) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.edit_queue.resume")
	defer span.End()
	s.reviewWorkMu.Lock()
	if s.reviewContext.Err() != nil {
		s.reviewWorkMu.Unlock()
		return Verdict{}, context.Canceled
	}
	s.reviewWorkers.Add(1)
	s.reviewWorkMu.Unlock()
	defer s.reviewWorkers.Done()

	queue, entries, err := s.freezeEditQueue(ctx, session)
	if err != nil {
		recordChangeOutcome(span, false, err)
		return Verdict{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.reviewContext, cancel)()
	s.mu.Lock()
	s.editQueueCancels[queue.ID] = cancel
	s.mu.Unlock()
	defer s.finishEditQueue(context.WithoutCancel(ctx), s.sessionThreadKey(session), queue.ID)
	s.changed()
	span.SetAttributes(attribute.Int("reviewhatch.edit.batch_size", len(entries)))

	proposal := Proposal{queuedReviewID: queue.ID, fromEditQueue: true, RequestID: rand.Text(), Kind: "edit",
		NoteKey: editQueueNoteKey(queue.ID),
		Title:   fmt.Sprintf("Apply %d queued edits", queue.Edits), ReserveFeedback: true}
	for _, entry := range entries {
		if !s.pathsAllowed(session, "", entry.Files) {
			return Verdict{}, ErrForbidden
		}
		proposal.Files = append(proposal.Files, entry.Files...)
		proposal.Comments = append(proposal.Comments, entry.Comments...)
		if entry.NoteKey != "" {
			member := nativeProposalMember{noteKey: entry.NoteKey}
			for _, file := range entry.Files {
				member.paths = append(member.paths, file.Path)
			}
			proposal.heldMembers = append(proposal.heldMembers, member)
		}
	}
	verdict, err := s.submitPrepared(ctx, session, proposal)
	if errors.Is(err, context.Canceled) {
		if item, readErr := s.Review(queue.ID); readErr == nil && item.Status == Cancelled {
			return Verdict{ID: item.ID, Revision: item.Revision, Status: Cancelled}, nil
		}
	}
	if err == nil && verdict.Released {
		verdict, err = s.applyEditQueue(context.WithoutCancel(ctx), session, verdict)
	}
	recordChangeOutcome(span, verdict.Status == Applied, err)
	return verdict, err
}

func (s *Service) applyEditQueue(ctx context.Context, session Session, verdict Verdict) (Verdict, error) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.edit_queue.apply")
	defer span.End()
	item, err := s.Review(verdict.ID)
	if err != nil {
		return Verdict{}, err
	}
	details, applyErr := s.ops.ApplyHeldEdit(ctx, session, item)
	verdict.Released = false
	landed := applyErr == nil || (len(details.Files) != 0 && details.valid(item.Files, true))
	verdict.Status = ApplyFailed
	if landed {
		verdict.Status = Applied
	}
	if applyErr != nil {
		verdict.Reason = applyErr.Error()
	}
	err = s.recordApplication(ctx, session, item.ID, item.Revision, landed, details, true, verdict.Reason)
	recordChangeOutcome(span, landed && err == nil, errors.Join(applyErr, err))
	return verdict, err
}

func (s *Service) finishEditQueue(ctx context.Context, thread, id string) {
	s.mu.Lock()
	delete(s.editQueueCancels, id)
	s.mu.Unlock()
	err := s.write(ctx, func(tx *bolt.Tx) error {
		queue, err := get[storedEditQueue](tx, editQueues, thread)
		if errors.Is(err, errMissing) || (err == nil && queue.ID != id) {
			return nil
		}
		if err != nil {
			return err
		}
		return discardEditQueue(tx, thread, queue)
	})
	if err == nil {
		s.changed()
	} else {
		s.warnFailure(ctx, "Could not finish the edit queue", err)
	}
}

func (s *Service) cancelEditQueue(ctx context.Context, session Session) (EditQueue, error) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.edit_queue.cancel")
	defer span.End()
	var queue storedEditQueue
	err := s.write(ctx, func(tx *bolt.Tx) error {
		owner, err := s.editQueueOwner(tx, session)
		if err != nil {
			return err
		}
		thread := s.sessionThreadKey(owner)
		queue, err = get[storedEditQueue](tx, editQueues, thread)
		if err != nil {
			return err
		}
		if queue.OwnerID != owner.ID {
			return errEditQueueProject
		}
		if err := cancelQueuedReview(tx, queue); err != nil {
			return err
		}
		return discardEditQueue(tx, thread, queue)
	})
	recordChangeOutcome(span, err == nil, err)
	if err == nil {
		s.signalEditQueueCancellation(queue.ID)
		s.changed()
	}
	return queue.EditQueue, err
}

func (s *Service) signalEditQueueCancellation(id string) {
	s.mu.Lock()
	cancel := s.editQueueCancels[id]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func cancelQueuedReview(tx *bolt.Tx, queue storedEditQueue) error {
	if queue.Status != queueResuming {
		return nil
	}
	item, err := get[storedReview](tx, reviews, queue.ID)
	if errors.Is(err, errMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if item.HandedOff {
		return errEditQueueApplying
	}
	if activeReview(item.Status) {
		item.Status, item.Reason, item.CheckStage = Cancelled, "The coding agent cancelled the edit queue.", ""
		skipReviewers(&item, item.Reason)
		return saveReviewDecision(tx, item)
	}
	return nil
}

func discardEditQueue(tx *bolt.Tx, thread string, queue storedEditQueue) error {
	if err := discardEditQueuePayload(tx, queue); err != nil {
		return err
	}
	return tx.Bucket(editQueues).Delete([]byte(thread))
}

func editQueueNoteKey(id string) string {
	return tokenDigest("edit-queue:" + id)
}

func discardEditQueuePayload(tx *bolt.Tx, queue storedEditQueue) error {
	if err := tx.Bucket(editQueuePayloads).Delete([]byte(queue.ID)); err != nil {
		return err
	}
	return tx.Bucket(queuedNotes).Delete([]byte(queuedNoteKey(queue.OwnerID, editQueueNoteKey(queue.ID))))
}

func pruneEditQueues(tx *bolt.Tx, now time.Time, restarting bool) (bool, error) {
	var discard, expire []string
	err := tx.Bucket(editQueues).ForEach(func(key, _ []byte) error {
		queue, err := get[storedEditQueue](tx, editQueues, string(key))
		if err != nil {
			return err
		}
		switch {
		case queue.Status == queueResuming && restarting, queue.Status == queueExpired && !now.Before(queue.ExpiresAt.Add(editQueueReplayTime)):
			discard = append(discard, string(key))
		case queue.Status == queueHolding && !now.Before(queue.ExpiresAt):
			expire = append(expire, string(key))
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	for _, key := range discard {
		queue, err := get[storedEditQueue](tx, editQueues, key)
		if err != nil {
			return false, err
		}
		if err := discardEditQueue(tx, key, queue); err != nil {
			return false, err
		}
	}
	for _, key := range expire {
		queue, err := get[storedEditQueue](tx, editQueues, key)
		if err != nil {
			return false, err
		}
		queue.Status, queue.Paths = queueExpired, nil
		if err := discardEditQueuePayload(tx, queue); err != nil {
			return false, err
		}
		if err := put(tx, editQueues, key, queue); err != nil {
			return false, err
		}
	}
	var receipts []string
	if err := tx.Bucket(editQueueReceipts).ForEach(func(key, _ []byte) error {
		receipt, err := get[editQueueReceipt](tx, editQueueReceipts, string(key))
		if err == nil && !now.Before(receipt.ExpiresAt) {
			receipts = append(receipts, string(key))
		}
		return err
	}); err != nil {
		return false, err
	}
	for _, key := range receipts {
		if err := tx.Bucket(editQueueReceipts).Delete([]byte(key)); err != nil {
			return false, err
		}
	}
	return len(discard)+len(expire) != 0, nil
}

func (s *Service) sweepEditQueues(ctx context.Context, now time.Time) {
	var changed bool
	err := s.write(ctx, func(tx *bolt.Tx) error {
		var err error
		changed, err = pruneEditQueues(tx, now, false)
		return err
	})
	if err != nil {
		s.warnFailure(ctx, "Could not expire edit queues", err)
	} else if changed {
		s.changed()
	}
}
