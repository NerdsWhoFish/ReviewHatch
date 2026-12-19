package review

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"go.opentelemetry.io/otel/attribute"
)

const (
	reviewerPreparationTimeout = 12 * time.Minute
	reviewerFeedbackEvent      = "feedback"
)

var errAgentReviewPending = errors.New("agent reviews are still running")

func (s *Service) seedReviewerDefaults(tx *bolt.Tx, session Session) error {
	if s.ops.ReviewerProfiles == nil || s.ops.RunReviewerTurn == nil {
		return nil
	}
	enabled := make(map[string]bool)
	for _, profile := range s.ops.ReviewerProfiles(session.Root) {
		if profile.EnabledByDefault {
			enabled[profile.Name] = true
		}
	}
	if len(enabled) == 0 {
		return nil
	}
	return put(tx, reviewerSelections, s.sessionThreadKey(session), reviewerPreferences{Enabled: enabled, RuntimeID: rand.Text()})
}

func (s *Service) reviewerOptions(tx *bolt.Tx, thread string, group []Session) ([]ReviewerOption, error) {
	if s.ops.ReviewerProfiles == nil || s.ops.RunReviewerTurn == nil {
		return nil, nil
	}
	preferences, err := get[reviewerPreferences](tx, reviewerSelections, thread)
	if err != nil && !errors.Is(err, errMissing) {
		return nil, err
	}
	var options []ReviewerOption
	seen := make(map[string]bool)
	for _, session := range group {
		for _, profile := range s.ops.ReviewerProfiles(session.Root) {
			if !seen[profile.Name] {
				options = append(options, ReviewerOption{
					Name: profile.Name, Description: profile.Description, Harness: profile.Harness,
					Model: profile.Model, Effort: profile.Effort, Enabled: preferences.Enabled[profile.Name],
				})
				seen[profile.Name] = true
			}
		}
	}
	return options, nil
}

func (s *Service) setReviewerSelection(ctx context.Context, sessionID string, input reviewerSelection) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.agent_review.selection")
	defer span.End()
	changed := false
	err := s.write(ctx, func(tx *bolt.Tx) error {
		session, err := get[Session](tx, sessions, sessionID)
		if err != nil {
			return err
		}
		thread := s.sessionThreadKey(session)
		group, err := s.threadSessions(tx, session)
		if err != nil {
			return err
		}
		options, err := s.reviewerOptions(tx, thread, group)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(options, func(option ReviewerOption) bool { return option.Name == input.Name })
		if index < 0 {
			return ErrNotFound
		}
		if options[index].Enabled == input.Enabled {
			return nil
		}
		preferences, err := get[reviewerPreferences](tx, reviewerSelections, thread)
		if errors.Is(err, errMissing) {
			preferences = reviewerPreferences{Enabled: make(map[string]bool), RuntimeID: rand.Text()}
		} else if err != nil {
			return err
		}
		if input.Enabled {
			preferences.Enabled[input.Name] = true
		} else {
			delete(preferences.Enabled, input.Name)
		}
		changed = true
		return put(tx, reviewerSelections, thread, preferences)
	})
	recordChangeOutcome(span, changed, err)
	if err == nil && changed {
		s.changed()
	}
	return err
}

