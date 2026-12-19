package review

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/NerdsWhoFish/ReviewRabbit/internal/reviewpath"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	EditQuestionEvent = "edit_question"
	LSPCheckEvent     = "lsp_issue"
	editStageQueued   = "queued"
	editStageLint     = "lint"
	editStageLSP      = "lsp"
	editStageReview   = "reviewers"
)

func (s *Service) Submit(ctx context.Context, session Session, proposal Proposal) (Verdict, error) {
	if !validProposal(proposal) {
		return Verdict{}, ErrInvalid
	}
	if proposal.NoteKey != "" && !s.canQueueNotes(session) {
		return Verdict{}, ErrForbidden
	}
	if proposal.Scope != "" && (s.ops.AuthorizeScopedEdit == nil || !s.ops.AuthorizeScopedEdit(session, proposal.Scope, proposal.Files)) {
		return Verdict{}, ErrForbidden
	}
	if proposal.Kind == "edit" && !s.pathsAllowed(session, proposal.Scope, proposal.Files) {
		return Verdict{}, ErrForbidden
	}
	if proposal.Subagent != "" {
		proposal.Subagent, _ = NormalizeSessionName(proposal.Subagent)
	}
	if verdict, err := s.collectQueuedEdit(ctx, session, proposal); err != nil || verdict.Queued {
		return verdict, err
	}
	return s.submitNativeEdit(ctx, session, proposal)
}

func (s *Service) submitPrepared(ctx context.Context, session Session, proposal Proposal) (Verdict, error) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.intake")
	defer span.End()
	span.SetAttributes(attribute.Bool("reviewhatch.subagent_attributed", proposal.Subagent != ""))
	span.SetAttributes(attribute.Bool("reviewhatch.scoped_edit", proposal.Scope != ""))
	item, isNew, err := s.begin(ctx, session, proposal)
	if proposal.queuedReviewID != "" {
		s.clearNativeQueuedEdit(proposal.queuedReviewID)
	}
	if err != nil {
		return Verdict{}, err
	}
	if !isNew || item.Kind == "markdown" {
		// Replays observe the disposition without permission to write again.
		return Verdict{ID: item.ID, Revision: item.Revision, Status: item.Status}, nil
	}
	defer s.endWait(ctx, item.ID)

	if err := s.check(ctx, session, item); err != nil {
		return Verdict{}, err
	}
	s.notifyInbox(ctx)
	for {
		changed := s.Changed()
		current, err := s.Review(item.ID)
		if err != nil {
			return Verdict{}, err
		}
		if current.Status != Linting && (current.Status != Pending || current.Detached) {
			if ctx.Err() != nil {
				return Verdict{}, ctx.Err()
			}
			return s.handoff(ctx, session, current, proposal.ReserveFeedback)
		}
		select {
		case <-ctx.Done():
			return Verdict{}, ctx.Err()
		case <-changed:
		}
	}
}

func (s *Service) pathsAllowed(session Session, scope string, files []File) bool {
	for _, file := range files {
		if !validatePath(file.Path) || reviewpath.Excluded(file.Path) {
			return false
		}
	}
	return s.ops.ReviewPathsAllowed == nil || s.ops.ReviewPathsAllowed(session, scope, files)
}

func validProposal(p Proposal) bool {
	if !validLabel(p.RequestID, 180) || !validLabel(p.Title, 240) || len(p.Files) > 256 || p.URL != "" {
		return false
	}
	if p.Kind == "markdown" {
		return p.Scope == "" && p.NoteKey == "" && p.Markdown != "" && len(p.Files) == 0 && len(p.Markdown) <= 2<<20
	}
	if p.Kind != "edit" || len(p.Files) == 0 || p.Markdown != "" {
		return false
	}
	if p.NoteKey != "" && !validNotePatchKey(p.NoteKey) {
		return false
	}
	seen := map[string]bool{}
	var size int
	for _, file := range p.Files {
		if !validatePath(file.Path) || seen[file.Path] || (file.Before == nil && file.After == nil) {
			return false
		}
		seen[file.Path] = true
		for _, content := range []*string{file.Before, file.After} {
			if content != nil {
				size += len(*content)
			}
		}
	}
	return size <= 8<<20
}