func (s *Service) queueAgentReviews(tx *bolt.Tx, owner Session, item *storedReview) error {
	if s.ops.RunReviewerTurn == nil || s.ops.ReviewerProfiles == nil ||
		(item.Kind != "edit" && item.Kind != LocalChangeKind) {
		return nil
	}
	preferences, err := get[reviewerPreferences](tx, reviewerSelections, s.sessionThreadKey(owner))
	if errors.Is(err, errMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, profile := range s.ops.ReviewerProfiles(owner.Root) {
		if preferences.Enabled[profile.Name] {
			item.AgentReviews = append(item.AgentReviews, ReviewerResult{ID: rand.Text(), Name: profile.Name, Status: reviewerQueued})
		}
	}
	if len(item.AgentReviews) != 0 {
		item.ReviewerBatch = &reviewerBatch{QueuedAt: time.Now().UTC(), RuntimeID: preferences.RuntimeID}
		item.AgentReviewPending = item.Mode == Blocking
	}
	return nil
}

func closeReviewerRuntime(tx *bolt.Tx, thread string) (string, error) {
	preferences, err := get[reviewerPreferences](tx, reviewerSelections, thread)
	if errors.Is(err, errMissing) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	runtimeID := preferences.RuntimeID
	preferences.RuntimeID = rand.Text()
	return runtimeID, put(tx, reviewerSelections, thread, preferences)
}

func markAgentReviewReady(item *storedReview) bool {
	if item.ReviewerBatch == nil || !item.ReviewerBatch.ReadyAt.IsZero() {
		return false
	}
	item.ReviewerBatch.ReadyAt = time.Now().UTC()
	for _, annotation := range item.Annotations {
		if annotation.Author == "agent" {
			item.ReviewerBatch.AuthorNotes = append(item.ReviewerBatch.AuthorNotes, annotation.Comment)
		}
	}
	return true
}

func skipReviewers(item *storedReview, reason string) {
	for i, result := range item.AgentReviews {
		if result.pending() {
			item.AgentReviews[i].Status = reviewerSkipped
			item.AgentReviews[i].Reason = reason
		}
	}
	item.ReviewerBatch = nil
	item.AgentReviewPending = false
}

func finishReviewerBatch(tx *bolt.Tx, item *storedReview) error {
	if item.Kind == "edit" && item.Mode == NonBlocking && item.Status == Pending && item.CheckStage == editStageReview {
		notes := deniedReviewerComments(item.AgentReviews)
		if len(notes) != 0 {
			item.Status, item.Reason = Denied, "The proposed edit did not pass agent review."
			item.CheckStage = ""
			skipReviewers(item, "Another agent reviewer stopped this edit.")
			notes = append(notes, humanDraftComments(item.Review)...)
			if err := queueFeedback(tx, &item.Review, "request_changes", notes); err != nil {
				return err
			}
			return saveReviewDecision(tx, *item)
		}
		if !slices.ContainsFunc(item.AgentReviews, ReviewerResult.pending) {
			if item.Detached {
				item.Status, item.Reason = Cancelled, "The coding agent stopped waiting for this edit."
			} else {
				item.Status = Released
			}
		}
	}
	if slices.ContainsFunc(item.AgentReviews, ReviewerResult.pending) {
		return storeReview(tx, *item)
	}
	item.ReviewerBatch = nil
	item.AgentReviewPending = false
	if item.CheckStage == editStageReview {
		item.CheckStage = ""
	}
	if item.Mode == NonBlocking && item.Status == Applied {
		notes := deniedReviewerComments(item.AgentReviews)
		if len(notes) != 0 {
			if err := queueFeedback(tx, &item.Review, reviewerFeedbackEvent, notes); err != nil {
				return err
			}
		}
	}
	return storeReview(tx, *item)
}

func deniedReviewerComments(results []ReviewerResult) []Comment {
	var notes []Comment
	for _, result := range results {
		if result.Status == Denied {
			notes = append(notes, Comment{Body: "Agent reviewer " + result.Name + " requested changes:\n" + result.Reason})
		}
	}
	return notes
}

func eachOpenReviewerBatch(tx *bolt.Tx, visit func(storedReview) error) error {
	var ids []string
	if err := tx.Bucket(openReviewerBatches).ForEach(func(key, _ []byte) error {
		ids = append(ids, string(key))
		return nil
	}); err != nil {
		return err
	}
	for _, id := range ids {
		item, err := get[storedReview](tx, reviews, id)
		if errors.Is(err, errMissing) {
			continue
		}
		if err != nil {
			return err
		}
		if item.ReviewerBatch != nil {
			if err := visit(item); err != nil {
				return err
			}
		}
	}
	return nil
}

func recoverAgentReviews(tx *bolt.Tx) error {
	return eachOpenReviewerBatch(tx, func(item storedReview) error {
		skipReviewers(&item, "ReviewRabbit restarted before this review completed.")
		return finishReviewerBatch(tx, &item)
	})
}

func (s *Service) updateReviewer(ctx context.Context, reviewID, assignmentID string, update func(*storedReview, *ReviewerResult) error) error {
	var cancelled []string
	err := s.write(ctx, func(tx *bolt.Tx) error {
		item, err := get[storedReview](tx, reviews, reviewID)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(item.AgentReviews, func(result ReviewerResult) bool { return result.ID == assignmentID })
		if index < 0 {
			return ErrNotFound
		}
		result := &item.AgentReviews[index]
		if !result.pending() || item.ReviewerBatch == nil {
			return ErrConflict
		}
		if err := update(&item, result); err != nil {
			return err
		}
		if item.Kind == "edit" && item.Mode == NonBlocking && item.CheckStage == editStageReview && result.Status == Denied {
			for _, other := range item.AgentReviews {
				if other.pending() {
					cancelled = append(cancelled, other.ID)
				}
			}
		}
		return finishReviewerBatch(tx, &item)
	})
	if err == nil {
		for _, id := range cancelled {
			s.reviewerWork.cancelAssignment(id)
		}
		s.changed()
		s.wakeReviewerWork()
	}
	return err
}

func (s *Service) skipAgentReview(ctx context.Context, reviewID, assignmentID string) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.agent_review.skip")
	defer span.End()
	if _, err := s.Review(reviewID); err != nil {
		recordChangeOutcome(span, false, err)
		return err
	}
	err := s.skipReviewer(ctx, reviewID, assignmentID, "Skipped by the Inbox reviewer.")
	if err == nil && s.reviewerWork != nil {
		s.reviewerWork.cancelAssignment(assignmentID)
	}
	recordChangeOutcome(span, err == nil, err)
	return err
}

func (s *Service) skipReviewer(ctx context.Context, reviewID, assignmentID, reason string) error {
	return s.updateReviewer(ctx, reviewID, assignmentID, func(_ *storedReview, result *ReviewerResult) error {
		result.Status, result.Reason = reviewerSkipped, reason
		return nil
	})
}

func (s *Service) submitReviewerVerdict(ctx context.Context, token string, input ReviewerVerdictInput) error {
	ctx, span := s.ops.Tracer.Start(ctx, "review.agent_review.verdict")
	defer span.End()
	reason := strings.TrimSpace(input.Reason)
	if (input.Decision != Approved && input.Decision != Denied) ||
		(input.Decision == Denied && reason == "") || len(reason) > 4000 {
		return ErrInvalid
	}
	if s.reviewerWork == nil {
		return ErrForbidden
	}
	credential, ok := s.reviewerWork.authenticate(input.AssignmentID, token)
	if !ok {
		return ErrForbidden
	}
	err := s.updateReviewer(ctx, credential.reviewID, input.AssignmentID, func(_ *storedReview, result *ReviewerResult) error {
		if _, active := s.reviewerWork.authenticate(input.AssignmentID, token); !active {
			return ErrForbidden
		}
		if result.Status != reviewerRunning || result.Turns != credential.turn {
			return ErrConflict
		}
		result.Status, result.Reason = input.Decision, reason
		return nil
	})
	span.SetAttributes(attribute.String("reviewhatch.agent_review.decision", input.Decision))
	recordChangeOutcome(span, err == nil, err)
	return err
}