func (s *Service) begin(ctx context.Context, session Session, p Proposal) (storedReview, bool, error) {
	var item storedReview
	isNew := false
	reopened := false
	var queuedAttached, queuedInvalid, carriedNotes int
	revision := proposalDigest(p)
	key := session.ID + ":" + p.RequestID
	err := s.write(ctx, func(tx *bolt.Tx) error {
		id, err := get[string](tx, requests, key)
		if err == nil {
			item, err = get[storedReview](tx, reviews, id)
			if err == nil && !proposalMatchesReview(item, p.RequestID, revision) {
				return ErrConflict
			}
			return err
		}
		if !errors.Is(err, errMissing) {
			return err
		}
		current, err := get[Session](tx, sessions, session.ID)
		if err != nil {
			return err
		}
		if p.queuedReviewID != "" && (current.Credential != session.Credential || !s.sessionAuthorized(current)) {
			return ErrForbidden
		}
		if p.fromEditQueue {
			queue, err := get[storedEditQueue](tx, editQueues, s.sessionThreadKey(current))
			if err != nil || queue.ID != p.queuedReviewID || queue.Status != queueResuming {
				return errEditQueueClosed
			}
		}
		group, err := s.threadSessions(tx, current)
		if err != nil {
			return err
		}
		id = p.queuedReviewID
		if id == "" {
			id = rand.Text()
		}
		item = storedReview{QueueOwned: p.fromEditQueue, Review: Review{
			Summary: Summary{ID: id, SessionID: current.ID, Revision: revision, Title: p.Title,
				Subagent: p.Subagent, Kind: p.Kind, Status: Linting, Mode: threadMode(group)},
			Files: p.Files, Markdown: p.Markdown, Scope: p.Scope, Annotations: []Annotation{}, Findings: []Finding{},
		}}
		if item.Kind == "edit" {
			item.CheckStage = editStageQueued
		}
		if p.Kind == "markdown" {
			item.Status = Open
		}
		if p.Kind == LocalChangeKind {
			item.LocalChange = p.LocalChange
			item.Status, item.Mode = Pending, Blocking
		}
		if err := s.queueAgentReviews(tx, current, &item); err != nil {
			return err
		}
		if item.Kind == LocalChangeKind && s.ops.AnalyzeLocalChange == nil {
			markAgentReviewReady(&item)
		}
		if err := addAnnotations(&item.Review, "agent", p.Comments); err != nil {
			return err
		}
		if p.NoteKey != "" {
			if current.Credential != session.Credential {
				return ErrForbidden
			}
			queuedAttached, queuedInvalid, err = attachQueuedNotes(tx, &item.Review, p.NoteKey)
			if err != nil {
				return err
			}
		}
		noteMembers := p.nativeMembers
		if p.fromEditQueue {
			noteMembers = p.heldMembers
		}
		if len(noteMembers) != 0 {
			batchAttached, batchInvalid, err := attachBatchNotes(tx, &item.Review, noteMembers)
			if err != nil {
				return err
			}
			queuedAttached, queuedInvalid = queuedAttached+batchAttached, queuedInvalid+batchInvalid
		}
		if item.Kind == "edit" && current.Credential != "" && current.Credential == session.Credential {
			carriedNotes, err = carryDetachedNotes(tx, &item.Review)
			if err != nil {
				return err
			}
		}
		if err := linkNativeBatchMembers(tx, session.ID, p, &item); err != nil {
			return err
		}
		if err := saveReview(tx, item); err != nil {
			return err
		}
		if current.Hidden {
			current.Hidden = false
			if err := put(tx, sessions, current.ID, current); err != nil {
				return err
			}
			reopened = true
		}
		isNew = true
		return put(tx, requests, key, item.ID)
	})
	// Registering after commit is safe: no delivery or decision can target the
	// edit until check() moves it out of Linting.
	if err == nil && isNew && item.Kind == "edit" {
		s.mu.Lock()
		s.waiters[item.ID] = ctx
		s.mu.Unlock()
	}
	if err == nil && carriedNotes > 0 {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Int("reviewhatch.retry_notes.attached", carriedNotes))
	}
	if err == nil && isNew && (p.NoteKey != "" || len(p.nativeMembers) != 0 || len(p.heldMembers) != 0) {
		trace.SpanFromContext(ctx).SetAttributes(
			attribute.Int("reviewhatch.queued_notes.attached", queuedAttached),
			attribute.Int("reviewhatch.queued_notes.invalid_anchors", queuedInvalid),
		)
	}
	if err == nil && isNew {
		if reopened {
			trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("reviewhatch.session_reopened", true))
		}
		s.changed()
	}
	return item, isNew, err
}

func (s *Service) check(ctx context.Context, session Session, item storedReview) error {
	intake := trace.SpanFromContext(ctx)
	if err := s.setEditCheckStage(ctx, item.ID, editStageLint); err != nil {
		return err
	}
	var (
		findings []Finding
		failure  error
		stage    = editStageLint
	)
	if s.ops.Check != nil {
		findings, failure = s.runEditCheck(ctx, "review.lint", session, item.Review, s.ops.Check)
	}
	if failure == nil && !slices.ContainsFunc(findings, func(f Finding) bool { return f.Blocking }) && s.ops.CheckLSP != nil {
		stage = editStageLSP
		if err := s.setEditCheckStage(ctx, item.ID, stage); err != nil {
			return err
		}
		diagnostics, err := s.runEditCheck(ctx, "review.lsp.check", session, item.Review, s.ops.CheckLSP)
		findings, failure = append(findings, diagnostics...), err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reopened := false
	err := s.write(ctx, func(tx *bolt.Tx) error {
		current, err := get[storedReview](tx, reviews, item.ID)
		if err != nil {
			return err
		}
		if current.Status != Linting {
			return nil
		}
		current.Findings = append([]Finding{}, findings...)
		current.CheckStage = ""
		event := ""
		switch {
		case failure != nil:
			current.Status, current.Reason = CheckFailed, "A required check could not finish. Check the configured tools and workspace."
			var detail interface{ CheckMessage() string }
			if errors.As(failure, &detail) {
				current.Reason = detail.CheckMessage()
			}
			event = "operational"
		case slices.ContainsFunc(findings, func(f Finding) bool { return f.Blocking }):
			current.Status, current.Reason = Denied, "An enabled linter rejected the proposed edit."
			event = "lint_issue"
			if stage == editStageLSP {
				current.Reason = "Language-server diagnostics rejected the proposed edit."
				event = LSPCheckEvent
			}
		case current.ReviewerBatch != nil:
			current.Status, current.CheckStage = Pending, editStageReview
			current.AgentReviewPending = true
			markAgentReviewReady(&current)
		case current.Mode == NonBlocking:
			current.Status = Released
		default:
			current.Status = Pending
		}
		if event != "" {
			skipReviewers(&current, "A required check prevented this edit from reaching review.")
			if err := queueFeedback(tx, &current.Review, event, nil); err != nil {
				return err
			}
		}
		owner, err := get[Session](tx, sessions, session.ID)
		if err != nil {
			return err
		}
		if owner.Hidden {
			owner.Hidden = false
			if err := put(tx, sessions, owner.ID, owner); err != nil {
				return err
			}
			reopened = true
		}
		return saveReview(tx, current)
	})
	if err == nil {
		s.wakeReviewerWork()
		if reopened {
			intake.SetAttributes(attribute.Bool("reviewhatch.session_reopened", true))
		}
		s.changed()
	}
	return err
}

func (s *Service) runEditCheck(ctx context.Context, name string, session Session, item Review, check func(context.Context, Session, Review) ([]Finding, error)) ([]Finding, error) {
	ctx, span := s.ops.Tracer.Start(ctx, name)
	defer span.End()
	findings, err := check(ctx, session, item)
	outcome := "passed"
	switch {
	case err != nil:
		outcome = "check_failed"
		kind := "unknown"
		var detail interface{ CheckFailureKind() string }
		if errors.As(err, &detail) {
			kind = detail.CheckFailureKind()
		}
		span.SetStatus(codes.Error, "required check failed")
		span.SetAttributes(attribute.String("reviewhatch.check.failure_kind", kind))
		traceContext := span.SpanContext()
		s.ops.Logger.WarnContext(ctx, "Required review check could not finish", "reviewhatch.check.stage", name,
			"reviewhatch.check.failure_kind", kind, "trace_id", traceContext.TraceID().String(), "span_id", traceContext.SpanID().String())
	case slices.ContainsFunc(findings, func(f Finding) bool { return f.Blocking }):
		outcome = "rejected"
	}
	span.SetAttributes(attribute.String("reviewhatch.outcome", outcome))
	return findings, err
}

func (s *Service) setEditCheckStage(ctx context.Context, id, stage string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := s.write(ctx, func(tx *bolt.Tx) error {
		item, err := get[storedReview](tx, reviews, id)
		if err != nil {
			return err
		}
		if item.Status != Linting {
			return ErrConflict
		}
		item.CheckStage = stage
		return storeReview(tx, item)
	})
	if err == nil {
		s.changed()
	}
	return err
}

func (s *Service) Decide(ctx context.Context, id string, verdict Decision) (Review, error) {
	ctx, span := s.ops.Tracer.Start(ctx, "review.decide")
	defer span.End()
	if verdict.Action == "approve" {
		item, err := s.Review(id)
		if err == nil && item.AgentReviewPending {
			recordChangeOutcome(span, false, errAgentReviewPending)
			return Review{}, errAgentReviewPending
		}
		if err == nil && item.Kind == LocalChangeKind && item.Status == Pending && item.Revision == verdict.Revision {
			if _, err := s.verifyLocalChange(ctx, item); err != nil {
				recordChangeOutcome(span, false, err)
				return Review{}, err
			}
		}
	}
	var item storedReview
	var prKey string
	err := s.write(ctx, func(tx *bolt.Tx) error {
		var err error
		item, err = s.visibleReview(tx, id)
		if err != nil {
			return err
		}
		if item.Revision != verdict.Revision {
			return ErrConflict
		}
		if item.AgentReviewPending && (verdict.Action == "approve" || verdict.Action == "request_changes" || verdict.Action == "ask_agent") {
			return errAgentReviewPending
		}
		if verdict.Action == "request_changes" && len(verdict.Comments) == 0 &&
			(item.Kind != "edit" || len(humanDraftComments(item.Review))+len(deniedReviewerComments(item.AgentReviews)) == 0) {
			return errRequestChangesNeedsNote
		}
		if item.PullRequest != nil && verdict.Action == "ask_agent" {
			span.SetAttributes(attribute.String("reviewhatch.action", PRQuestionEvent))
		}
		if err := addAnnotations(&item.Review, "human", verdict.Comments); err != nil {
			return err
		}
		consumeHumanDrafts(&item.Review, verdict.Comments)
		if item.PullRequest != nil {
			prKey, err = s.decidePR(tx, &item, verdict)
			return err
		}
		if item.Kind == LocalChangeKind {
			return decideLocalChange(tx, &item, verdict)
		}
		if item.Kind == "edit" {
			return s.decideEdit(ctx, tx, &item, verdict)
		}
		return decideMarkdown(tx, &item, verdict)
	})
	recordChangeOutcome(span, err == nil, err)
	if err == nil {
		if prKey != "" {
			s.syncPRCheckpoint(ctx, prKey)
		}
		span.SetAttributes(attribute.Bool("reviewhatch.review.detached", item.Detached))
		s.changed()
	}
	return item.Review, err
}

func (s *Service) decideEdit(ctx context.Context, tx *bolt.Tx, item *storedReview, decision Decision) error {
	event := ""
	switch decision.Action {
	case "approve", "request_changes":
		if item.Status != Pending {
			return ErrConflict
		}
		item.Detached = item.Detached || !s.waiterActive(item.ID)
		switch {
		case decision.Action == "request_changes":
			item.Status, item.Reason, event = Denied, "The reviewer requested changes.", "request_changes"
		case item.Detached:
			item.Status, item.Reason, event = Approved, detachedApprovalReason, "approve_with_notes"
		default:
			item.Status = Released
			if len(decision.Comments) > 0 {
				event = "approve_with_notes"
			}
		}
	case "feedback":
		switch item.Status {
		case Released, Applied, ApplyFailed, Approved, Denied:
		default:
			return ErrConflict
		}
		if len(decision.Comments) == 0 {
			return ErrInvalid
		}
		event = "feedback"
	case "ask_agent":
		if item.Status != Pending {
			return ErrConflict
		}
		if len(decision.Comments) == 0 {
			return ErrInvalid
		}
		// Return the edit hook so the same turn can answer.
		item.Detached = true
		item.Reason = "The agent can answer your question. This edit is still awaiting a decision."
		event = EditQuestionEvent
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("reviewhatch.action", event))
	default:
		return ErrInvalid
	}
	if event != "" {
		comments := decision.Comments
		if event == "request_changes" {
			comments = append(comments, humanDraftComments(item.Review)...)
			comments = append(comments, deniedReviewerComments(item.AgentReviews)...)
		}
		if err := queueFeedback(tx, &item.Review, event, comments); err != nil {
			return err
		}
	}
	return saveReviewDecision(tx, *item)
}

func decideMarkdown(tx *bolt.Tx, item *storedReview, decision Decision) error {
	switch decision.Action {
	case "feedback":
		if item.Status != Open {
			return ErrConflict
		}
		if len(decision.Comments) == 0 {
			return ErrInvalid
		}
		if err := queueFeedback(tx, &item.Review, decision.Action, decision.Comments); err != nil {
			return err
		}
		return saveReviewDecision(tx, *item)
	case "approve", "request_changes", "ask_agent":
		return ErrConflict
	default:
		return ErrInvalid
	}
}

func decideLocalChange(tx *bolt.Tx, item *storedReview, decision Decision) error {
	if decision.Action == "feedback" {
		if item.Status != Approved && item.Status != Denied {
			return ErrConflict
		}
		if len(decision.Comments) == 0 {
			return ErrInvalid
		}
		if err := queueFeedback(tx, &item.Review, decision.Action, decision.Comments); err != nil {
			return err
		}
		return saveReviewDecision(tx, *item)
	}
	if item.Status != Pending {
		return ErrConflict
	}
	event := LocalChangeDecisionEvent
	switch decision.Action {
	case "approve":
		item.Status = Approved
	case "request_changes":
		item.Status = Denied
	case "ask_agent":
		if len(decision.Comments) == 0 {
			return ErrInvalid
		}
		event = LocalChangeQuestionEvent
	default:
		return ErrInvalid
	}
	if err := queueFeedback(tx, &item.Review, event, decision.Comments); err != nil {
		return err
	}
	return saveReviewDecision(tx, *item)
}

func (s *Service) handoff(ctx context.Context, session Session, current Review, reserveFeedback bool) (Verdict, error) {
	var stale bool
	if current.Status == Released && s.ops.Baseline != nil {
		stale = s.ops.Baseline(session, current) != nil
	}
	result := Verdict{ID: current.ID, Revision: current.Revision}
	err := s.write(ctx, func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		item, err := get[storedReview](tx, reviews, current.ID)
		if err != nil {
			return err
		}
		if item.Status == Released && !item.HandedOff {
			if stale {
				item.Status, item.Reason = Stale, "The live workspace changed while this edit was in review."
				skipReviewers(&item, "The live workspace changed before the edit could apply.")
				if err := queueFeedback(tx, &item.Review, "operational", nil); err != nil {
					return err
				}
			} else {
				item.HandedOff, result.Released = true, true
				item.HandedOffAt = time.Now().UTC()
				if item.LintDeferred {
					if err := queueTurnLint(tx, item); err != nil {
						return err
					}
				}
			}
			if err := saveReview(tx, item); err != nil {
				return err
			}
		}
		result.Status = item.Status
		var selected Delivery
		err = eachOpenDelivery(tx, func(delivery Delivery) error {
			if delivery.ReviewID == item.ID && delivery.State == "pending" &&
				(delivery.Event == "lint_issue" || delivery.Event == LSPCheckEvent || delivery.Event == "request_changes" || delivery.Event == "operational" || delivery.Event == EditQuestionEvent) &&
				(selected.ID == "" || delivery.CreatedAt.Before(selected.CreatedAt)) {
				selected = delivery
			}
			return nil
		})
		if err != nil || selected.ID == "" {
			return err
		}
		result.FeedbackID = selected.ID
		if reserveFeedback {
			selected.ReservedUntil = time.Now().UTC().Add(30 * time.Second)
			return storeDelivery(tx, selected)
		}
		return nil
	})
	if err == nil {
		s.changed()
	}
	return result, err
}

const detachedReviewReason = "The agent stopped waiting for this edit. You can finish the review and send the decision as feedback."
const detachedApprovalReason = "The agent stopped waiting. The approval is recorded and the original edit stayed blocked."

func (s *Service) waiterActive(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	waiter := s.waiters[id]
	return waiter != nil && waiter.Err() == nil
}

func (s *Service) endWait(ctx context.Context, id string) {
	s.mu.Lock()
	delete(s.waiters, id)
	s.mu.Unlock()
	var retained bool
	err := s.db.Update(func(tx *bolt.Tx) error {
		item, err := get[storedReview](tx, reviews, id)
		if err != nil {
			return err
		}
		retained = (item.Status == Pending && !item.Detached) || (item.Status == Released && !item.HandedOff && item.Mode == Blocking)
		return disconnectReview(tx, item)
	})
	trace.SpanFromContext(ctx).SetAttributes(attribute.Bool("reviewhatch.review.retained_after_disconnect", retained && err == nil))
	if err != nil {
		s.warnFailure(ctx, "Could not reconcile a closed review waiter", err)
	}
	s.changed()
}

func disconnectReview(tx *bolt.Tx, item storedReview) error {
	switch {
	case item.Status == Pending && !item.Detached:
		item.Detached, item.Reason = true, detachedReviewReason
	case item.Status == Released && !item.HandedOff && item.Mode == Blocking:
		item.Detached, item.Status, item.Reason = true, Approved, detachedApprovalReason
		if item.DeliveryStatus == "" {
			if err := queueFeedback(tx, &item.Review, "approve_with_notes", nil); err != nil {
				return err
			}
		}
	case item.Status == Linting || (item.Status == Released && !item.HandedOff):
		item.Status, item.Reason = Cancelled, "The agent stopped waiting for this edit."
		item.CheckStage = ""
		skipReviewers(&item, "The edit stopped before reaching review.")
	default:
		return nil
	}
	return saveReviewDecision(tx, item)
}

func (s *Service) ReportApply(session Session, id, revision string, applied bool) error {
	return s.reportApplication(context.Background(), session, id, revision, applied, Application{})
}

func (s *Service) reportApplication(ctx context.Context, session Session, id, revision string, applied bool, details Application) error {
	return s.recordApplication(ctx, session, id, revision, applied, details, false, "")
}

func (s *Service) recordApplication(ctx context.Context, session Session, id, revision string, applied bool, details Application, queueOwned bool, reason string) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.edit.report_application")
	defer span.End()
	span.SetAttributes(attribute.Bool("reviewhatch.edit.applied", applied),
		attribute.Bool("reviewhatch.edit.input_changed", details.InputChanged),
		attribute.Int("reviewhatch.edit.files_reported", len(details.Files)))
	err := s.write(ctx, func(tx *bolt.Tx) error {
		item, err := get[storedReview](tx, reviews, id)
		if err != nil {
			return err
		}
		if item.SessionID != session.ID || item.QueueOwned != queueOwned {
			return ErrForbidden
		}
		status := ApplyFailed
		if applied {
			status = Applied
		}
		if item.Revision != revision || !item.HandedOff {
			return ErrConflict
		}
		if len(item.ApplyMembers) != 0 {
			return recordNativeBatchApplication(tx, item, applied, details)
		}
		if details.ApplyMember != "" {
			return ErrInvalid
		}
		if item.Status != Released && item.Status != status {
			return ErrConflict
		}
		if !details.valid(item.Files, applied) {
			return ErrInvalid
		}
		if len(details.Files) != 0 || details.InputChanged {
			item.Application = &details
		}
		if item.LintDeferred && item.Status == Released {
			if err := updateTurnLint(tx, item, true); err != nil {
				return err
			}
			if applied {
				if err := registerTurnAgentReview(tx, &item); err != nil {
					return err
				}
			}
		}
		if !applied {
			skipReviewers(&item, "The edit did not apply.")
		} else if !item.LintDeferred {
			markAgentReviewReady(&item)
		}
		item.Status, item.Handoff = status, ""
		if queueOwned {
			item.Reason = reason
		}
		return saveReview(tx, item)
	})
	recordChangeOutcome(span, err == nil, err)
	if err == nil {
		s.changed()
		s.wakeReviewerWork()
	}
	return err
}

type Application struct {
	Files        []FileApplication `json:"files,omitempty"`
	InputChanged bool              `json:"inputChanged,omitempty"`
	ApplyMember  string            `json:"applyMember,omitempty"`
	Failed       bool              `json:"failed,omitempty"`
}

type FileApplication struct {
	Path    string `json:"path"`
	Applied bool   `json:"applied"`
}

func (report Application) valid(files []File, applied bool) bool {
	if report.Failed {
		return false
	}
	if len(report.Files) == 0 {
		return true
	}
	if len(report.Files) != len(files) {
		return false
	}
	expected := make(map[string]bool, len(files))
	for _, file := range files {
		expected[file.Path] = true
	}
	for _, file := range report.Files {
		if !expected[file.Path] || (applied && !file.Applied) {
			return false
		}
		delete(expected, file.Path)
	}
	return true
}

func (s *Service) Annotate(session Session, id, revision string, comments []Comment) error {
	if len(comments) == 0 {
		return ErrInvalid
	}
	err := s.db.Update(func(tx *bolt.Tx) error {
		item, err := get[storedReview](tx, reviews, id)
		if err != nil {
			return err
		}
		if item.SessionID != session.ID {
			return ErrForbidden
		}
		if !s.prReviewAllowed(item.Review) {
			return ErrForbidden
		}
		if item.Revision != revision || (item.PullRequest != nil && item.PullRequest.DiscussionOnly) {
			return ErrConflict
		}
		if err := addAnnotations(&item.Review, "agent", comments); err != nil {
			return err
		}
		return saveReview(tx, item)
	})
	if err == nil {
		s.changed()
	}
	return err
}

const (
	maxReviewAnnotations = 2000
	maxReviewComments    = 200
)

func addAnnotations(item *Review, author string, comments []Comment) error {
	if len(comments) > maxReviewComments || len(item.Annotations)+len(comments) > maxReviewAnnotations {
		return ErrInvalid
	}
	for _, comment := range comments {
		comment.Body = strings.TrimSpace(comment.Body)
		if !ValidComment(*item, comment) {
			return ErrInvalid
		}
		item.Annotations = append(item.Annotations, Annotation{ID: rand.Text(), Author: author, Comment: comment})
	}
	return nil
}

func ValidComment(item Review, comment Comment) bool {
	return validCommentBody(strings.TrimSpace(comment.Body)) && validAnchor(item, comment)
}

const maxCommentBodyBytes = 16000

func validCommentBody(body string) bool {
	return body != "" && len(body) <= maxCommentBodyBytes
}

func validAnchor(item Review, comment Comment) bool {
	if comment.Path == "" {
		return comment.Side == "" && comment.Line == 0 && comment.EndLine == 0
	}
	var content *string
	if item.Kind == "markdown" && comment.Path == "document.md" && comment.Side == "new" {
		content = &item.Markdown
	} else {
		for _, file := range item.Files {
			if file.Path != comment.Path {
				continue
			}
			switch comment.Side {
			case "old":
				content = file.Before
			case "new":
				content = file.After
			}
		}
	}
	if content == nil || comment.Line < 1 || (comment.EndLine != 0 && comment.EndLine < comment.Line) {
		return false
	}
	length := strings.Count(strings.TrimSuffix(*content, "\n"), "\n") + 1
	return comment.Line <= length && comment.EndLine <= length
}

func (item Review) supportsNavigation() bool {
	if item.LocalChange != nil {
		return item.LocalChange.NavigationReady
	}
	return (item.Kind == "edit" || item.Kind == GitHubPR) &&
		(item.PullRequest == nil || item.PullRequest.NavigationReady)
}

func (s *Service) Navigation(ctx context.Context, id string, input Navigation) (any, error) {
	if s.ops.Navigate == nil || !validatePath(input.Path) || (input.Side != "old" && input.Side != "new") {
		return nil, ErrInvalid
	}
	item, err := s.Review(id)
	if err != nil {
		return nil, err
	}
	if item.Revision != input.Revision || !item.supportsNavigation() {
		return nil, ErrConflict
	}
	session, err := s.reviewOwner(item.SessionID)
	if err != nil {
		return nil, err
	}
	ctx, span := s.ops.Tracer.Start(ctx, "review.navigate", trace.WithSpanKind(trace.SpanKindInternal))
	defer span.End()
	return s.ops.Navigate(ctx, session, item, input)
}

func (s *Service) Source(ctx context.Context, id, revision, side, path string) (string, error) {
	source, err := s.readSource(ctx, id, revision, side, path)
	return source.content, err
}

type sourceView struct {
	content    string
	navigation bool
}

func (s *Service) readSource(ctx context.Context, id, revision, side, path string) (sourceView, error) {
	if s.ops.ReadSource == nil || !validatePath(path) || (side != "old" && side != "new") {
		return sourceView{}, ErrInvalid
	}
	item, err := s.Review(id)
	if err != nil {
		return sourceView{}, err
	}
	if item.Revision != revision || !item.supportsNavigation() {
		return sourceView{}, ErrConflict
	}
	session, err := s.reviewOwner(item.SessionID)
	if err != nil {
		return sourceView{}, err
	}
	content, err := s.ops.ReadSource(ctx, session, item, side, path)
	if err != nil {
		return sourceView{}, err
	}
	return sourceView{content: content, navigation: s.navigationAvailable(session, item, path)}, nil
}

// navigationAvailable is shared by the review view and /source so both
// answer the same way for a path.
func (s *Service) navigationAvailable(session Session, item Review, path string) bool {
	return s.ops.HasLanguageServer != nil && item.supportsNavigation() && s.ops.HasLanguageServer(session, item, path)
}

func (s *Service) reviewOwner(id string) (Session, error) {
	var session Session
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		session, err = get[Session](tx, sessions, id)
		return err
	})
	return session, err
}
